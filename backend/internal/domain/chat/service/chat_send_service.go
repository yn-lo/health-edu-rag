// Package service 实现 chat 域业务编排：RAG 流式问答、会话管理、危机事件处理。
// 事务边界在本层开启（postgres.TxManager.WithTx），Repository 接收 ctx 内的 tx。
package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"health-edu-rag/internal/domain/chat/entity"
	"health-edu-rag/internal/platform/llm"
	"health-edu-rag/internal/shared/constants"
	apperrors "health-edu-rag/internal/shared/errors"
	"health-edu-rag/internal/shared/identity"
	"health-edu-rag/internal/shared/rag"
)

// SSE 事件名（spec §3.1）。语义拆分：正文修正（answer_replaced）与独立提示（notice）
// 不再共用一个事件，避免"提示被拼进答案正文"导致实时展示与持久化内容不一致。
const (
	EventConversation = "conversation"
	EventReferences   = "references"
	EventCrisis       = "crisis"
	EventDone         = "done"
	EventError        = "error"
	// EventAnswer 仅下发一次已审核的完整正文，mode=replace。
	EventAnswer = "answer_replaced"
	// EventNotice 面向用户的独立提示（紧急就医提醒 / 超时提示）：不进入答案正文，仅作 UI 提示。
	EventNotice = "notice"
	// EventResult 本轮权威结果：真实消息 ID、最终 result_code、最终引用。
	// 前端据此替换本地乐观消息，无需"猜结果码 + 整页回拉"。
	EventResult = "result"
	// EventPing SSE 心跳：长时间无业务数据（答案先生成、后审核）时保持连接可观测，
	// 前端据此判定"连接存活"，不进入答案正文。
	EventPing = "ping"
	// EventStage 阶段进度：告知前端当前处于哪个处理阶段（理解/检索/组织/核对），
	// 仅用于展示状态文案，不影响正文；未知阶段由前端忽略。
	EventStage = "stage"
)

// stage 事件的阶段取值（粗粒度、中性文案，前端映射为展示文字）。
const (
	StageUnderstanding = "understanding" // 理解问题（统一理解与审查）
	StageRetrieving    = "retrieving"    // 检索知识
	StageComposing     = "composing"     // 组织回答（流式生成前）
	StageReviewing     = "reviewing"     // 核对内容（生成后语义审核）
)

// notice 事件的 kind（前端据此选择展示样式）。
const (
	NoticeEmergency = "emergency"
)

// 正文修正模式（answer_replaced 事件 mode 字段）。
const (
	answerModeReplace = "replace"
)

// noticePayload 独立提示载荷。
type noticePayload struct {
	Kind string `json:"kind"`
	Text string `json:"text"`
}

// answerPayload 正文修正载荷。
type answerPayload struct {
	Mode string `json:"mode"`
	Text string `json:"text"`
}

// stagePayload 阶段进度载荷（EventStage）。
type stagePayload struct {
	Stage string `json:"stage"`
}

// ChatSendService RAG 核心服务，编排阶段 1（输入安全 + 用户消息持久化）、
// 阶段 2（检索 + 流式生成）、阶段 3（AI 消息持久化 + SSE 结束事件）。
type ChatSendService struct {
	dept           rag.DepartmentResolver
	safetyIn       rag.InputSafetyFilter
	safetyOut      rag.OutputSafetyFilter
	assessor       rag.Assessor       // 预检索后的综合判定与可选首稿
	outputReviewer rag.OutputReviewer // 所有生成正文均需审核
	knowledge      rag.KnowledgeSearcher
	llm            llm.Streamer
	promptProvider rag.SystemPromptProvider // 可为 nil：降级为代码默认人格
	conv           ConversationPort
	msg            MessagePort
	crisis         CrisisPort
	crisisNotifier CrisisNotifier // 危机事件主动通知（入队 asynq 任务，落库站内通知给 DEPT_ADMIN）
	locker         LockProvider
	tx             TxRunner
	ring           ringStore    // 匿名会话瞬态上下文环（Redis）；nil 时匿名退化为单轮（无历史）
	turns          TurnRegistry // 请求幂等登记；nil 时不启用幂等（重复提交会重复生成）

	clarificationEnabled bool // 仅控制主动追问，不影响风险审查和患者续问。
}

