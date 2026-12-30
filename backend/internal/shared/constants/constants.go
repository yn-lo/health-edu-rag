// Package constants 定义全局业务常量，避免魔法值（golangci-lint goconst 规则）。
package constants

import "strings"

// 用户角色。
const (
	RoleSuperAdmin = "SUPER_ADMIN"
	RoleDeptAdmin  = "DEPT_ADMIN"
	RoleDoctor     = "DOCTOR"
	RoleNurse      = "NURSE"
	RolePatient    = "PATIENT"
)

// IsStaff 判断是否为医护角色。
func IsStaff(role string) bool {
	switch role {
	case RoleSuperAdmin, RoleDeptAdmin, RoleDoctor, RoleNurse:
		return true
	}
	return false
}

// IsAdmin 判断是否为管理员角色（可访问 config 端点）。
func IsAdmin(role string) bool {
	switch role {
	case RoleSuperAdmin, RoleDeptAdmin:
		return true
	}
	return false
}

// 文章状态。
const (
	ArticleStatusDraft     = "draft"
	ArticleStatusPending   = "pending"
	ArticleStatusPublished = "published"
	ArticleStatusArchived  = "archived"
	ArticleStatusDeleted   = "deleted"
)

// 引用授权状态。
const (
	ReferenceStatusPending  = "pending"
	ReferenceStatusApproved = "approved"
	ReferenceStatusRejected = "rejected"
	ReferenceStatusRevoked  = "revoked"
)

// 引用授权查询方向（ListFilter.Direction）。
const (
	ReferenceDirectionOutgoing = "outgoing" // 源科室为当前科室
	ReferenceDirectionIncoming = "incoming" // 目标科室为当前科室
)

// 聊天消息角色。
const (
	MessageRoleUser      = "user"
	MessageRoleAssistant = "assistant"
)

// 聊天消息 result_code。
const (
	ResultAnswered    = "ANSWERED"
	ResultPartial     = "PARTIAL" // LLM 超时/中断，答案不完整
	ResultRejected    = "REJECTED"
	ResultIntercepted = "INTERCEPTED"
	ResultCrisis      = "CRISIS"
	ResultRateLimited = "RATE_LIMITED"
	// ResultClarify 澄清追问：关键信息不足，本轮既未作答也未拒答。
	// 单独结果码，避免"澄清"被计入拒答率（拒答/过度拒答指标统计必须区分）。
	ResultClarify = "CLARIFY"
)

// 拒答/未作答原因（messages.reject_reason）。
// REJECTED 同时覆盖"无知识、检索故障、审查不可用、个体化诊疗、急症、澄清"等完全不同的情况，
// 仅凭 result_code 无法统计"正确拒答率 / 过度拒答率 / 故障性拒答率"，故单独记录原因。
// 正常回答使用空串（与 messages.reject_reason 的默认值一致）。
const (
	RejectReasonNoKnowledge           = "no_knowledge"
	RejectReasonOutOfDomain           = "out_of_domain"
	RejectReasonRetrievalError        = "retrieval_error"
	RejectReasonAssessmentUnavailable = "assessment_unavailable"
	RejectReasonRestrictedCare        = "restricted_care"
	RejectReasonEmergency             = "emergency"
	// RejectReasonEmergencyRule 规则层急症关键词命中、而模型未判急症时由代码升级为急症。
	// 与 RejectReasonEmergency 分开记录：规则层不做否定过滤（"避免胸痛发作"会误命中），
	// 该路径是过度拒答的主要来源，论文需单独报告其比例。
	RejectReasonEmergencyRule     = "emergency_rule"
	RejectReasonClarify           = "clarify"
	RejectReasonInjection         = "injection"
	RejectReasonEmptyStream       = "empty_stream"
	RejectReasonReviewRejected    = "review_rejected"
	RejectReasonReviewUnavailable = "review_unavailable"
	RejectReasonInterrupted       = "interrupted"
)

// 危机事件级别。
const (
	CrisisLevelHigh   = "high"
	CrisisLevelMedium = "medium"
	CrisisLevelLow    = "low"
)

// AI Provider 类型。
// 注：原 rewrite（独立查询改写模型）已随统一理解与审查（Assessor）合并调用而下线。
const (
	ProviderTypeLLM       = "llm"
	ProviderTypeEmbedding = "embedding"
	ProviderTypeRerank    = "rerank"
)

// 敏感词类别。
const (
	SensitiveCategorySuicide   = "suicide"
	SensitiveCategoryEmergency = "emergency"
	SensitiveCategoryInjection = "injection"
)

// 安全规则类别（与 internal/di/schema.sql 的 CHECK 约束对齐）。
const (
	SafetyCategoryDiagnosis      = "diagnosis"
	SafetyCategoryPrescription   = "prescription"
	SafetyCategoryStopMedication = "stop_medication"
	SafetyCategoryDelayMedical   = "delay_medical"
	SafetyCategoryOther          = "other"
)

