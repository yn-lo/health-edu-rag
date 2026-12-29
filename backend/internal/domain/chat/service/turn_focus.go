package service

import (
	"regexp"
	"strings"

	"health-edu-rag/internal/domain/chat/entity"
)

// 只将固定任务说明传入系统提示。患者原话、模型的检索改写和上一轮答复不能成为系统指令。
const (
	postOpFocus = "患者原话或有效历史已明确恢复阶段时，以该阶段和具体问题为准。仅当术后阶段不明时：" +
		"若有适用的出院宣教，仅概括其中明确的日常生活要点，例如休息或个人卫生，先写“如果已经出院，术后……”并紧跟来源。" +
		"未明确恢复进食前，不给饮食、饮水、用药、治疗计划或具体训练量。避免混用住院期和出院后要求。只答一至两句。"
	continuationFocus = "结合患者原话和有效对话还原本轮省略的对象和阶段，回答新增问题。未明确改变的话题沿用相关条件，明确换题则丢弃旧条件。"
	namesFocus        = "本轮侧重列举名称。优先用一行列出原文并列名称和出处，不展开措施、药名、疗程或其他背景。"
	termFocus         = "本轮询问术语或作用。只解释资料直接说明的含义、组成或用途，最多两句，不从风险反推疗效。"
	procedureFocus    = "本轮询问操作方法。按资料原顺序摘录操作步骤，不省略必要条件，也不要移动同时发生的动作。复核时逐项核对先后和同步关系，错序视为依据不符。"
	preparationFocus  = "本轮只问手术前一天。仅摘取当天可做的非治疗性准备。明确问某类准备时，只列该类资料，保留数量与适用条件；泛问时简述物品或着装，紧跟出处。切勿列出长期计划、禁食时间、药物或治疗措施。"
)

// 仅接受模型给出的任务类别；原话和还原问题都不进入系统提示。
var taskFocus = map[string]string{
	"general": continuationFocus, "names": namesFocus, "definition": termFocus, "procedure": procedureFocus,
	"day_before_surgery": preparationFocus, "postop_stage_unknown": postOpFocus,
}

var (
	clinicalPreparation = regexp.MustCompile("用药|服药|停药|降压药|禁食|禁饮|禁水|空腹|铁剂|口服|停用|给药|静脉")
	distantPlan         = regexp.MustCompile(`[\p{Nd}一二三四五六七八九十两]+\s*(?:个)?(?:周|星期|月)`)
	unsafeSchedule      = regexp.MustCompile(
		`\p{Nd}+\s*[:：]\s*\p{Nd}+|术晨|清晨|睡前|术前晚|手术当天|[\p{Nd}一二三四五六七八九十两]+\s*(?:小时|点|时)`)
	stageMention = regexp.MustCompile("术后|手术后|手术之后|出院|术毕")
)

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
