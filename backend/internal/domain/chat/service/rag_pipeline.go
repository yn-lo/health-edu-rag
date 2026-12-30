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
	"health-edu-rag/internal/shared/tokenbudget"
)

var internalChannel = regexp.MustCompile(
	`(?i)<\s*/?\s*(?:think|thinking|analysis|reasoning)\b|<\|(?:channel|analysis)\|>`)

// 首页题目由已发布标题生成。必须在改写前匹配原话，不能让改写结果指定其他来源。
var summaryQuestion = regexp.MustCompile("^《([^《》[:cntrl:]]{1,20})》讲了哪几点？$")

func summaryTitle(message string) string {
	if m := summaryQuestion.FindStringSubmatch(strings.TrimSpace(message)); m != nil {
		return strings.TrimSpace(m[1])
	}
	return ""
}

// stageRAG 只取证一次，生成与修正共用同一组证据和消息占位。
func (s *ChatSendService) stageRAG(
	ctx context.Context, in StreamInput, sess *Session, out SSEWriter, st *ragStreamState,
	assessment rag.Assessment, snapshot []*entity.Message,
) error {
	// 检索前成对创建消息，任何终态都复用同一占位。
	userMsg, aiMsgID, err := sess.store.SaveUserAndPlaceholder(ctx, TurnWrite{
		Content: in.Message, TurnID: st.turnID, DeptID: sess.DeptID,
	})
	if err != nil {
		return err
	}
	st.userMsgID, st.aiMsgID = userMsg.ID, aiMsgID
	defer func() { s.cleanupRAGStream(ctx, sess, st) }()

	prompt, selection := s.buildSystemPrompt(ctx)
	s.recordPromptSource(ctx, sess, st, selection)
	plan, err := planForDraft(assessment, nil)
	if err != nil {
		return err
	}
	st.generationTokenBudget, err = s.inputBudget(ctx)
	if err == nil {
		st.generationTokenBudget, err = s.llm.InputBudget(st.generationTokenBudget)
	}
	if err != nil {
		slog.ErrorContext(ctx, "chat: generation budget unavailable", "err", err)
		return s.finalizeRejection(ctx, sess, st, out, s.safetyIn.SystemErrorMessage(),
			constants.RejectReasonRetrievalError)
	}
	// 预算也需要容纳 JSON Schema、消息角色及资料边界。
	const envelopeTokens = 128
	schema := fmt.Sprintf(draftSchema, len(assessment.Requests))
	st.generationTokenBudget -= tokenbudget.Estimate(schema) + envelopeTokens
	chunks, err := s.answerEvidence(ctx, in, sess, out, st, assessment, snapshot, prompt+plan)
	if err != nil {
		slog.ErrorContext(ctx, "chat: answer evidence unavailable", "err", err)
		return s.finalizeRejection(ctx, sess, st, out, s.safetyIn.SystemErrorMessage(),
			constants.RejectReasonRetrievalError)
	}
	if len(chunks) == 0 {
		return s.finalizeRejection(ctx, sess, st, out, s.safetyIn.NoKnowledgeMessage(),
			constants.RejectReasonNoKnowledge)
	}
	slog.DebugContext(ctx, "chat: draft candidates", candidateLog(chunks))
	return s.generateReviewed(ctx, in, sess, out, st, assessment, snapshot, chunks, prompt, plan)
}

