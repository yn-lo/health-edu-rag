package service

import (
	"regexp"
	"slices"
	"strconv"
	"strings"

	"health-edu-rag/internal/domain/chat/entity"
	"health-edu-rag/internal/shared/constants"
	"health-edu-rag/internal/shared/rag"
)

// UI 的 Markdown 列表项与 [资料N] 分开定位，不从当前检索结果恢复历史。
var listLine = regexp.MustCompile(`^\s*(?:(\d+)(?:\.\s+|[、)）])|[-*+]\s+)\s*(.*)$`)

func displayText(s string) string {
	return strings.TrimSpace(strings.ReplaceAll(citeMarkerRe.ReplaceAllString(s, ""), "**", ""))
}

// 只补足明确指向刚才回复的序号。日期、资料编号及患者自行编号的新问题不用于此定位。
var ordinalFollowup = regexp.MustCompile(`^(?:(?:你|您)?刚才?(?:说|写|列)?的?)?第([1-9][0-9]*|[一二三四五六七八九十])([条项个])`)

func groundListFollowup(input rag.AssessInput, a *rag.Assessment) {
	if len(input.History) == 0 || a.Action() != rag.ActionRetrieve {
		return
	}
	last := input.History[len(input.History)-1]
	item, err := followupOrdinal(input.Message, last)
	if item == 0 && err == nil {
		return
	}
	conflict := a.Anchor != nil && (a.Anchor.Turn != last.Turn || a.Anchor.Item != item)
	if err != nil || len(last.DisplayItems) < item || conflict {
		a.RecommendedAction, a.ClarificationQuestion = rag.ActionClarify, "display"
		return
	}
	if a.Anchor == nil {
		a.Anchor = &rag.Anchor{Turn: last.Turn, Item: item}
	}
	a.SourceTurn = last.Turn
	// 不能把模型推测的项目名送去补检或生成。
	a.StandaloneQuery = input.Message
}

func followupOrdinal(message string, last rag.AssessTurn) (int, error) {
	message = strings.TrimSpace(message)
	m := ordinalFollowup.FindStringSubmatch(message)
	if m == nil {
		return 0, nil
	}
	rest := message[len(m[0]):]
	if m[2] == "个" && slices.ContainsFunc([]string{"月", "星期", "小时", "问题"}, func(unit string) bool {
		return strings.HasPrefix(rest, unit)
	}) {
		return 0, nil
	}
	// 普通段落后出现的序数也可能是本轮对象本身的编号。
	if len(last.DisplayItems) == 0 && last.Action == constants.ResultAnswered && strings.HasPrefix(message, "第") {
		return 0, nil
	}
	s := m[1]
	if n := slices.Index(strings.Split("一二三四五六七八九十", ""), s); n >= 0 {
		return n + 1, nil
	}
	return strconv.Atoi(s)
}

// 按最终正文和同轮文章号重建展示，不使用生成时的片段编号或未交付草稿。
func displayItems(body string) []rag.DisplayItem {
	var items, rows []rag.DisplayItem
	lines := strings.Split(body, "\n")
	for _, line := range lines {
		m := listLine.FindStringSubmatch(line)
		dest := &items
		if m == nil {
			if !citeMarkerRe.MatchString(line) {
				continue
			}
			dest = &rows
		} else {
			if m[1] != "" && m[1] != strconv.Itoa(len(items)+1) {
				return nil
			}
			line = m[2]
		}
		entry, ok := displayLine(line, len(*dest)+1)
		if !ok {
			return nil
		}
		*dest = append(*dest, entry)
	}
	// 没有序号时，只有每行都能独立追溯才按行定位。
	if len(items) == 0 && len(rows) > 1 && len(rows) == len(lines) {
		return rows
	}
	return items
}

func displayLine(line string, number int) (rag.DisplayItem, bool) {
	entry := rag.DisplayItem{Number: number, Text: displayText(line)}
	for _, ref := range citeMarkerRe.FindAllStringSubmatch(line, -1) {
		n, err := strconv.Atoi(ref[1])
		if err != nil || n < 1 {
			return rag.DisplayItem{}, false
		}
		entry.Refs = append(entry.Refs, n)
	}
	return entry, entry.Text != ""
}

func locateDisplay(text string, a rag.Anchor) (rag.DisplayItem, bool) {
	quote := displayText(a.Quote)
	if a.Item == 0 {
		return rag.DisplayItem{Text: quote}, quote != "" && strings.Count(displayText(text), quote) == 1
	}
	items := displayItems(text)
	i := a.Item
	if i == -1 {
		i = len(items)
	}
	if i <= 0 || i > len(items) {
		return rag.DisplayItem{}, false
	}
	entry := items[i-1]
	return entry, strings.Contains(entry.Text, quote)
}

