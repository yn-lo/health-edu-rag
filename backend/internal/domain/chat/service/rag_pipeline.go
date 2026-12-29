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

	"health-edu-rag/internal/domain/chat/entity"
	"health-edu-rag/internal/platform/llm"
	"health-edu-rag/internal/shared/constants"
	apperrors "health-edu-rag/internal/shared/errors"
	"health-edu-rag/internal/shared/rag"
)

// 首页题目由已发布标题生成。必须在改写前匹配原话，不能让改写结果指定其他来源。
var summaryQuestion = regexp.MustCompile("^《([^《》[:cntrl:]]{1,20})》讲了哪几点？$")

func summaryTitle(message string) string {
	if m := summaryQuestion.FindStringSubmatch(strings.TrimSpace(message)); m != nil {
		return strings.TrimSpace(m[1])
	}
	return ""
}

// stageRAG 阶段 1（持久化用户消息 + assistant 占位）+ 阶段 2（检索 + 流式生成）+ 阶段 3（持久化 AI 消息）。
// 认证/匿名统一走此链：持久化全部委托 sess.store（认证=DB 会话，匿名=Redis 瞬态环），链条不感知身份。
// st 为本轮状态（turn_id / 消息 ID / 生成结果），由 Stream 创建并贯穿至权威结果事件。
func (s *ChatSendService) stageRAG(
	ctx context.Context, in StreamInput, sess *Session, out SSEWriter, st *ragStreamState,
	assessment rag.Assessment, snapshot []*entity.Message,
) error {
	// 阶段 1：用户消息 + assistant 占位在同一事务内落库（DB 实现含科室锁定；Redis 实现入环），
	// 两者共享本轮 turn_id。本轮自创建起即为 user + assistant 一对：检索/改写/生成中途失败时
	// 占位被 defer 清理或 finalizeRejection 写成终态，不留下孤立 user 消息。
	userMsg, aiMsgID, err := sess.store.SaveUserAndPlaceholder(ctx, TurnWrite{
		Content: in.Message, TurnID: st.turnID, DeptID: sess.DeptID,
	})
	if err != nil {
		return err
	}
	st.userMsgID, st.aiMsgID = userMsg.ID, aiMsgID
	defer func() { s.cleanupRAGStream(ctx, sess, st) }()

	// 阶段 2.1~2.4：历史裁剪 + 检索（检索失败/空结果在内部降级为拒答）。
	// 复用 Stream 一次性读取的历史快照（先于本轮用户消息落库，天然不含当前轮，无需再排除）。
	// 检索用统一审查给出的独立问题（assessment.StandaloneQuery）；生成用患者原话（in.Message）。
	// 系统提示词先于检索确定：生成侧 token 预算需要扣除提示词占用（prompt 体积不可控）。
	systemPrompt, promptSel := s.buildSystemPrompt(ctx)
	s.recordPromptSource(ctx, sess, st, promptSel)
	plan, err := evidencePlan(assessment)
	if err != nil {
		return err
	}
	systemPrompt += draftInstructions + fmt.Sprintf("\n本次 items 数组必须包含 %d 项，按 needs 顺序逐项填写。", len(assessment.Needs))
	s.writeStage(ctx, out, StageRetrieving)
	started := time.Now()
	history, chunks, err := s.prepareRAGContext(
		ctx, in, sess, out, st, assessment, snapshot, systemPrompt+plan+assessment.ResolvedQuestion)
	logStage(ctx, StageRetrieving, started, 1)

	if err != nil || st.finalized {
		return err
	}
	return s.composeAnswer(ctx, in.Message, sess, st, out, assessment, systemPrompt, plan, history, chunks)
}

const retryInstruction = "\n纠正时重新逐项核对本轮原文，按要求重新输出完整结构。"

var corrections = map[string]string{
	"step_order": "严格保留原文步骤顺序和同时关系。",
	"citation":   "核实本轮来源编号。",
	"evidence":   "保留原文可直接支持的细节和必要条件。",
	"scope":      "逐字保留完整原句，包括逗号前的条件、人群、阶段、例外与限制。不要拼接。",
	"off_topic":  "遵守输出数量与范围，只回答实际诉求。",
	"missed":     "重新阅读已有的直接证据，补上遗漏的诉求。",
	"context":    "已取得相邻原文，按新编号重新匹配。",
}

