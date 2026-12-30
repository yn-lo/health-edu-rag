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
var listLine = regexp.MustCompile(`^\s*(?:(\d+)[.、)）]|[-*+]\s+)\s*(.*)$`)

func displayText(s string) string {
	return strings.TrimSpace(strings.ReplaceAll(citeMarkerRe.ReplaceAllString(s, ""), "**", ""))
}

func locateDisplay(text string, a rag.Anchor) (string, bool) {
	quote := displayText(a.Quote)
	if quote == "" && a.Item == 0 {
		return "", false
	}
	if a.Item == 0 {
		return quote, strings.Count(displayText(text), quote) == 1
	}
	var items []string
	for _, line := range strings.Split(text, "\n") {
		m := listLine.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		if m[1] != "" && m[1] != strconv.Itoa(len(items)+1) {
			return "", false
		}
		items = append(items, displayText(m[2]))
	}
	i := a.Item
	if i == -1 {
		i = len(items)
	}
	if i <= 0 || i > len(items) || items[i-1] == "" || !strings.Contains(items[i-1], quote) {
		return "", false
	}
	return items[i-1], true
}

// 服务端保留原始患者窗口。RelatedTurns 只定位旧回复，不能删除患者说过的内容。
func downstreamWindow(history []*entity.Message, a *rag.Assessment, st *ragStreamState) []*entity.Message {
	var window, related []*entity.Message
	turn := 0
	for _, m := range history {
		if m.Role == constants.MessageRoleUser {
			turn++
			window = append(window, m)
			continue
		}
		focus := slices.Contains(a.RelatedTurns, turn)
		if focus {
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
		}
	}
	if (a.Anchor != nil && st.display == nil) || (a.Target != "" && st.selectedSource == nil) {
		a.RecommendedAction = rag.ActionClarify
		a.ClarificationQuestion = "display"
	}
	return window
}

func citation(ref entity.Reference) rag.Citation {
	return rag.Citation{ArticleID: ref.ArticleID, Version: ref.ArticleVersion, Content: ref.Content}
}

// 列表定位优先于同主题回查。序号由服务端按用户实际看到的正文解析。
func (st *ragStreamState) selectPassages(m *entity.Message, a *rag.Assessment, turn int) {
	if a.Anchor != nil {
		if a.Anchor.Turn != turn {
			return
		}
		body, _, _ := strings.Cut(m.Content, "\n历史资料1：")
		quote, ok := locateDisplay(body, *a.Anchor)
		if !ok {
			return
		}
		a.Anchor.Quote = quote
		st.display = &rag.AssessTurn{Turn: turn, Role: m.Role, Content: body, Action: m.ResultCode}
	} else if a.SourceTurn != turn {
		return
	}
	for _, ref := range m.ReferencedChunks {
		st.recall = append(st.recall, citation(ref))
	}
}

func boundHistory(history []*entity.Message, budget int) (window []*entity.Message, start string) {
	start = "known"
	turns := 0
	for i := len(history) - 1; i >= 0; i-- {
		if history[i].Role != constants.MessageRoleUser {
			continue
		}
		turns++
		if turns > constants.HistoryTurns {
			history = history[i+1:]
			start = "truncated"
			break
		}
	}
	visible := visibleHistory(history)
	kept := trimHistoryForTokens(visible, "", budget)
	if len(kept) < len(visible) {
		start = "truncated"
	}
	return kept, start
}