// 生成只接收本次请求需要的背景。沿用理解时的轮号，缺少回复的患者原话也明确标注用途。
func draftWindow(snapshot []*entity.Message, a rag.Assessment) []*entity.Message {
	var history []*entity.Message
	turn := 0
	for i, m := range snapshot {
		if m.Role != constants.MessageRoleUser {
			continue
		}
		turn++
		var reply *entity.Message
		if i+1 < len(snapshot) && snapshot[i+1].Role == constants.MessageRoleAssistant {
			reply = snapshot[i+1]
		}
		label := ""
		switch {
		case slices.Contains(a.QuestionTurns, turn):
			label = "指定重答的原问"
			reply = nil
		case a.Anchor != nil && a.Anchor.Turn == turn:
			label = "本轮指向的历史展示"
		case slices.Contains(a.SubjectTurns, turn):
			label = "同一对象的历史背景"
		case slices.Contains(a.RelatedTurns, turn) || turn == a.SourceTurn:
			label = "相关背景，注意区分人物"
		default:
			continue
		}
		prefix := "第" + strconv.Itoa(turn) + "轮 "
		history = append(history, &entity.Message{Role: m.Role, Content: prefix + "【" + label + "】患者原话：" + m.Content})
		if reply != nil && (reply.ResultCode == constants.ResultAnswered ||
			reply.ResultCode == constants.ResultClarify) {
			status := taskFromReply(reply, i+2 == len(snapshot)).status
			history = append(history, &entity.Message{Role: reply.Role,
				Content: prefix + "【历史回复 " + status + "】" + displayText(reply.Content)})
		}
	}
	return history
}

// 服务端保留原始患者窗口。RelatedTurns 只定位旧回复，不能删除患者说过的内容。
func downstreamWindow(history []*entity.Message, a *rag.Assessment, st *ragStreamState) []*entity.Message {
	var window, related []*entity.Message
	// 资料编号每轮重新从 1 开始。有指定来源轮时，其他相关轮不参与定位。
	sources := a.RelatedTurns
	if a.SourceTurn > 0 {
		sources = []int{a.SourceTurn}
	}
	turn := 0
	for _, m := range history {
		if m.Role == constants.MessageRoleUser {
			turn++
			window = append(window, m)
			continue
		}
		focus := slices.Contains(a.RelatedTurns, turn)
		if slices.Contains(sources, turn) {
			related = append(related, m)
		}
		anchored := a.Anchor != nil && a.Anchor.Turn == turn
		if m.ResultCode == constants.ResultAnswered {
			st.selectPassages(m, a, turn)
		}
		if focus || anchored || a.SourceTurn == turn {
			window = append(window, m)
		}
	}
	if a.Target != "" {
		st.selectedSource = selectHistoryArticle(related, a.Target)
		if ref := st.selectedSource; ref != nil {
			st.recall = []rag.Citation{citation(*ref)}
		} else {
			a.RecommendedAction, a.ClarificationQuestion = rag.ActionClarify, "display"
		}
	}
	if a.Anchor != nil && st.display == nil {
		a.RecommendedAction = rag.ActionClarify
		a.ClarificationQuestion = "display"
	}
	return window
}

func citation(ref entity.Reference) rag.Citation {
	return rag.Citation{ArticleID: ref.ArticleID, Version: ref.ArticleVersion, Content: ref.Content}
}

func verifiedDisplay(m *entity.Message, a *rag.Assessment) (rag.DisplayItem, bool) {
	entry, ok := locateDisplay(m.Content, *a.Anchor)
	if !ok {
		return rag.DisplayItem{}, false
	}
	// 原样复述只取服务器保存的完整展示项。不能将模型截取的半句当作原文。
	if a.Display == "repeat" && entry.Number == 0 {
		for _, line := range strings.Split(m.Content, "\n") {
			if displayText(line) != entry.Text {
				continue
			}
			entry, ok = displayLine(line, 1)
			break
		}
	}
	if a.Display == "repeat" && (!ok || len(entry.Refs) == 0 || slices.Max(entry.Refs) > len(m.ReferencedChunks)) {
		return rag.DisplayItem{}, false
	}
	return entry, true
}