const coverageGap = "本次检索的科室资料中未找到直接依据，建议向所在科室咨询。"

func (s *ChatSendService) composeAnswer(ctx context.Context, question string, sess *Session, st *ragStreamState,
	out SSEWriter, a rag.Assessment, prompt, plan string,
	history []*entity.Message, chunks []rag.Chunk) error {
	work, cancel := context.WithTimeout(ctx, llmStreamTimeout)
	defer cancel()
	reject := func(reason, msg string) error { return s.finalizeRejection(ctx, sess, st, out, msg, reason) }
	input := rag.ReviewInput{Question: question, History: toAssessTurns(history), Dept: sess.DeptName,
		ResolvedQuestion: a.ResolvedQuestion,
		Task:             a.Task, Scope: a.Scope, Subject: a.Subject,
		Conditions: a.Conditions, Target: a.Target, Needs: a.Needs}
	for attempt := 1; ; attempt++ {
		if err := work.Err(); err != nil {
			return err
		}
		input.Evidence = selectedEvidence(ctx, chunks, attempt)
		s.writeStage(ctx, out, StageComposing)
		started := time.Now()
		raw, err := s.generate(work, prompt, question, a, plan, history, input.Evidence)
		logStage(ctx, StageComposing, started, attempt)
		if err != nil {
			slog.WarnContext(ctx, "chat: generation interrupted", "attempt", attempt)
			if attempt == 1 {
				return apperrors.ServiceUnavailable("CHAT_LLM_UNAVAILABLE", "AI 服务暂不可用，请稍后重试")
			}
			return reject(constants.RejectReasonReviewUnavailable, rag.AssessmentFailedMessage())
		}
		if strings.TrimSpace(raw) == "" {
			return reject(constants.RejectReasonEmptyStream, s.safetyIn.SystemErrorMessage())
		}
		c, err := assembleCandidate(raw, a, chunks)
		if err != nil {
			slog.WarnContext(ctx, "chat: invalid match structure", "attempt", attempt)
			return reject(constants.RejectReasonReviewUnavailable, rag.AssessmentFailedMessage())
		}
		if err := work.Err(); err != nil {
			return err
		}
		slog.InfoContext(ctx, "chat: evidence matched", "attempt", attempt,
			"claims", len(c.claims), "gaps", len(c.gaps), "needs", len(a.Needs))
		s.writeStage(ctx, out, StageReviewing)
		started = time.Now()
		verdict, err := s.reviewCandidate(work, input, &c)
		logStage(ctx, StageReviewing, started, attempt)
		if err != nil {
			slog.WarnContext(ctx, "chat: review unavailable", "attempt", attempt)
			return reject(constants.RejectReasonReviewUnavailable, rag.AssessmentFailedMessage())
		}
		if verdict.Pass() {
			return s.commitReviewed(ctx, sess, st, out, c)
		}
		slog.InfoContext(ctx, "chat: draft rejected", "step", verdict.Issue, "attempt", attempt)
		correction := corrections[verdict.Issue]
		if !canCorrect(verdict, attempt) {
			break
		}
		prompt += retryInstruction + correction
		if verdict.Issue == "context" {
			budget := generationBudget(prompt+plan+a.ResolvedQuestion, question)
			budget -= estimateHistoryTokens(history, question)
			started = time.Now()
			chunks, err = s.expandContext(work, sess.DeptID, chunks, budget, verdict.Source, question)
			logStage(ctx, StageRetrieving, started, attempt+1)
			if err != nil {
				slog.ErrorContext(ctx, "chat: adjacent passage lookup failed", "err", err)
				return reject(constants.RejectReasonRetrievalError, s.safetyIn.SystemErrorMessage())
			}
			if len(chunks) == 0 {
				break
			}
		} else if verdict.Source > 0 {
			prompt += fmt.Sprintf("重点检查本轮片段 %d。", verdict.Source)
		}
	}
	return reject(constants.RejectReasonReviewRejected, s.safetyIn.RejectionMessage())
}

func selectedEvidence(ctx context.Context, chunks []rag.Chunk, attempt int) []string {
	ids := make([]string, len(chunks))
	for i, c := range chunks {
		ids[i] = c.ChunkID
	}
	slog.InfoContext(ctx, "chat: evidence selected", "attempt", attempt, "chunk_ids", ids)
	return chunkContents(chunks)
}