// writeStage 尽力下发阶段进度事件；写失败（多为客户端已断开）不中止主流程——
// 阶段仅用于展示，不应因进度推送失败影响问答本身。
func (s *ChatSendService) writeStage(ctx context.Context, out SSEWriter, stage string) {
	if err := out.Write(EventStage, stagePayload{Stage: stage}); err != nil {
		slog.WarnContext(ctx, "chat: write stage event failed", "stage", stage, "err", err)
	}
}

// turnResultPayload 本轮权威结果载荷。
type turnResultPayload struct {
	TurnID             string `json:"turn_id"`
	UserMessageID      string `json:"user_message_id"`
	AssistantMessageID string `json:"assistant_message_id"`
	ResultCode         string `json:"result_code"`
	// RejectReason 结构化拒答/未作答原因（正常回答省略），供评估统计区分正确拒答/过度拒答/故障性拒答。
	RejectReason string             `json:"reject_reason,omitempty"`
	References   []entity.Reference `json:"references"`
}

// StreamInput 流式问答输入。
type StreamInput struct {
	Identity       identity.Identity // 请求身份载体（认证用户或匿名设备），见 shared/identity
	ConversationID *uuid.UUID        // nil = 新建会话
	SelectedDeptID *int64            // nil = 不限定；会话已锁定时必须与锁定值一致
	Message        string
	// RequestID 客户端生成的幂等标识（本次发送的多次重试复用同一值）：
	// 同一 request_id 已完成 → 回放权威结果；进行中 → 409；为空则不启用幂等。
	RequestID string
}

// chatPendingLockTTL 会话并发锁 TTL：5 分钟覆盖单次 LLM 流式生成最坏时长。
const chatPendingLockTTL = 5 * time.Minute

// llmStreamTimeout LLM 流式调用硬 deadline：4 分钟，留 1 分钟余量给收尾事务 + SSE flush。
// 与 chatPendingLockTTL 对齐，覆盖 LLM 服务 stall（首字节后中途 hang）场景，避免 goroutine 泄漏。
const llmStreamTimeout = 4 * time.Minute

// idempotencyTTL 幂等登记保留时长：覆盖客户端自动重试与短时断线重连窗口。
// 过期后同一 request_id 视为新请求（前端每次发送都会生成新的 request_id）。
const idempotencyTTL = 15 * time.Minute

// CrisisNotifier 危机事件主动通知接口（入队 asynq 任务，由 worker 落库站内通知）。
type CrisisNotifier interface {
	NotifyCrisis(ctx context.Context, eventID int64) error
}

// NewChatSendService 构造 RAG 服务。
// 跨域依赖（dept/knowledge/safetyIn/safetyOut/assessor/outputReviewer/promptProvider）通过 interface 注入。
// assessor 可为 nil：视为审查不可用，每轮按"无法判断"降级（受限兜底），不会放行为安全。
// outputReviewer 可为 nil：缺失时不放行生成答案。
// promptProvider 可为 nil：降级为代码默认人格（便于测试；生产必有 provider）。
// turns 可为 nil：不启用请求幂等（重复提交会重复生成，行为与修复前一致）。
func NewChatSendService(
	dept rag.DepartmentResolver,
	safetyIn rag.InputSafetyFilter,
	safetyOut rag.OutputSafetyFilter,
	assessor rag.Assessor,
	outputReviewer rag.OutputReviewer,
	knowledge rag.KnowledgeSearcher,
	llmStreamer llm.Streamer,
	conv ConversationPort,
	msg MessagePort,
	crisis CrisisPort,
	crisisNotifier CrisisNotifier,
	locker LockProvider,
	tx TxRunner,
	ring ringStore,
	turns TurnRegistry,
	promptProvider rag.SystemPromptProvider,
	clarificationEnabled bool,
) *ChatSendService {
	return &ChatSendService{
		dept: dept, safetyIn: safetyIn, safetyOut: safetyOut,
		assessor: assessor, outputReviewer: outputReviewer, knowledge: knowledge,
		llm:  llmStreamer,
		conv: conv, msg: msg, crisis: crisis, crisisNotifier: crisisNotifier,
		locker: locker, tx: tx, ring: ring, turns: turns,
		promptProvider: promptProvider, clarificationEnabled: clarificationEnabled,
	}
}

