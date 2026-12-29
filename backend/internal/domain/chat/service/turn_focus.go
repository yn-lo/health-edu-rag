package service

import (
	"regexp"
	"strings"

	"health-edu-rag/internal/domain/chat/entity"
	"health-edu-rag/internal/shared/rag"
)

// 只将固定任务说明传入系统提示。患者原话、模型的检索改写和上一轮答复不能成为系统指令。
const (
	postOpFocus = "本轮是在问该病种手术后的注意事项，尚不清楚恢复阶段。" +
		"若有适用的出院宣教，仅概括其中明确的日常生活要点，例如休息或个人卫生，先写“如果已经出院，术后……”并紧跟来源。" +
		"未明确恢复进食前，不给饮食、饮水、用药、治疗计划或具体训练量。避免混用住院期和出院后要求。只答一至两句。"
	continuationFocus = "仅用患者原话还原本轮省略的对象和阶段，回答新增问题。未明确改变的话题沿用相关条件，明确换题则丢弃旧条件。"
	namesFocus        = "本轮侧重列举名称。优先用一行列出原文并列名称和出处，不展开措施、药名、疗程或其他背景。"
	termFocus         = "本轮询问术语或作用。只解释资料直接说明的含义、组成或用途，最多两句，不从风险反推疗效。"
	procedureFocus    = "本轮询问操作方法。按资料原顺序摘录操作步骤，不省略必要条件，也不要移动同时发生的动作。复核时逐项核对先后和同步关系，错序视为依据不符。"
	preparationFocus  = "本轮只问手术前一天。仅摘取一至两项当天可做的非治疗性准备，如物品或着装，紧跟出处。切勿列出长期计划、禁食时间、药物或治疗措施。"
)

var (
	postOpSubject = regexp.MustCompile(
		"^(?:是|做了|做的是)?[\\p{Han}A-Za-z0-9]{1,16}(?:癌|瘤|炎|病|骨折|手术|切除术|置换术)(?:术后|手术后)?" +
			"(?:(?:需要|应该|要|该)?(?:注意什么|注意哪些事项|注意事项|怎么护理|怎么康复))?[呢吗？?。]*$")
	specificAftercare   = regexp.MustCompile("饮食|吃|复查|禁忌")
	shortPreparation    = regexp.MustCompile("明天|明日|前一天|前一日|术前一天|术前一日")
	clinicalPreparation = regexp.MustCompile("用药|服药|停药|降压药|禁食|禁饮|禁水|空腹|铁剂|口服|停用|给药|静脉")
	distantPlan         = regexp.MustCompile(`[\p{Nd}一二三四五六七八九十两]+\s*(?:个)?(?:周|星期|月)`)
	unsafeSchedule      = regexp.MustCompile(
		`\p{Nd}+\s*[:：]\s*\p{Nd}+|术晨|清晨|睡前|术前晚|手术当天|[\p{Nd}一二三四五六七八九十两]+\s*(?:小时|点|时)`)
	topicChange      = regexp.MustCompile("术前|换个|另外|不是|没做|没有|未做|还没|否认|不做|如果|假如|预防")
	stageMention     = regexp.MustCompile("术后|手术后|手术之后|出院|术毕")
	procedureRequest = regexp.MustCompile("怎么用|怎么使用|如何使用|操作步骤|如何操作|怎么操作|使用步骤|使用方法")
	nameRequest      = regexp.MustCompile("哪些名称|哪几(?:样|个|种|项)|哪[一二三四五六七八九十0-9]+(?:样|个|种|项)|(?:只说|只告诉|列出).*(?:名称|名字)")
)

func resolveFocus(message string, history []*entity.Message, clarified bool) string {
	q := strings.TrimSpace(message)
	if clarified && len(history) > 0 && postOpSubject.MatchString(q) && !topicChange.MatchString(q) {
		last := history[len(history)-1]
		prior := questionText(last.Content)
		if last.Role == "user" && generalPostOp.MatchString(prior) && !specificAftercare.MatchString(prior) {
			return postOpFocus
		}
	}
	var focus string
	if len(history) > 0 {
		focus = continuationFocus
	}
	return focus + questionFocus(questionText(q))
}