func (s *ChatSendService) expandContext(ctx context.Context, dept *int64,
	chunks []rag.Chunk, budget, anchor int, question string) ([]rag.Chunk, error) {
	if summaryTitle(question) != "" || ctx.Err() != nil {
		return nil, ctx.Err()
	}
	seed := chunks[anchor-1]
	more, err := s.knowledge.SearchSimilarChunks(ctx, rag.SearchQuery{DeptID: dept, NeighborsOf: []rag.Chunk{seed}})
	if err != nil {
		return nil, err
	}
	expanded := slices.Clone(chunks)
	for _, c := range more {
		if c.ArticleID != seed.ArticleID || c.ArticleVersion != seed.ArticleVersion {
			return nil, errors.New("adjacent source changed")
		}
		if !slices.ContainsFunc(expanded, func(x rag.Chunk) bool { return c.ChunkID == x.ChunkID }) {
			expanded = append(expanded, c)
		}
	}
	if len(expanded) == len(chunks) || estimateChunks(expanded) > budget {
		return nil, nil
	}
	return orderedEvidence(expanded), nil
}

// 仅明确正常结束的完整草稿可进入审核。断流、取消或长度截断时丢弃全部内容。
func (s *ChatSendService) generate(ctx context.Context, systemPrompt, query string,
	assessment rag.Assessment, plan string,
	history []*entity.Message, evidence []string) (string, error) {
	stream, err := s.llm.StreamChat(ctx, llm.ChatRequest{
		SystemPrompt: systemPrompt, History: toLLMMessages(history), UserMessage: query,
		ContextChunks: numberedEvidence(evidence), AnswerFocus: plan,
		ResolvedQuestion: assessment.ResolvedQuestion,
	})
	if err != nil {
		return "", err
	}
	var draft strings.Builder
	for chunk := range stream {
		if chunk.Err != nil {
			return "", chunk.Err
		}
		if chunk.Truncated {
			return "", errors.New("truncated completion")
		}
		draft.WriteString(chunk.Token)
		if chunk.Done {
			return draft.String(), ctx.Err()
		}
	}
	return "", errors.New("stream closed without completion")
}

func (s *ChatSendService) verifyVersionsAndSend(ctx context.Context, sess *Session, st *ragStreamState, out SSEWriter,
	final string, refs []entity.Reference) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	// 生成期间历史依据也可能换版，与本轮引用一并复核。
	ids := make([]string, 0, len(refs)+len(st.historySources))
	for _, ref := range st.historySources {
		ids = append(ids, ref.ArticleID)
	}
	for _, ref := range refs {
		ids = append(ids, ref.ArticleID)
	}
	current, err := s.knowledge.CurrentVersions(ctx, ids, *sess.DeptID)
	if err != nil {
		if len(st.historySources) > 0 {
			return sourcesUnavailable(ctx, err)
		}
		slog.ErrorContext(ctx, "chat: check final sources failed", "err", err)
		return s.finalizeRejection(ctx, sess, st, out, rag.AssessmentFailedMessage(),
			constants.RejectReasonReviewUnavailable)
	}
	if len(st.historySources) > 0 && !validSources(st.historySources, current) {
		return errSourcesExpired
	}
	if !validSources(refs, current) {
		slog.InfoContext(ctx, "chat: draft rejected", "step", "source_version")
		return s.finalizeRejection(ctx, sess, st, out, s.safetyIn.RejectionMessage(),
			constants.RejectReasonReviewRejected)
	}
	return sendVerifiedAnswer(ctx, sess, st, out, final, refs)
}

func sendVerifiedAnswer(ctx context.Context, sess *Session, st *ragStreamState,
	out SSEWriter, final string, refs []entity.Reference) error {
	if err := sess.store.FinalizeAssistant(ctx, st.aiMsgID, st.turnID, final,
		constants.ResultAnswered, "", refs); err != nil {
		return fmt.Errorf("finalize answer: %w", err)
	}
	st.finalized = true
	if err := out.Write(EventReferences, refs); err != nil {
		return err
	}
	if err := out.Write(EventAnswer, answerPayload{Mode: answerModeReplace, Text: final}); err != nil {
		return err
	}
	if err := writeTurnResult(out, st, constants.ResultAnswered, "", refs); err != nil {
		return err
	}
	return out.Write(EventDone, donePayload())
}

