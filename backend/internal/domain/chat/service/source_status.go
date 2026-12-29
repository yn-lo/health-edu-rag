package service

import (
	"context"
	"errors"
	"log/slog"

	"health-edu-rag/internal/domain/chat/entity"
	apperrors "health-edu-rag/internal/shared/errors"
	"health-edu-rag/internal/shared/rag"
)

var (
	errSourcesExpired = apperrors.Conflict("CHAT_SOURCES_EXPIRED", "本次咨询的参考资料已更新或失效，请新建咨询。")
	errSessionExpired = apperrors.Conflict("CHAT_SESSION_EXPIRED", "咨询上下文已失效，请新建咨询并补充完整问题")
)

func sourcesUnavailable(ctx context.Context, cause error) error {
	slog.ErrorContext(ctx, "conversation source verification failed", "err", cause)
	err := apperrors.ServiceUnavailable("CHAT_SOURCES_UNAVAILABLE", "暂时无法核验参考资料，请稍后重试。")
	err.Cause = cause
	return err
}

func sourceStatus(err error) string {
	switch {
	case err == nil:
		return "valid"
	case errors.Is(err, errSourcesExpired):
		return "expired"
	default:
		return "unavailable"
	}
}

// verifyConversationSources 核对全部历史版本。校验信息只用于阻断追问，不作为模型依据。
func verifyConversationSources(ctx context.Context, checker rag.SourceChecker, dept *int64,
	refs []entity.Reference, loadErr error) error {
	if errors.Is(loadErr, errSessionExpired) {
		return loadErr
	}
	if loadErr != nil {
		return sourcesUnavailable(ctx, loadErr)
	}
	if len(refs) == 0 {
		return nil
	}
	if dept == nil {
		return errSourcesExpired
	}
	ids := make([]string, len(refs))
	for i, ref := range refs {
		ids[i] = ref.ArticleID
	}
	current, err := checker.CurrentVersions(ctx, ids, *dept)
	if err != nil {
		return sourcesUnavailable(ctx, err)
	}
	if !validSources(refs, current) {
		return errSourcesExpired
	}
	return nil
}

// AnonSourceStatus 仅允许原设备核验，不回传匿名消息或文章标识。
func (s *ChatSendService) AnonSourceStatus(ctx context.Context, deviceID, sid string) (string, error) {
	dept, err := s.loadAnonDept(ctx, deviceID, sid, nil)
	if err != nil {
		return "", err
	}
	refs, err := newMemSessionStore(s.ring, deviceID, sid).Sources(ctx)
	if errors.Is(err, errSessionExpired) {
		return "", err
	}
	return sourceStatus(verifyConversationSources(ctx, s.knowledge, dept, refs, err)), nil
}

func (s *ChatSendService) verifyHistory(ctx context.Context, sess *Session, st *ragStreamState) error {
	refs, err := sess.store.Sources(ctx)
	if err := verifyConversationSources(ctx, s.knowledge, sess.DeptID, refs, err); err != nil {
		return err
	}
	st.historySources = refs
	return nil
}

func (s *ChatSendService) checkPriorSources(ctx context.Context, sess *Session, st *ragStreamState) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return verifyConversationSources(ctx, s.knowledge, sess.DeptID, st.historySources, nil)
}
