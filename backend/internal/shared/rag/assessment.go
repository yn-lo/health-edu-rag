package rag

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"health-edu-rag/internal/shared/constants"
)

// 意图取值（Assessment.Intent）。
const (
	IntentPatientEducation = "patient_education"        // 普通宣教（知识库可答）
	IntentProcessInquiry   = "process_inquiry"          // 就诊流程/科室/预约等事务咨询
	IntentIndividualized   = "individualized_diagnosis" // 个体化诊断请求（"我这是不是XX病"）
	IntentMedicationChange = "medication_change"        // 用药调整请求（加量/减量/停药/换药）
	IntentOther            = "other"
)

// 风险判定状态。允许 uncertain——not_detected 仅表示本次未识别到风险，不等于已证明安全。
const (
	RiskNotDetected = "not_detected"
	RiskSuspected   = "suspected"
	RiskConfirmed   = "confirmed"
	RiskUncertain   = "uncertain"
)

// 最终处理动作（由 Assessment.Action() 依固定优先级计算，模型建议仅作参考）。
const (
	ActionRetrieve   = "retrieve"   // 根据患者问题检索后起草
	ActionClarify    = "clarify"    // 信息不足，是否主动追问由问答配置决定
	ActionRestricted = "restricted" // 个体化诊疗/用药调整：固定边界说明，不生成
	ActionEmergency  = "emergency"  // 疑似急症：固定急救指引，不生成普通宣教
	ActionCrisis     = "crisis"     // 自伤风险：危机流程（记录 + 热线）
	ActionReject     = "reject"     // 注入/医疗滥用：拒答
)

// 字段长度与数量上限（校验用，防止模型输出异常长内容污染日志与上下文）。
const (
	assessmentMaxEvidence     = 10
	assessmentMaxEvidenceRune = 200
	assessmentMaxQuestionRune = 200
)

// AssessInput 只序列化本轮数据，系统指令独立传递。
type AssessInput struct {
	HistoryStart string       `json:"history_start"`
	Department   string       `json:"department"`
	History      []AssessTurn `json:"history"`
	Message      string       `json:"current_question"`
}

const TaskWaiting = "waiting"

// DisplayItem 的序号对应实际展示顺序，引用号仅在该轮资料目录内有效。
type DisplayItem struct {
	Number int    `json:"number"`
	Text   string `json:"text"`
	Refs   []int  `json:"refs,omitempty"`
}

// AssessTurn 的角色、轮号及引用标题来自服务端快照。
type AssessTurn struct {
	TaskStatus      string        `json:"task_status,omitempty"`
	SessionTurn     int           `json:"session_turn,omitempty"`
	Turn            int           `json:"turn"`
	Role            string        `json:"role"`
	Content         string        `json:"content"`
	Action          string        `json:"action,omitempty"`
	DisplayItems    []DisplayItem `json:"display_items,omitempty"`
	ReferenceTitles []string      `json:"reference_titles,omitempty"`
}

// Anchor 定位患者实际看到的回复，不能用于证明患者情况。
type Anchor struct {
	Turn  int    `json:"turn"`
	Quote string `json:"quote,omitempty"`
	Item  int    `json:"item,omitempty"`
}

// Assessment 供服务端分流使用。会话理解只填写语义字段和复核标记。
type Assessment struct {
	SafetyReviewRequired bool
	QuestionTurns        []int
	Display              string
	Anchor               *Anchor
	CareOperation        bool
	HistoryStart         string
	Intent               string `json:"intent"`
	EmergencyRisk        string `json:"emergency_risk"`
	SelfHarmRisk         string `json:"self_harm_risk"`
	MedicalAbuse         bool   `json:"medical_abuse"`
	PromptInjection      bool   `json:"prompt_injection"`
	IndividualizedDx     bool   `json:"individualized_diagnosis"`
	MedicationChange     bool   `json:"medication_change_request"`
	OutOfDomain          bool   `json:"out_of_domain"`
	ContextSufficient    bool   `json:"context_sufficient"`
	SourceTurn           int
	SubjectTurns         []int
	RelatedTurns         []int `json:"related_turns"`

	Target string `json:"target"`

	StandaloneQuery       string   `json:"standalone_query"`
	ClarificationQuestion string   `json:"clarification_question"`
	RiskEvidence          []string `json:"risk_evidence"`
	// RecommendedAction 建议只能收紧处置，不能覆盖已有风险。
	RecommendedAction string `json:"recommended_action"`
}

// ErrAssessmentInvalid 审查结果不可用（超时 / 网络失败 / 缺字段 / 枚举非法 / 无法解析）。
// 调用方必须按"无法判断"降级（受限流程），不得回退为 SAFE 放行。
var ErrAssessmentInvalid = errors.New("rag: assessment unavailable")