// prepareRAGContext 阶段 2.1~2.4：裁剪历史快照与检索切片、按统一审查给出的独立问题检索。
// snapshot 为 Stream 一次性读取的历史快照（先于本轮用户消息落库，天然不含当前轮），
// 此处直接复用而非二次读取——避免"审查用历史 A、生成用历史 B"的时序漂移，也减少一次 IO。
// 检索问题来自 assessment.StandaloneQuery（审查阶段已保留否定/时间/人群等限定），
// 生成侧仍用患者原话（in.Message）——改写偏差不污染答案。
// systemPrompt 参与生成侧 token 预算（提示词 + 切片 + 历史 共享同一预算）。
// 检索失败或无结果时降级为拒答（finalizeRejection），返回其错误供 stageRAG 直接透传。
func (s *ChatSendService) prepareRAGContext(
	ctx context.Context, in StreamInput, sess *Session,
	out SSEWriter, st *ragStreamState, assessment rag.Assessment, snapshot []*entity.Message,
	systemPrompt string,
) (history []*entity.Message, chunks []rag.Chunk, err error) {
	history = snapshot
	budget := generationBudget(systemPrompt+retryInstruction, in.Message)
	extra := 0
	for _, correction := range corrections {
		extra = max(extra, estimateTokens(correction))
	}
	budget -= extra
	// 阶段 2.2：检索问题 = 统一审查产出的独立问题（已保留原始限定，仅用于检索）。
	retrievalQuery := strings.TrimSpace(assessment.StandaloneQuery)
	// 阶段 2.3：检索（跨域 wiki 域）。
	// TopK=0 让 RAGConfig.TopK 接管——修死 硬编码 DefaultTopK 使管理员配置 top_k 对 chat 失效。
	chunks, err = s.knowledge.SearchSimilarChunks(ctx, rag.SearchQuery{
		Query: retrievalQuery, DeptID: sess.DeptID, TopK: 0,
		SummaryTitle: summaryTitle(in.Message),
	})
	if err != nil {
		// 检索失败降级为拒答：阶段 1 用户消息已持久化，
		// 若直接返回 503 会留下无 assistant 回复的孤儿 user 消息，污染会话历史。
		// 用系统异常话术而非"知识库没有答案"——检索故障不等于没有资料（避免误导患者与医护）。
		slog.ErrorContext(ctx, "knowledge search failed, degrading to rejection", "err", err)
		return nil, nil, s.finalizeRejection(ctx, sess, st, out,
			s.safetyIn.SystemErrorMessage(),
			constants.RejectReasonRetrievalError)
	}

	if selected := st.selectedSource; selected != nil {
		chunks = slices.DeleteFunc(chunks, func(c rag.Chunk) bool {
			return c.ArticleID != selected.ArticleID || c.ArticleVersion != selected.ArticleVersion
		})
	}
	chunks = orderedEvidence(chunks)
	chunkBudget := budget - estimateHistoryTokens(history, in.Message)
	before := len(chunks)
	chunks = trimChunksForTokens(chunks, chunkBudget)
	if len(chunks) != before {
		slog.InfoContext(ctx, "chat: chunks trimmed for generation", "before", before, "after", len(chunks))
		if len(chunks) == 0 {
			return nil, nil, s.finalizeRejection(ctx, sess, st, out, rag.AssessmentFailedMessage(),
				constants.RejectReasonReviewUnavailable)
		}
	}
	// 阶段 2.4：无检索结果拒答（REQ-CHAT-003）。
	if len(chunks) == 0 {
		noHitMsg := s.safetyIn.NoKnowledgeMessage()
		reason := constants.RejectReasonNoKnowledge
		slog.WarnContext(ctx, "knowledge search returned 0 chunks, degrading to rejection",
			"query_len", len(retrievalQuery), "dept_id", sess.DeptID, "out_of_domain", assessment.OutOfDomain)
		return nil, nil, s.finalizeRejection(ctx, sess, st, out, noHitMsg, reason)
	}

	slog.InfoContext(ctx, "chat: RAG search completed",
		"chunks", len(chunks), "query_len", len(retrievalQuery))
	return history, chunks, nil
}

// 清理时只写固定提示，不能让历史或幂等重放取得草稿。
func (s *ChatSendService) cleanupRAGStream(ctx context.Context, sess *Session, st *ragStreamState) {
	if st.finalized {
		return
	}
	cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), ragCleanupTimeout)
	defer cancel()
	if err := sess.store.FinalizeAssistant(cleanupCtx, st.aiMsgID, st.turnID,
		rag.AssessmentFailedMessage(), constants.ResultRejected, constants.RejectReasonInterrupted, nil); err != nil {
		slog.ErrorContext(ctx, "chat: cleanup failed", "err", err)
		return
	}
	st.finalized = true
}