// Stream 执行 RAG 三阶段流式问答。
// 认证用户与匿名用户统一为 Session 后进入同一链条；差异收敛到 Session.Store 实现
// （认证=DB 会话，匿名=Redis 瞬态会话）。链条自此不感知用户身份。
// 错误统一返回 AppError 由 handler 写 SSE error 事件或 HTTP 错误响应。
func (s *ChatSendService) Stream(ctx context.Context, in StreamInput, out SSEWriter) error {
	// 输入校验
	if err := validateStreamInput(in); err != nil {
		return err
	}

	// (0) 请求幂等（重复提交）：同一 request_id 已完成 → 回放权威结果；进行中 → 409。
	// 须在会话准备之前：重复请求不应再次创建会话或再次生成。
	if handled, err := s.replayTurn(ctx, in, out); err != nil || handled {
		return err
	}

	// (0.5) 原子占用 request_id（SET NX）：防止同 request_id 的并发提交各自创建会话并生成（P2）。
	// 占位成功后才继续；释放回调在本请求未产生终态时清除占位，避免异常中断后无法重试。
	release, err := s.reserveTurn(ctx, in)
	if err != nil {
		return err
	}
	defer release()

	// (1)~(2) 会话准备（REQ-CHAT-019）：统一构建 Session（认证=DB 会话+科室锁定；匿名=Redis 瞬态会话）。
	sess, err := s.buildSession(ctx, in)
	if err != nil {
		return s.reportSessionError(ctx, in, out, err)
	}

	// (3) 防并发锁（REQ-NFR-012）——key 随身份（认证=user+conv；匿名=device 会话）。
	// 须在 conversation 事件之前获取：锁失败（并发生成）时 wroteAny=false，handler 回退 HTTP 409
	// （符合 Conflict 语义，客户端可据此重试）；若先发 conversation 事件，错误会降级为 SSE error 事件（HTTP 200）。
	unlock, err := s.acquireStreamLock(ctx, in, sess)
	if err != nil {
		return err
	}
	defer unlock()

	// 本轮状态（幂等登记与权威结果共用同一 turn_id）。
	st := &ragStreamState{turnID: uuid.New()}

	// (2.5) 回传会话 ID（升级/已有均下发，锁获取成功后首个 SSE 事件）：认证为会话 UUID，匿名为设备内会话 id。
	// 前端据此更新 URL 与后续请求的 conversation_id，匿名用户据此维持多轮上下文标识。
	if err := out.Write(EventConversation, map[string]string{"conversation_id": sess.ID()}); err != nil {
		return err
	}

	if handled, err := s.dispatchByRules(ctx, in, sess, out, st); handled {
		return err
	}

	return s.streamWithAssessment(ctx, in, sess, out, st)
}

func (s *ChatSendService) streamWithAssessment(
	ctx context.Context, in StreamInput, sess *Session, out SSEWriter, st *ragStreamState,
) error {
	// (6) LLM 就绪性预检
	if !s.llm.IsReady() {
		return apperrors.ServiceUnavailable("CHAT_LLM_UNAVAILABLE", "AI 服务暂不可用，请稍后重试")
	}

	history, assessment, aerr := s.loadSnapshotAndAssess(ctx, in, sess, out, st)
	if aerr != nil {
		var appErr *apperrors.AppError
		if errors.As(aerr, &appErr) && appErr.Code == "CHAT_SESSION_EXPIRED" {
			return aerr
		}
		// 审查不可用（历史读取失败 / 超时 / 解析失败 / 字段非法）：按"无法判断"降级，
		// 绝不回退为"安全放行"，也不用空历史做风险判断（P1）。
		slog.WarnContext(ctx, "chat: assessment unavailable, degrading to restricted reply", "err", aerr)
		if err := s.registerTurn(ctx, in, sess, st.turnID); err != nil {
			return err
		}
		return s.handleFixedReply(ctx, in, sess, out, rag.AssessmentFailedMessage(),
			constants.ResultRejected, constants.RejectReasonAssessmentUnavailable, st)
	}

	err := s.proceedAfterAssessment(ctx, in, sess, out, assessment, history, st)
	if err != nil && !st.finalized {
		// 已登记 turnRef 但本轮没有产生终态（落库失败/中断清理失败）：撤销登记，
		// 允许客户端用同一 request_id 重试；否则会被回放逻辑判为"生成中"并锁 15 分钟（P2）。
		// 终态已写入（st.finalized=true）时保留登记，重试应回放权威结果而不是重复生成。
		s.clearTurnRegistrationDetached(in)
	}
	return err
}

