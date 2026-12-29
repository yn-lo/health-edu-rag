package service

import (
	"regexp"
	"strings"

	"health-edu-rag/internal/domain/chat/entity"
)

// 只将固定任务说明传入系统提示。患者原话、模型的检索改写和上一轮答复不能成为系统指令。
const (
	postOpFocus = "前一问是术后注意事项，本轮补充了病种或手术。必须回答术后，不能只谈疾病预防或治疗。" +
		"术式和恢复阶段未必明确。可用“如果已经出院，院内的术后出院资料提到……”引出一个符合条件的阶段，" +
		"只引用该阶段有原文支持的日常要点，不能假设患者已经出院或能够进食。"
	continuationFocus = "仅用患者原话还原本轮省略的对象和阶段，回答新增问题。未明确改变的话题沿用相关条件，明确换题则丢弃旧条件。"
	namesFocus        = "本轮侧重列举名称。优先用一行列出原文并列名称和出处，不展开措施、药名、疗程或其他背景。"
	termFocus         = "本轮询问术语或作用。只解释资料直接说明的含义、组成或用途，最多两句，不从风险反推疗效。"
	preparationFocus  = "本轮问临近手术的准备，优先找时间相符的准备清单。只概括通用准备，不给个人用药或禁食时间表，不套用数周前的计划。"
)

var (
	postOpSubject = regexp.MustCompile(
		"^(?:是|做了|做的是)?[\\p{Han}A-Za-z0-9]{1,16}(?:癌|瘤|炎|病|骨折|手术|切除术|置换术)(?:术后|手术后)?" +
			"(?:(?:需要|应该|要|该)?(?:注意什么|注意哪些事项|注意事项|怎么护理|怎么康复))?[呢吗？?。]*$")
	topicChange  = regexp.MustCompile("术前|换个|另外|不是|没做|没有|未做|还没|否认|不做|如果|假如|预防")
	stageMention = regexp.MustCompile("术后|手术后|手术之后|出院|术毕")
	nameRequest  = regexp.MustCompile("哪些名称|哪几(?:样|个|种|项)|哪[一二三四五六七八九十0-9]+(?:样|个|种|项)|(?:只说|只告诉|列出).*(?:名称|名字)")
)

func resolveFocus(message string, history []*entity.Message, clarified bool) string {
	q := strings.TrimSpace(message)
	if clarified && len(history) > 0 && postOpSubject.MatchString(q) && !topicChange.MatchString(q) {
		last := history[len(history)-1]
		if last.Role == "user" && generalPostOp.MatchString(questionText(last.Content)) {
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
	case strings.Contains(q, "手术") && strings.Contains(q, "准备") &&
		(strings.Contains(q, "明天") || strings.Contains(q, "前一天")):
		return preparationFocus
	case nameRequest.MatchString(q) && !strings.Contains(q, "怎么") && !strings.Contains(q, "为什么"):
		return namesFocus
	case strings.Contains(q, "什么意思") || strings.Contains(q, "有什么用") || strings.Contains(q, "是啥"):
		return termFocus
	}
	return ""
}

// 当检索改写丢失术后主题时，用本轮原话和已确认的主题检索。避免在检索中引入额外的术式或阶段。
func retrievalForFocus(query, message, focus string) string {
	if focus == postOpFocus && !stageMention.MatchString(query) {
		return message + "（术后注意事项）"
	}
	return query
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