// finalizeRejection 把本轮 assistant 占位写成拒答终态并推送正文修正 + result + done。
// 复用占位（而非新增一条 assistant 消息）——保证"本轮"始终是一对 user + assistant，不产生孤立消息。
// msg 为具体拒答话术（无知识 / 系统异常等），rejectReason 为结构化原因，二者均落库并经 result 事件回传。
func (s *ChatSendService) finalizeRejection(
	ctx context.Context, sess *Session, st *ragStreamState, out SSEWriter, msg, rejectReason string,
) error {
	if err := s.checkPriorSources(ctx, sess, st); err != nil {
		return err
	}
	if err := sess.store.FinalizeAssistant(
		ctx, st.aiMsgID, st.turnID, msg, constants.ResultRejected, rejectReason, nil,
	); err != nil {
		return err
	}
	st.finalized = true
	if err := out.Write(EventAnswer, answerPayload{Mode: answerModeReplace, Text: msg}); err != nil {
		return err
	}
	if err := writeTurnResult(out, st, constants.ResultRejected, rejectReason, nil); err != nil {
		return err
	}
	if err := out.Write(EventDone, donePayload()); err != nil {
		return err
	}
	return nil
}

// recordPromptSource 将本轮使用的提示词模板版本写入 assistant 消息（远程均可复盘）。
// 写入失败只告警：溯源信息缺失不得阻断回答（主流程优先）。
func (s *ChatSendService) recordPromptSource(
	ctx context.Context, sess *Session, st *ragStreamState, sel rag.SystemPromptSelection,
) {
	if err := sess.store.SetAssistantPromptMeta(ctx, st.aiMsgID, sel.TemplateID, sel.Version); err != nil {
		slog.WarnContext(ctx, "chat: record prompt version failed",
			"template_id", sel.TemplateID, "version", sel.Version, "err", err)
	}
}

// buildSystemPrompt 构造完整的 system prompt：可配置人格（DB）+ 代码独占护栏。
// 返回的 SystemPromptSelection 携带模板 ID / 版本，由 recordPromptSource 落库。
//
// 分层是硬约束：护栏（医疗红线 / [资料N] 引用 / 手机端格式）永远由
// constants.SystemPromptGuardrails 追加，管理员只能在人格段内改口吻。
// config 域故障时降级为默认人格 + 护栏（答不完全不如服务不可用更安全），但失败必留日志
// ——不得静默当成「无配置」，否则提示词配错会长期无人发现。
func (s *ChatSendService) buildSystemPrompt(ctx context.Context) (string, rag.SystemPromptSelection) {
	if s.promptProvider != nil {
		sel, err := s.promptProvider.SystemPrompt(ctx)
		if err != nil {
			slog.WarnContext(ctx, "chat: load system prompt failed, falling back to default persona", "err", err)
			return constants.ComposeSystemPrompt(""), rag.SystemPromptSelection{}
		}
		slog.InfoContext(ctx, "chat: system prompt loaded",
			"source", promptSource(sel), "template_id", sel.TemplateID, "version", sel.Version)
		return constants.ComposeSystemPrompt(sel.Persona), sel
	}
	slog.InfoContext(ctx, "chat: system prompt loaded", "source", "default")
	return constants.ComposeSystemPrompt(""), rag.SystemPromptSelection{}
}

// promptSource 提示词来源标识（日志/复盘用）。
func promptSource(sel rag.SystemPromptSelection) string {
	if sel.TemplateID > 0 {
		return "database"
	}
	return "default"
}

func canCorrect(v rag.OutputReview, attempt int) bool {
	return attempt == 1 && v.BoundaryOK && corrections[v.Issue] != ""
}

func (s *ChatSendService) commitReviewed(ctx context.Context, sess *Session, st *ragStreamState,
	out SSEWriter, c candidate) error {
	if len(c.claims) == 0 {
		return s.finalizeRejection(ctx, sess, st, out, coverageGap, constants.RejectReasonNoKnowledge)
	}
	return s.verifyVersionsAndSend(ctx, sess, st, out, c.body, c.refs)
}