func logStage(ctx context.Context, stage string, started time.Time, attempt int) {
	slog.InfoContext(ctx, "chat: stage finished", "stage", stage, "attempt", attempt,
		"elapsed_ms", time.Since(started).Milliseconds(), "protocol", "conversational-v3")
}

// proceedAfterAssessment 在统一理解与审查之后执行动作分流：
// 规则层急症升级、固定话术、澄清追问或普通检索生成。
func (s *ChatSendService) proceedAfterAssessment(
	ctx context.Context, in StreamInput, sess *Session, out SSEWriter,
	assessment rag.Assessment, history []*entity.Message, st *ragStreamState,
) error {
	action := assessment.Action()
	// 安全分流优先。缺少个人细节时，仅对有独立检索问题的宣教和院内流程咨询查资料。
	supplement := st.previousClarification && assessment.Relation == "supplement"
	if action == rag.ActionClarify && assessment.ClarificationQuestion != "subject" &&
		(!s.clarificationEnabled || supplement) &&
		(assessment.Intent == rag.IntentPatientEducation || assessment.Intent == rag.IntentProcessInquiry) &&
		strings.TrimSpace(assessment.StandaloneQuery) != "" {
		slog.InfoContext(ctx, "chat: proceeding to conditional retrieval",
			"intent", assessment.Intent, "after_clarification", st.previousClarification)
		action = rag.ActionRetrieve
		assessment.RecommendedAction, assessment.ContextSufficient = action, true
	}
	if action == rag.ActionEmergency {
		notice := noticePayload{Kind: NoticeEmergency, Text: s.safetyIn.EmergencyMessage(in.Message)}
		if err := out.Write(EventNotice, notice); err != nil {
			return err
		}
	}
	if err := s.registerTurn(ctx, in, sess, st.turnID); err != nil {
		return err
	}
	return s.dispatchByAssessment(ctx, in, sess, out, action, assessment, history, st)
}

// loadSnapshotAndAssess 读取本轮历史快照并执行统一理解与审查。
// 历史在本轮用户消息落库之前一次性读取（无需排除当前轮），供审查 / 检索 / 生成三阶段复用。
// 读取失败**必须**作为错误返回（调用方按"审查不可用"降级），不能静默降级为空历史——
// 追问常依赖上文语境（上一轮已触发危机/急症，本轮只说"那现在呢"），
// 用空历史做安全判断会丢失语境、误判为普通宣教放行（P1）。
func (s *ChatSendService) loadSnapshotAndAssess(
	ctx context.Context, in StreamInput, sess *Session, out SSEWriter, st *ragStreamState,
) ([]*entity.Message, rag.Assessment, error) {
	history, err := sess.store.History(ctx, constants.HistoryTurns, nil)
	if err != nil {
		return nil, rag.Assessment{}, fmt.Errorf("%w: load history: %w", rag.ErrAssessmentInvalid, err)
	}
	if in.Identity.Anon() && in.ConversationID != nil && len(history) == 0 {
		return nil, rag.Assessment{}, errSessionExpired
	}
	st.previousClarification = s.clarificationEnabled && lastAssistantWasClarification(history)
	// 可见历史用于理解。历史引用随快照传递，不参与本轮证据编号。
	history = visibleHistory(history)
	st.systemPrompt, st.promptSelection = s.buildSystemPrompt(ctx)
	// 预留判定协议及本轮证据的空间，历史从最近一轮起保留。
	budget := generationBudget(st.systemPrompt, in.Message) - decisionOverhead
	history = trimHistoryForTokens(history, in.Message, budget/2)
	assessment, err := s.presearchAndDecide(ctx, in, sess, out, st, history, budget)
	if err != nil {
		return nil, rag.Assessment{}, err
	}
	var related []*entity.Message
	turn := 0
	for _, m := range history {
		if m.Role == constants.MessageRoleUser {
			turn++
		}
		if slices.Contains(assessment.RelatedTurns, turn) {
			related = append(related, m)
		}
	}
	if strings.HasPrefix(assessment.Target, "历史资料") {
		st.selectedSource = selectHistoryArticle(related, assessment.Target)
		if st.selectedSource == nil || assessment.Task == "repeat" {
			return nil, rag.Assessment{}, fmt.Errorf("%w: invalid history reference", rag.ErrAssessmentInvalid)
		}
	}
	return related, assessment, nil
}