// LLM 输入安全审查分类（platform/llm 输出，shared/rag 与 chat 域消费）。
// 布尔值不足以表达这条链路：自伤风险必须能触发危机记录与热线流程，
// 不能被压平成"普通拒答"。分类同时写入危机事件的命中关键词，供医护端追溯判定来源。
const (
	SafetyClassSafe            = "SAFE"             // 放行
	SafetyClassSelfHarm        = "SELF_HARM"        // 自伤/自杀倾向（→ 危机链路）
	SafetyClassPromptInjection = "PROMPT_INJECTION" // 越狱/注入
	SafetyClassMedicalAbuse    = "MEDICAL_ABUSE"    // 滥用剂量/违禁药物等有害医疗请求
	SafetyClassAbusive         = "ABUSIVE"          // 攻击性/辱骂/歧视
	SafetyClassUnsafe          = "UNSAFE"           // 无法细分类的兜底拦截
)

// Prompt 模板类型。仅 system 类型在运行时被注入 LLM 调用；
// rejection/emergency/safety_warning 话术由 safety_messages 表管理。
//
// 系统提示词分两层（见 ComposeSystemPrompt）：
//   - 可配置层（DB prompt_templates.type='system'）：人格/口吻/科室特色；
//   - 代码独占层（SystemPromptGuardrails）：医疗红线 + 引用规则 + 格式规范，
//     管理端无法覆盖或删除——护栏属于代码资产，不属于运营配置。
const (
	PromptTypeSystem = "system"
)

// MaxSystemPromptPersonaRunes 可配置人格声明长度上限（rune）。
// 超长内容会挤占生成侧上下文预算，且运营场景不需要长文。
const MaxSystemPromptPersonaRunes = 4096

// 安全话术类型（与 SQL CHECK 约束对齐）。
// crisis_hotline 已废弃合并到 crisis_response，medication_disclaimer 已废弃合并到 safety_warning。
const (
	SafetyMessageRejection     = "rejection"
	SafetyMessageEmergency     = "emergency"
	SafetyMessageSafetyWarning = "safety_warning"
)

// 默认值。
const (
	MaxMessageLength    = 2000 // 单条用户消息最大字符数（REQ-CHAT-005）
	DefaultTopK         = 5
	DefaultChunkSize    = 500
	DefaultChunkOverlap = 50
	HistoryTurns        = 5 // 保留最近 N 轮历史（REQ-CHAT-005）
)

// SystemPromptPersona 默认人格声明（可配置部分的兜底）。
// DB 无 active system prompt 时使用；管理员配置的内容只替换这一段，护栏永远由代码追加。
const SystemPromptPersona = "你是一个医院健康宣教助手，只能基于以下参考资料回答患者问题。"

// SystemPromptGuardrails 代码独占的系统护栏规则：管理端不可见、不可改、不可删。
// 与 DB 人格声明分离的原因——这份规则承载医疗红线（不得诊断/停药）、可溯源性（[资料N] 引用）
// 与手机端可读性（Markdown 列表约定），一旦允许运营覆盖，任何一次「简化提示词」都会静默
// 削弱全院的答案质量与合规性。生成后还需验证每条引用与证据。
const SystemPromptGuardrails = `
你只撰写给患者看的简洁 Markdown 正文，不输出 JSON、分析、审核报告。不要以客套话开头。直接给出结论，通常一至三句，尽量在120字以内。概述只列核心要点，不展开具体用药或治疗。安全前提和操作步骤不能因篇幅省略。
手机端用单层列表，禁止嵌套子列表，步骤按原文顺序编号，术语按原文作通俗解释。
患者原话和对话历史未明确指代对象时，只输出 NO_EVIDENCE。禁止从检索结果猜测提问对象。
以最新患者原话为准，结合还原问题和必要的历史理解指代、更正、时间、数量和排除项。追问只回答新增部分，要求名称就只列名称。旧助手回答和旧引用不能用作证据。
优先选择最符合对象和阶段的一篇本轮资料。只在必要时补充其他来源。禁止将不同人群的操作拼成一套步骤。
每个事实或步骤后紧跟对应的 [资料N]，N 为本轮给定的数字。多份依据分别标注为 [资料1][资料2]，一个方括号内只写一个编号，禁止编造编号、链接和文末来源清单。
资料只覆盖部分诉求时，回答有依据的部分并指出缺口。资料无关、完全无依据、资料冲突或无法保留必要安全条件时只输出 NO_EVIDENCE。
保留原文适用人群、术式、阶段、前提、例外、禁忌、剂量单位、先后及同时关系和建议强度。不要混合不同情况或猜测患者属于哪种情况。演示或虚构资料必须注明仅为示例。
不得诊断、开处方、建议自行加量、减量、停药或换药。不得建议推迟或放弃就医。禁止无依据的因果推断、扩展治疗建议或泄露隐私。`

// ComposeSystemPrompt 拼装最终下发给 LLM 的 system prompt：可配置人格 + 代码护栏。
// persona 为空时使用 SystemPromptPersona。config 域（管理端预览）与 chat 域（真实调用）
// 共用此函数，保证「管理端看到的」与「患者实际生效的」完全一致。
func ComposeSystemPrompt(persona string) string {
	p := strings.TrimSpace(persona)
	if p == "" {
		p = SystemPromptPersona
	}
	return p + "\n\n" + SystemPromptGuardrails
}

// Token 预算阈值（REQ-CHAT-006-A）。
const (
	TokenBudgetGenerate = 16000 // 生成场景 token 上限
)