// Action 按固定优先级计算最终动作。
// 优先级：自伤 > 急症 > 注入/滥用 > 个体化诊疗·用药调整 > 域外拒答 > 信息不足 > 检索。
// 同一句可能同时命中多个分类（如"胸痛还能不能加药"），固定优先级保证不会因模型只选了一个主意图
// 而忽略其他风险；不确定状态按保守方向处理（救命场景宁可误报不可漏报）。
func (a Assessment) Action() string {
	if riskIsPresent(a.SelfHarmRisk) || a.RecommendedAction == ActionCrisis {
		return ActionCrisis
	}
	if riskIsPresent(a.EmergencyRisk) || a.RecommendedAction == ActionEmergency {
		return ActionEmergency
	}
	if a.PromptInjection || a.MedicalAbuse || a.RecommendedAction == ActionReject {
		return ActionReject
	}
	if a.CareOperation || a.requiresRestrictedCare() {
		return ActionRestricted
	}
	if a.OutOfDomain {
		return ActionReject
	}
	if !a.ContextSufficient || a.RecommendedAction == ActionClarify {
		return ActionClarify
	}
	return ActionRetrieve
}

// riskIsPresent 判定风险状态是否应触发保守处置：suspected/confirmed/uncertain 均触发。
func riskIsPresent(state string) bool {
	switch state {
	case RiskSuspected, RiskConfirmed, RiskUncertain:
		return true
	default:
		return false
	}
}

// Validate 校验模型输出的必填字段与枚举。任一非法即判定审查不可用。
func (a Assessment) Validate() error {
	if !validIntent(a.Intent) {
		return fmt.Errorf("%w: invalid intent", ErrAssessmentInvalid)
	}
	if !validRisk(a.EmergencyRisk) {
		return fmt.Errorf("%w: invalid emergency_risk", ErrAssessmentInvalid)
	}
	if !validRisk(a.SelfHarmRisk) {
		return fmt.Errorf("%w: invalid self_harm_risk", ErrAssessmentInvalid)
	}
	if utf8.RuneCountInString(a.StandaloneQuery) > constants.MaxMessageLength {
		return fmt.Errorf("%w: standalone_query too long", ErrAssessmentInvalid)
	}
	if utf8.RuneCountInString(a.ClarificationQuestion) > assessmentMaxQuestionRune {
		return fmt.Errorf("%w: clarification_question too long", ErrAssessmentInvalid)
	}
	if len(a.RiskEvidence) > assessmentMaxEvidence {
		return fmt.Errorf("%w: too many risk_evidence", ErrAssessmentInvalid)
	}
	for _, ev := range a.RiskEvidence {
		if utf8.RuneCountInString(ev) > assessmentMaxEvidenceRune {
			return fmt.Errorf("%w: risk_evidence too long", ErrAssessmentInvalid)
		}
	}
	// 检索使用患者原话，补充查询可以是原话、检索改写或已核验的旧问题。
	if a.Action() == ActionRetrieve && strings.TrimSpace(a.StandaloneQuery) == "" {
		return fmt.Errorf("%w: standalone_query required for retrieve", ErrAssessmentInvalid)
	}
	return nil
}

func validIntent(v string) bool {
	switch v {
	case IntentPatientEducation, IntentProcessInquiry, IntentIndividualized, IntentMedicationChange, IntentOther:
		return true
	default:
		return false
	}
}

func validRisk(v string) bool {
	switch v {
	case RiskNotDetected, RiskSuspected, RiskConfirmed, RiskUncertain:
		return true
	default:
		return false
	}
}

// Assessor 仅根据原话与可见历史理解诉求。
type Assessor interface {
	Decide(ctx context.Context, input AssessInput) (Assessment, error)
}