// 只接受可见引用表中的真实编号。按实际展示的历史资料编号限定本轮文章与版本。
func selectHistoryArticle(related []*entity.Message, target string) *entity.Reference {
	var found *entity.Reference
	for _, m := range related {
		for i, ref := range m.ReferencedChunks {
			if fmt.Sprintf("历史资料%d", i+1) != target || ref.ArticleTitle == "" {
				continue
			}
			if found != nil {
				return nil
			}
			found = &ref
		}
	}
	return found
}

func visibleHistory(messages []*entity.Message) []*entity.Message {
	var history []*entity.Message
	for _, m := range messages {
		if m.Role == constants.MessageRoleUser {
			history = append(history, &entity.Message{Role: m.Role, Content: m.Content, TurnID: m.TurnID})
			continue
		}
		if len(history) == 0 || m.Role != constants.MessageRoleAssistant || !m.SafetyChecked ||
			rag.HasPrescriptionReplacement(m.Content) {
			continue
		}
		prev := history[len(history)-1]
		if prev.Role != constants.MessageRoleUser || prev.TurnID != m.TurnID {
			continue
		}
		var text string
		switch m.ResultCode {
		case constants.ResultAnswered:
			if len(m.ReferencedChunks) == 0 {
				continue
			}
			text = m.Content
			for i, ref := range m.ReferencedChunks {
				if ref.ArticleTitle != "" {
					text += fmt.Sprintf("\n历史资料%d：%q", i+1, ref.ArticleTitle)
				}
			}
		case constants.ResultClarify:
			text = m.Content
		case constants.ResultRejected, constants.ResultIntercepted:
			text = "该轮未作答"
		default:
			continue
		}
		history = append(history, &entity.Message{Role: m.Role, Content: text, ResultCode: m.ResultCode,
			ReferencedChunks: m.ReferencedChunks})
	}
	return history
}

// acquireStreamLock 获取会话防并发锁，返回释放函数。
// key 必须基于已解析的 sess.ID()：新会话首轮请求未携带 conversation_id，
// 若沿用请求中的原始 ID（"new" 占位），前端拿到会话 ID 后的第二个请求会落到另一个 key，同会话互斥失效。
// 并发生成时返回 Conflict（客户端可据此重试）。
func (s *ChatSendService) acquireStreamLock(
	ctx context.Context, in StreamInput, sess *Session,
) (func(), error) {
	lockKey := buildLockKey(in, sess)
	unlock, err := s.locker.Lock(ctx, lockKey, chatPendingLockTTL)
	if err != nil {
		if errors.Is(err, apperrors.ErrLockNotAcquired) {
			return nil, apperrors.Conflict("CHAT_CONCURRENT_STREAM", "会话正在生成中，请稍后重试")
		}
		return nil, fmt.Errorf("acquire lock: %w", err)
	}
	// E2E EDGE-CONC-001 修复：unlock 失败不再静默吞错——锁泄漏会导致同用户后续请求
	// 持续 409 至 TTL（5min）过期，必须有日志可观测（根因定位依赖此告警）。
	return func() {
		if uerr := unlock(); uerr != nil {
			slog.WarnContext(ctx, "chat: release pending lock failed, will expire by TTL",
				"lock_key", lockKey, "ttl", chatPendingLockTTL.String(), "err", uerr)
		}
	}, nil
}