// 任务错位或审核指出可修正问题时共用一次重试，生成与审核共享同一截止时间。
func (s *ChatSendService) generateReviewed(
	ctx context.Context, in StreamInput, sess *Session, out SSEWriter, st *ragStreamState,
	assessment rag.Assessment, snapshot []*entity.Message, chunks []rag.Chunk, prompt, plan string,
) error {
	work, cancel := context.WithTimeout(ctx, llmStreamTimeout)
	defer cancel()
	s.writeStage(ctx, out, StageComposing)
	docs := articleDocuments(chunks)
	review := reviewContext(in.Message, st, assessment.Anchor, snapshot)
	review.SubjectTurns = assessment.SubjectTurns
	review.Origins = assessment.Origins
	retry := draftRetry{budget: st.generationTokenBudget, question: in.Message, history: snapshot, chunks: chunks}
	for attempt := 1; ; attempt++ {
		started := time.Now()
		body, err := s.generate(work, prompt, in.Message, assessment, snapshot, docs, plan)
		logStage(ctx, StageComposing, started, attempt)
		if err != nil {
			slog.WarnContext(ctx, "chat: generation unavailable", "err", err, "attempt", attempt)
			if attempt > 1 {
				return s.finalizeRejection(ctx, sess, st, out, s.safetyIn.RejectionMessage(),
					constants.RejectReasonReviewRejected)
			}
			return apperrors.ServiceUnavailable("CHAT_LLM_UNAVAILABLE", "AI 服务暂不可用，请稍后重试")
		}
		draft, reason := s.validateDraft(work, body, assessment, chunks)
		if retry.correctTasks(attempt, draft, prompt, plan) {
			prompt += taskCorrection
			slog.InfoContext(ctx, "chat: regenerate misaligned tasks")
			continue
		}
		if reason != "" {
			slog.InfoContext(ctx, "chat: draft stopped", "reason", reason, "attempt", attempt)
			return s.finalizeRejection(ctx, sess, st, out, s.draftStopMessage(reason, st, draft), reason)
		}
		final, cited := displayCitations(draft.body, draft.used)
		if len(cited) == 0 {
			return s.finalizeRejection(ctx, sess, st, out, s.safetyIn.RejectionMessage(),
				constants.RejectReasonReviewRejected)
		}
		slog.InfoContext(ctx, "chat: claim review", "claims", len(draft.claims),
			"passages", len(draft.used), "attempt", attempt)
		if len(review.Recheck) == 0 {
			s.writeStage(ctx, out, StageReviewing)
		}
		started = time.Now()
		verdict, err := s.reviewAnswer(work, review, final, draft)
		logStage(ctx, StageReviewing, started, attempt)
		if err != nil {
			slog.WarnContext(ctx, "chat: review unavailable", "err", err)
			return s.finalizeRejection(ctx, sess, st, out, rag.AssessmentFailedMessage(),
				constants.RejectReasonReviewUnavailable)
		}
		if verdict.Risk != nil {
			return s.proceedAfterAssessment(ctx, in, sess, out, *verdict.Risk, nil, st)
		}
		if err := work.Err(); err != nil {
			return err
		}
		if verdict.Pass() {
			return s.verifyVersionsAndSend(ctx, sess, st, out, final, toEntityRefs(cited))
		}
		next, err := retry.revisionPlan(attempt, prompt, assessment, body, verdict)
		if err != nil {
			return err
		}
		if next != "" {
			review.Recheck = verdict.RecheckTypes()
			prompt += revisionPrompt
			plan = next
			slog.InfoContext(ctx, "chat: revise draft", "issue", verdict.Issue, "count", len(verdict.Revisions))
			continue
		}
		slog.InfoContext(ctx, "chat: answer rejected by safety review", "issue", verdict.Issue, "attempt", attempt)
		return s.finalizeRejection(ctx, sess, st, out, s.safetyIn.RejectionMessage(),
			constants.RejectReasonReviewRejected)
	}
}

func (s *ChatSendService) validateDraft(ctx context.Context, body string, a rag.Assessment,
	chunks []rag.Chunk) (draft boundDraft, reason string) {
	if strings.TrimSpace(body) == "" {
		return boundDraft{}, constants.RejectReasonEmptyStream
	}
	draft, reason = assembleDraft(body, a, chunks)
	if reason != "" {
		return draft, reason
	}
	checked := s.safetyOut.Validate(ctx, draft.body)
	if checked.Blocked {
		slog.InfoContext(ctx, "chat: output validation rejected")
		return boundDraft{}, constants.RejectReasonReviewRejected
	}
	draft.body = checked.Final
	return draft, ""
}