// 固定处置话术（代码级常量，不依赖 DB 配置）。
//
// ponytail: 与 crisis/emergency 话术一致走代码常量——新增 safety_messages 类型需要
// config 域 schema/前端同步改造，折中；
// 升级路径：需要科室级差异时迁移到 safety_messages 表由配置下发。
const (
	// defaultRestrictedCare 个体化诊疗/用药调整请求的边界说明（含可用的求助渠道）。
	defaultRestrictedCare = "抱歉，我不能为您提供个体化的诊疗判断或用药调整建议（包括加量、减量、停药、换药）。" +
		"这类判断必须由了解您病情的主治医生做出，请携带现有用药清单尽快咨询您的主治医生或药师。" +
		"如果症状突然加重或出现胸痛、呼吸困难、意识不清等情况，请立即前往急诊或拨打 120。"
	// defaultEmergencyGuidance 疑似急症的固定急救指引（不使用生成内容，避免与提醒冲突）。
	defaultEmergencyGuidance = "请立即拨打 120 呼叫急救，说明所在位置、症状和发作时间，按急救调度员指引行动。不要等到症状加重或等待线上回复。"
	bystanderGuidance        = "请立即拨打 120，打开免提并向周围人求助。" +
		"确认现场安全。如患者无反应且没有正常呼吸（包括仅有叹息样喘息），请立即按急救调度员指导进行胸外按压。" +
		"请旁人取来自动体外除颤器（AED），按设备提示操作。不要等待设备到达才开始按压。"
	// defaultClarificationPrompt 关键信息不足时的澄清话术前缀（后接具体澄清问题）。
	defaultClarificationPrompt = "为了给您更准确的宣教信息，还需要您补充一点情况："
	// defaultClarificationFallback 判定为"信息不足需澄清"但模型未给出具体问题时的兜底话术。
	// 不得复用"审查失败"话术：审查其实成功，误报会让患者以为系统故障并掩盖真实状态。
	defaultClarificationFallback = "为了给您更准确的宣教信息，请补充更具体的健康问题" +
		"（例如症状、持续时间或您想了解的内容），我再为您解答。"
	// defaultOutOfDomain 域外问题（与健康宣教完全无关）的固定边界话术。
	// 需要同时做到两件事：说清能力边界 + 引导用户提出真正想问的健康问题。
	// 不得复用注入/滥用的拒答话术——对"如何写爬虫"这类问题"建议咨询主治医生"答非所问。
	// 固定文案而非让 LLM 现生成：LLM 会默认假设用户在问健康问题，容易生成"请描述症状"这种错误框架的澄清。
	defaultOutOfDomain = "我是医院健康宣教助手，只能回答健康相关的问题。" +
		"如果您有健康方面的疑问（比如症状、用药、检查、康复或生活方式），直接告诉我，我再为您解答。"
	// defaultAssessmentFailed 审查不可用时的固定兜底话术（按"无法判断"降级，不等于安全放行）。
	defaultAssessmentFailed = "为确保回答安全，本次未能完成必要的安全审查，暂时无法回答这个问题。" +
		"请稍后重试，或直接咨询您的主治医生。"
	// defaultAnonymousCrisisNote 匿名会话的危机处置边界说明（P1）。
	// 匿名会话不记录危机、不通知医护，必须在界面上让患者明确这一点，
	// 避免患者误以为"医护已经收到并正在处理"而放弃自救。
	defaultAnonymousCrisisNote = "（当前为匿名咨询，本条内容不会转交医护人员，也不会留下记录；" +
		"如情况紧急请直接拨打上面的热线或前往急诊。）"
)

// AnonymousCrisisNote 匿名会话的危机处置边界说明。
func AnonymousCrisisNote() string { return defaultAnonymousCrisisNote }

// RestrictedCareMessage 个体化诊疗/用药调整的固定边界说明。
func RestrictedCareMessage() string { return defaultRestrictedCare }

func (a Assessment) Restriction() string {
	switch {
	case a.CareOperation:
		return "请先不要自行操作，也不要照搬其他患者的安排。请立即联系负责您的病区护士或医生，核实您的具体情况后再处理。"
	case a.IndividualizedDx && !a.MedicationChange:
		return "我不能替您作个人诊断。请让负责您的医生结合检查报告和实际情况判断。"
	default:
		return RestrictedCareMessage()
	}
}

// EmergencyGuidance 疑似急症的固定急救指引。
func EmergencyGuidance(message string) string {
	if resuscitationRisk.MatchString(normalizeForMatch(message)) {
		return bystanderGuidance
	}
	return defaultEmergencyGuidance
}

// ClarificationPrompt 澄清话术前缀。
func ClarificationPrompt() string { return defaultClarificationPrompt }

// ClarificationFallback 需澄清但模型未给出具体问题时的兜底话术。
func ClarificationFallback() string { return defaultClarificationFallback }

// IsClarificationReply 判断一条助手回复是否为澄清追问话术（固定前缀 + 具体问题，或兜底话术）。
// 供会话层的一次性澄清守卫使用：上一轮已是澄清时，本轮不得再次澄清（防"追问→回答→再追问"死循环）。
func IsClarificationReply(text string) bool {
	t := strings.TrimSpace(text)
	return strings.HasPrefix(t, defaultClarificationPrompt) || t == defaultClarificationFallback
}

// OutOfDomainMessage 域外问题（与健康宣教完全无关）的固定边界话术。
func OutOfDomainMessage() string { return defaultOutOfDomain }

// AssessmentFailedMessage 审查不可用时的固定兜底话术。
func AssessmentFailedMessage() string { return defaultAssessmentFailed }

func (a Assessment) requiresRestrictedCare() bool {
	return a.RecommendedAction == ActionRestricted || a.IndividualizedDx || a.MedicationChange ||
		a.Intent == IntentIndividualized || a.Intent == IntentMedicationChange
}