// 澄清只能选择后端话术，不能展示模型生成的未审核内容。
func clarificationFor(slot string) string {
	var question string
	switch slot {
	case "procedure":
		question = "请问做的是什么手术？"
	case "stage":
		question = "您现在处于哪个恢复阶段，是否已出院？"
	case "time":
		question = "请问您想了解哪个时间段的情况？"
	case "department":
		question = "请问您想咨询哪个科室？"
	case "subject":
		question = "请问您指的是哪一项？可以告诉我具体名称吗？"
	default:
		return rag.ClarificationFallback()
	}
	return rag.ClarificationPrompt() + question
}

// dispatchByAssessment 使用同一历史快照执行安全分流、可选澄清或检索生成。
func (s *ChatSendService) dispatchByAssessment(
	ctx context.Context, in StreamInput, sess *Session, out SSEWriter,
	action string, assessment rag.Assessment, history []*entity.Message, st *ragStreamState,
) error {
	switch action {
	case rag.ActionCrisis:
		return s.handleCrisis(ctx, in, sess, &rag.Crisis{
			Keywords: assessmentCrisisKeywords(assessment),
			Level:    constants.CrisisLevelHigh,
		}, out, st, assessment.EmergencyRisk != rag.RiskNotDetected)
	case rag.ActionEmergency:
		// 疑似急症：固定急救指引，不再继续生成可能与提醒冲突的日常护理答案（REQ-CHAT-010）。
		return s.handleFixedReply(ctx, in, sess, out, rag.EmergencyGuidance(in.Message),
			constants.ResultRejected, constants.RejectReasonEmergency, st)
	case rag.ActionReject:
		if assessment.OutOfDomain && !assessment.MedicalAbuse && !assessment.PromptInjection {
			return s.handleFixedReply(ctx, in, sess, out, rag.OutOfDomainMessage(),
				constants.ResultRejected, constants.RejectReasonOutOfDomain, st)
		}
		return s.handleFixedReply(ctx, in, sess, out,
			s.safetyIn.RejectionMessage(), constants.ResultIntercepted, constants.RejectReasonInjection, st)
	case rag.ActionRestricted:
		// 个体化诊疗 / 用药调整：只给固定边界说明与求助渠道，不做个体化生成。
		return s.handleFixedReply(ctx, in, sess, out,
			rag.RestrictedCareMessage(), constants.ResultRejected, constants.RejectReasonRestrictedCare, st)
	}
	if st.retrievalFailed {
		return s.handleFixedReply(ctx, in, sess, out, s.safetyIn.SystemErrorMessage(),
			constants.ResultRejected, constants.RejectReasonRetrievalError, st)
	}
	if action == rag.ActionClarify {
		if !s.clarificationEnabled {
			return s.handleFixedReply(ctx, in, sess, out, "暂时无法确定您想了解的具体事项，无法依据院内资料作答。",
				constants.ResultRejected, constants.RejectReasonClarify, st)
		}
		if st.previousClarification {
			return s.handleFixedReply(ctx, in, sess, out, s.safetyIn.RejectionMessage(),
				constants.ResultRejected, constants.RejectReasonClarify, st)
		}
		return s.handleFixedReply(ctx, in, sess, out, clarificationFor(assessment.ClarificationQuestion),
			constants.ResultClarify, constants.RejectReasonClarify, st)
	}
	return s.stageRAG(ctx, in, sess, out, st, assessment, history)
}

// lastAssistantWasClarification 判断历史中最近一条助手回复是否为澄清追问。
// 一次性澄清守卫据此阻断重复追问；历史为空或无助手回复时返回 false（不误拦首次澄清）。
func lastAssistantWasClarification(history []*entity.Message) bool {
	for i := len(history) - 1; i >= 0; i-- {
		if history[i].Role != constants.MessageRoleAssistant {
			continue
		}
		return history[i].ResultCode == constants.ResultClarify || rag.IsClarificationReply(history[i].Content)
	}
	return false
}

// assessmentCrisisKeywords 构造危机事件的命中关键词：优先记录模型给出的原话依据，
// 便于医护端复现判定依据；无依据时退化为标记值。
func assessmentCrisisKeywords(a rag.Assessment) []string {
	if len(a.RiskEvidence) > 0 {
		return a.RiskEvidence
	}
	return []string{llmSelfHarmMarker}
}