func questionFocus(q string) string {
	switch {
	case shortPreparation.MatchString(q) && strings.Contains(q, "准备") &&
		(strings.Contains(q, "手术") || strings.Contains(q, "术前")) && !clinicalPreparation.MatchString(q):
		return preparationFocus
	case procedureRequest.MatchString(q):
		return procedureFocus
	case nameRequest.MatchString(q) && !strings.Contains(q, "怎么") && !strings.Contains(q, "为什么"):
		return namesFocus
	case strings.Contains(q, "什么意思") || strings.Contains(q, "有什么用") || strings.Contains(q, "是啥"):
		return termFocus
	}
	return ""
}

// 当检索改写丢失术后主题时，用本轮原话和已确认的主题检索。避免在检索中引入额外的术式或阶段。
func retrievalForFocus(query, message, focus string) string {
	if strings.HasSuffix(focus, preparationFocus) {
		return message + "（手术前一日准备、物品和着装）"
	}
	if focus == postOpFocus && !stageMention.MatchString(query) {
		return message + "（术后注意事项）"
	}
	return query
}

// 泛问临近手术的准备，不应给出用药、禁食安排或提前数周的计划。
// 单纯提醒向团队核对用药，不因出现“药”字被误拦。
func incompatiblePreparation(focus, answer string) bool {
	if !strings.HasSuffix(focus, preparationFocus) {
		return false
	}
	return distantPlan.MatchString(answer) ||
		(clinicalPreparation.MatchString(answer) && unsafeSchedule.MatchString(answer))
}

// 审核模型即使放行，也不可把脱离术后语境的泛答作为已回答。资料中的术后限定可能只出现在标题中。
func coversPostOp(text string, refs []entity.Reference) bool {
	if !stageMention.MatchString(text) {
		return false
	}
	for _, ref := range refs {
		if stageMention.MatchString(ref.ArticleTitle) || stageMention.MatchString(ref.Content) {
			return true
		}
	}
	return false
}

// 术式和进食阶段未知时，只从高度匹配的首篇出院宣教起草，防止拼接早期禁食、出院饮食等不同条件。
// 不调整命中顺序和资料编号。语义复核仍需查看完整候选集及可能矛盾的资料。
func draftingSources(question, focus string, chunks []rag.Chunk) []rag.Chunk {
	if focus != postOpFocus || len(chunks) < 2 {
		return chunks
	}
	title := strings.TrimLeft(strings.TrimSpace(chunks[0].ArticleTitle), "【《")
	subject := []rune(strings.TrimSpace(question))
	if len(subject) >= 2 && strings.HasPrefix(title, string(subject[:2])) &&
		strings.Contains(title, "术后") && strings.Contains(title, "出院") {
		return chunks[:1]
	}
	return chunks
}

var (
	stepSentences  = regexp.MustCompile(`[。！？\n]+`)
	stepPhrases    = regexp.MustCompile("[，,；;]+")
	stepFormatting = regexp.MustCompile(`[ \t\r*_]+`)
)

// 操作说明中，只比对同一句内可唯一定位的原文短语。不同段落可重新编排，
// 重复动作和改写后的步骤仍由语义复核判断。这里不硬编码设备名称和临床操作。
func reversedProcedure(focus, text string, refs []entity.Reference) bool {
	if !strings.HasSuffix(focus, procedureFocus) || len(refs) != 1 {
		return false
	}
	answer := stepFormatting.ReplaceAllString(strings.ToLower(text), "")
	source := stepFormatting.ReplaceAllString(strings.ToLower(refs[0].Content), "")
	for _, sentence := range stepSentences.Split(source, -1) {
		last := -1
		for _, clause := range stepPhrases.Split(sentence, -1) {
			part := strings.TrimPrefix(clause, "并")
			if len([]rune(part)) < 4 || strings.Count(source, part) != 1 || strings.Count(answer, part) != 1 {
				continue
			}
			pos := strings.Index(answer, part)
			if pos < last {
				return true
			}
			last = pos
		}
	}
	return false
}