func reviewContext(question string, st *ragStreamState, selection *rag.Anchor,
	snapshot []*entity.Message) rag.ReviewInput {
	in := rag.ReviewInput{Question: question, HistoryStart: st.historyStart, Target: st.display}
	if st.display != nil {
		in.Selection = selection
	}
	for _, m := range snapshot {
		if m.Role == constants.MessageRoleUser {
			in.PatientFacts = append(in.PatientFacts, m.Content)
		}
	}
	return in
}

func (s *ChatSendService) reviewAnswer(ctx context.Context, in rag.ReviewInput, final string,
	draft boundDraft) (rag.OutputReview, error) {
	if s.outputReviewer == nil {
		return rag.OutputReview{}, rag.ErrOutputReviewUnavailable
	}
	in.Answer, in.Tasks, in.Claims = final, draft.tasks, draft.claims
	in.Evidence = numberedEvidence(chunkContents(draft.used))
	return s.outputReviewer.ReviewAnswer(ctx, in)
}

func (s *ChatSendService) generate(ctx context.Context, systemPrompt, query string,
	assessment rag.Assessment,
	history []*entity.Message, evidence []string, plan string) (string, error) {
	stream, err := s.llm.StreamChat(ctx, llm.ChatRequest{
		SystemPrompt: systemPrompt, History: toLLMMessages(history), UserMessage: query,
		ContextChunks:    evidence,
		Schema:           fmt.Sprintf(draftSchema, len(assessment.Requests)),
		ResolvedQuestion: assessment.ResolvedQuestion, Plan: plan,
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

func supplementaryQuery(a rag.Assessment) string {
	query := strings.TrimSpace(a.StandaloneQuery)
	// 单纯复述或改述时，用已核对的展示原文找回依据。历史文本本身不进入本轮证据。
	if a.Anchor != nil && len(a.Requests) == 1 &&
		(a.Requests[0].Purpose == "repeat" || a.Requests[0].Purpose == "rephrase") {
		query = a.Anchor.Quote
	} else if a.Anchor != nil && !strings.Contains(query, a.Anchor.Quote) {
		query = a.Anchor.Quote + " " + query
	}
	return query
}

// 改写命中优先，空补检不丢弃原话命中。指定文章不得扩大范围。
func (s *ChatSendService) answerEvidence(ctx context.Context, in StreamInput, sess *Session, out SSEWriter,
	st *ragStreamState, a rag.Assessment, history []*entity.Message, prompt string) ([]rag.Chunk, error) {
	s.writeStage(ctx, out, StageRetrieving)
	started := time.Now()
	title := summaryTitle(in.Message)
	chunks, err := s.knowledge.SearchSimilarChunks(ctx, rag.SearchQuery{
		Query: in.Message, DeptID: sess.DeptID, SummaryTitle: title})
	logStage(ctx, StageRetrieving, started, 1)
	if err != nil {
		return nil, err
	}
	query := supplementaryQuery(a)
	if query != "" && query != strings.TrimSpace(in.Message) && title == "" {
		started = time.Now()
		hits, err := s.knowledge.SearchSimilarChunks(ctx, rag.SearchQuery{Query: query, DeptID: sess.DeptID})
		logStage(ctx, StageRetrieving, started, 2)
		if err != nil {
			return nil, err
		}
		chunks = append(hits, chunks...)
	}
	if title == "" {
		chunks, err = s.mergeHistoryEvidence(ctx, *sess.DeptID, st, chunks)
		if err != nil {
			return nil, err
		}
	}
	if selected := st.selectedSource; selected != nil {
		chunks = slices.DeleteFunc(chunks, func(c rag.Chunk) bool {
			return c.ArticleID != selected.ArticleID || c.ArticleVersion != selected.ArticleVersion
		})
	}
	if len(chunks) == 0 {
		return nil, nil
	}
	chunks, err = consistentEvidence(chunks)
	if err != nil {
		return nil, err
	}
	budget := generationBudget(st.generationTokenBudget, prompt, in.Message)
	budget -= generationHistoryCost(history)
	trimmed := trimChunksForTokens(chunks, budget)
	if len(trimmed) == 0 {
		return nil, errors.New("no room for supplementary evidence")
	}
	if title != "" {
		return trimmed, nil
	}
	return s.expandArticles(ctx, *sess.DeptID, trimmed, budget)
}

func (s *ChatSendService) mergeHistoryEvidence(ctx context.Context, dept int64, st *ragStreamState,
	chunks []rag.Chunk) ([]rag.Chunk, error) {
	// 普通承接只补缺失文章，不挤占当前问题的直接命中。明确指定的引文仍按原段优先。
	refs := st.recall
	if len(st.inherited) > 0 {
		for _, ref := range st.inherited {
			if !slices.ContainsFunc(chunks, func(c rag.Chunk) bool {
				return c.ArticleID == ref.ArticleID && c.ArticleVersion == ref.Version
			}) {
				refs = append(refs, ref)
			}
		}
	}
	if len(refs) > 0 {
		recalled, err := s.knowledge.ReadCitations(ctx, dept, refs)
		if err != nil {
			return nil, fmt.Errorf("read cited passages: %w", err)
		}
		slog.InfoContext(ctx, "chat: citation recall", "count", len(recalled))
		if len(st.inherited) > 0 {
			chunks = append(chunks, recalled...)
		} else {
			chunks = append(recalled, chunks...)
		}
	}
	return chunks, nil
}

func (s *ChatSendService) expandArticles(ctx context.Context, deptID int64, trimmed []rag.Chunk,
	budget int) ([]rag.Chunk, error) {
	parts, err := s.knowledge.ReadArticles(ctx, deptID, trimmed)
	if err != nil {
		return nil, fmt.Errorf("read article context: %w", err)
	}
	selected, err := articleContext(trimmed, parts, budget)
	if err != nil {
		return nil, err
	}
	slog.InfoContext(ctx, "chat: article context", "hits", len(trimmed), "passages", len(selected),
		"tokens", evidenceCost(selected), candidateLog(selected))
	return selected, nil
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
	code := constants.ResultRejected
	if rejectReason == constants.RejectReasonClarify && rag.IsClarificationReply(msg) {
		code = constants.ResultClarify
	}
	if err := sess.store.FinalizeAssistant(
		ctx, st.aiMsgID, st.turnID, msg, code, rejectReason, nil,
	); err != nil {
		return err
	}
	st.finalized = true
	if err := out.Write(EventAnswer, answerPayload{Mode: answerModeReplace, Text: msg}); err != nil {
		return err
	}
	if err := writeTurnResult(out, st, code, rejectReason, nil); err != nil {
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

func (s *ChatSendService) draftStopMessage(reason string, st *ragStreamState, draft boundDraft) string {
	switch reason {
	case constants.RejectReasonEmptyStream:
		return s.safetyIn.SystemErrorMessage()
	case constants.RejectReasonNoKnowledge:
		return s.safetyIn.NoKnowledgeMessage()
	case constants.RejectReasonClarify:
		msg, _ := s.clarificationReply(st.previousClarification, draft.missing, draft.progress)
		return msg
	}
	return s.safetyIn.RejectionMessage()
}

func consistentEvidence(chunks []rag.Chunk) ([]rag.Chunk, error) {
	versions := make(map[string]int)
	for _, c := range chunks {
		if v, ok := versions[c.ArticleID]; ok && v != c.ArticleVersion {
			return nil, errors.New("article changed during retrieval")
		}
		versions[c.ArticleID] = c.ArticleVersion
	}
	return orderedEvidence(chunks), nil
}