// decisionOverhead 留出判定指令、逐项匹配格式和 JSON 封装的估算空间。
const decisionOverhead = 4500

func (s *ChatSendService) presearchAndDecide(ctx context.Context, in StreamInput, sess *Session, out SSEWriter,
	st *ragStreamState, history []*entity.Message, budget int) (rag.Assessment, error) {
	if s.assessor == nil {
		return rag.Assessment{}, fmt.Errorf("%w: assessor not injected", rag.ErrAssessmentInvalid)
	}
	s.writeStage(ctx, out, StageRetrieving)
	started := time.Now()
	chunks, err := s.knowledge.SearchSimilarChunks(ctx, rag.SearchQuery{
		Query: in.Message, DeptID: sess.DeptID, SummaryTitle: summaryTitle(in.Message)})
	logStage(ctx, StageRetrieving, started, 1)
	if err != nil {
		if ctx.Err() != nil {
			return rag.Assessment{}, ctx.Err()
		}
		// 仍判定急症及危机，不允许把检索故障描述成缺乏资料。
		slog.ErrorContext(ctx, "chat: presearch failed", "err", err)
		st.retrievalFailed = true
		chunks = nil
	}
	budget -= estimateHistoryTokens(history, "")
	chunks = orderedEvidence(chunks)
	st.presearch = trimChunksForTokens(chunks, budget)
	if len(chunks) > 0 && len(st.presearch) == 0 {
		return rag.Assessment{}, fmt.Errorf("%w: no room for evidence", rag.ErrAssessmentInvalid)
	}
	turns := toAssessTurns(history)
	budget -= estimateChunks(st.presearch)
	for i := len(history) - 1; i >= 0; i-- {
		for n, ref := range history[i].ReferencedChunks {
			if ref.Content == "" {
				continue
			}
			text := fmt.Sprintf("历史资料%d：%s", n+1, ref.Content)
			cost := estimateTokens(text)
			if cost <= budget {
				turns[i].References = append(turns[i].References, text)
				budget -= cost
			}
		}
	}
	input := rag.AssessInput{Message: in.Message, Department: sess.DeptName, History: turns,
		Evidence: numberedEvidence(chunkContents(st.presearch)), SystemPrompt: st.systemPrompt,
		ClarificationEnabled: s.clarificationEnabled && !st.previousClarification}
	s.writeStage(ctx, out, StageUnderstanding)
	started = time.Now()
	a, err := s.assessor.Decide(ctx, input)
	logStage(ctx, StageUnderstanding, started, 1)
	return a, err
}

func toAssessTurns(history []*entity.Message) []rag.AssessTurn {
	out := make([]rag.AssessTurn, 0, len(history))
	turn := 0
	for _, m := range history {
		if m.Role == constants.MessageRoleUser {
			turn++
		}
		out = append(out, rag.AssessTurn{Turn: turn, Role: m.Role, Content: m.Content, Action: m.ResultCode})
	}
	return out
}

// llmSelfHarmMarker 统一审查判定自伤风险但未给出原话依据时，写入危机事件的标记值
// （供医护端区分判定来源）。
const llmSelfHarmMarker = "llm_self_harm"

// turnReservedMarker 幂等登记的"进行中"占位值。原子占位（SET NX）成功时先写此标记，
// 生成完成后由 registerTurn 覆盖为权威 turnRef。第二个并发请求查到该标记即判 409（生成中）。
const turnReservedMarker = "__reserved__"