// 列表定位优先于同主题回查。序号由服务端按用户实际看到的正文解析。
func (st *ragStreamState) selectPassages(m *entity.Message, a *rag.Assessment, turn int) {
	var item rag.DisplayItem
	if a.Anchor != nil {
		if a.Anchor.Turn != turn {
			return
		}
		entry, ok := verifiedDisplay(m, a)
		if !ok {
			return
		}
		a.Anchor.Quote = entry.Text
		item = entry
		st.display = &rag.AssessTurn{Turn: turn, Role: m.Role, Content: m.Content, Action: m.ResultCode}
	} else if a.SourceTurn != turn {
		return
	}
	if a.Target != "" {
		return
	}
	for i, ref := range m.ReferencedChunks {
		if item.Number != 0 && !slices.Contains(item.Refs, i+1) {
			continue
		}
		st.recall = append(st.recall, citation(ref))
	}
}

// conversationState 在同一次请求内由可信记录重建。旧轮保留患者原话，近期才保留助手展示与引文。
// 本地轮号在预算裁剪后分配，所有阶段共享同一患者顺序，不能把窗口起点冒充会话起点。
type conversationState struct {
	tasks    map[int]turnTask
	pending  string
	messages []*entity.Message
	start    string
}

func buildConversation(history []*entity.Message, budget int) conversationState {
	start := "known"
	if len(history) >= anonymousMaxMessages {
		start = "truncated"
	}
	visible := visibleHistory(history)
	// visibleHistory 已核验相邻消息来自同一轮。只保留引文关联，不在早期患者发言上复制旧答案。
	byQuestion := make(map[*entity.Message]*entity.Message)
	for i, m := range visible {
		if m.Role == constants.MessageRoleAssistant {
			byQuestion[visible[i-1]] = m
		}
	}
	// 从新到旧按患者发言计轮，未完成的问答也占一轮。
	turns := 0
	for i := len(visible) - 1; i >= 0; i-- {
		if visible[i].Role == constants.MessageRoleUser {
			turns++
		} else if turns >= constants.HistoryTurns {
			visible[i] = nil
		}
	}
	visible = slices.DeleteFunc(visible, func(m *entity.Message) bool { return m == nil })
	kept := trimHistoryForTokens(visible, "", budget)
	if len(kept) < len(visible) {
		start = "truncated"
	}
	state := conversationState{messages: kept, start: start, tasks: make(map[int]turnTask)}
	turn := 0
	for _, m := range kept {
		if m.Role == constants.MessageRoleUser {
			turn++
			state.tasks[turn] = taskFromReply(byQuestion[m], byQuestion[m] == kept[len(kept)-1])
		}
	}
	if state.tasks[turn].status == rag.TaskWaiting {
		state.pending = kept[len(kept)-1].Content
	}
	return state
}

// 终态只取实际交付的回复。仅最后一个完整澄清可继续等待补充。
type turnTask struct {
	status  string
	sources []entity.Reference
}

func taskFromReply(m *entity.Message, latest bool) turnTask {
	switch {
	case m == nil:
		return turnTask{status: "unanswered"}
	case m.ResultCode == constants.ResultAnswered:
		return turnTask{status: "answered", sources: m.ReferencedChunks}
	case m.ResultCode == constants.ResultClarify && latest:
		return turnTask{status: rag.TaskWaiting}
	case m.ResultCode == constants.ResultClarify:
		return turnTask{status: "closed"}
	case m.RejectReason == constants.RejectReasonNoKnowledge:
		return turnTask{status: "unsupported"}
	case m.ResultCode == constants.ResultIntercepted || m.RejectReason == constants.RejectReasonInjection:
		return turnTask{status: "blocked"}
	default:
		return turnTask{status: "unanswered"}
	}
}

func (c conversationState) assessTurns() []rag.AssessTurn {
	out := toAssessTurns(c.messages, c.start)
	for i, t := range out {
		if t.Role == constants.MessageRoleUser {
			out[i].TaskStatus = c.tasks[t.Turn].status
		}
	}
	return out
}

// 明确的列表、原文和资料号仍走精确定位。普通追问只继承话题相关且与当前人物相符的来源。
// 由近及远保留每篇最新一组线索。引用只用于从当前科室重新取证。
func (c conversationState) inheritedCitations(a rag.Assessment) []rag.Citation {
	if a.Action() != rag.ActionRetrieve || a.Anchor != nil || a.Target != "" || a.SourceTurn != 0 {
		return nil
	}
	var refs []rag.Citation
	seen := map[string]bool{}
	for _, turn := range slices.Backward(a.RelatedTurns) {
		if len(a.SubjectTurns) > 0 && !slices.Contains(a.SubjectTurns, turn) {
			continue
		}
		for _, ref := range c.tasks[turn].sources {
			if !seen[ref.ArticleID] {
				refs = append(refs, citation(ref))
				seen[ref.ArticleID] = true
			}
		}
	}
	return refs
}