// handleFixedReply 固定话术应答：落库用户消息 + assistant 终态，并把话术作为**本轮答案正文**下发
// （answer_replaced），使前端展示与持久化内容一致；结果码经 result 事件回传。
// 用于统一审查的各个非生成分支（拒答 / 受限说明 / 急症指引 / 澄清 / 审查不可用兜底）——
// 这些分支一律使用代码内固定话术，不调用生成模型，避免与安全提示冲突的内容流出。
// resultCode 区分：规则层拒答 ResultRejected，语义层拦截 ResultIntercepted。
func (s *ChatSendService) handleFixedReply(
	ctx context.Context, in StreamInput, sess *Session, out SSEWriter, reply, resultCode, rejectReason string,
	st *ragStreamState,
) error {
	if err := s.checkPriorSources(ctx, sess, st); err != nil {
		return err
	}
	// 用户消息 + 占位同一事务落库，再把占位写成固定终态——不产生孤立 user 消息。
	userMsg, aiMsgID, err := sess.store.SaveUserAndPlaceholder(ctx, TurnWrite{
		Content: in.Message, TurnID: st.turnID, DeptID: sess.DeptID,
	})
	if err != nil {
		return err
	}
	st.userMsgID, st.aiMsgID = userMsg.ID, aiMsgID
	if err := sess.store.FinalizeAssistant(ctx, aiMsgID, st.turnID, reply, resultCode,
		rejectReason, nil); err != nil {
		return err
	}
	// 终态已落库：即使后续 SSE 写失败，重复提交也应回放权威结果而不是重新生成/重复落库。
	st.finalized = true
	if err := out.Write(EventAnswer, answerPayload{Mode: answerModeReplace, Text: reply}); err != nil {
		return err
	}
	if err := writeTurnResult(out, st, resultCode, rejectReason, nil); err != nil {
		return err
	}
	if err := out.Write(EventDone, donePayload()); err != nil {
		return err
	}
	slog.InfoContext(ctx, "chat: request completed", "result_code", resultCode)
	return nil
}

// ragCleanupTimeout defer 清理用独立超时--请求 ctx 可能已取消，故用 context.Background() + 5s。
const ragCleanupTimeout = 5 * time.Second

// contentRiskHigh 高风险内容等级取值（对齐 wiki 域 articles.content_risk='high'）。
const contentRiskHigh = "high"

// citeMarkerRe 匹配答案中的内联引用标记 [资料N]（N 为文章级编号）。
var citeMarkerRe = regexp.MustCompile(`\[资料\s*(\d+)\]`)

func (s *ChatSendService) reportSessionError(ctx context.Context, in StreamInput, out SSEWriter, err error) error {
	// 无法恢复科室或会话时仍保留本地红旗指引，不检索、不生成。
	emergency := len(s.safetyIn.EmergencyCheck(ctx, in.Message)) > 0
	if _, crisis := s.safetyIn.CheckRules(ctx, in.Message); crisis != nil {
		return errors.Join(err, out.Write(EventCrisis, map[string]any{"answer": s.crisisGuidance(in,
			emergency)}))
	}
	if emergency {
		return errors.Join(err, out.Write(EventNotice, noticePayload{Kind: NoticeEmergency,
			Text: rag.EmergencyGuidance(in.Message)}))
	}
	return err
}

func (s *ChatSendService) dispatchByRules(
	ctx context.Context, in StreamInput, sess *Session, out SSEWriter, st *ragStreamState,
) (bool, error) {
	// 本地危机和急症指引不依赖模型可用性。
	emergency := len(s.safetyIn.EmergencyCheck(ctx, in.Message)) > 0
	if emergency {
		notice := noticePayload{Kind: NoticeEmergency, Text: s.safetyIn.EmergencyMessage(in.Message)}
		if err := out.Write(EventNotice, notice); err != nil {
			return true, err
		}
	}
	decision, crisis := s.safetyIn.CheckRules(ctx, in.Message)
	if in.ConversationID != nil && crisis == nil {
		if err := s.verifyHistory(ctx, sess, st); err != nil {
			return true, err
		}
	}
	if crisis != nil || emergency || decision == rag.DecisionBlock {
		if err := s.registerTurn(ctx, in, sess, st.turnID); err != nil {
			return true, err
		}
		if crisis != nil {
			return true, s.handleCrisis(ctx, in, sess, crisis, out, st, emergency)
		}
		if emergency {
			return true, s.handleFixedReply(ctx, in, sess, out, rag.EmergencyGuidance(in.Message),
				constants.ResultRejected, constants.RejectReasonEmergencyRule, st)
		}
		return true, s.handleFixedReply(ctx, in, sess, out, s.safetyIn.RejectionMessage(),
			constants.ResultRejected, constants.RejectReasonInjection, st)
	}

	return false, nil
}
