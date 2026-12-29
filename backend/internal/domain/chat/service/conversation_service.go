package service

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"

	"health-edu-rag/internal/domain/chat/entity"
	"health-edu-rag/internal/domain/chat/repository"
	"health-edu-rag/internal/shared/constants"
	apperrors "health-edu-rag/internal/shared/errors"
	"health-edu-rag/internal/shared/rag"
)

// ConversationRepoPort 会话仓储能力（消费者定义，ISP）。*repository.ConversationRepo 实现此接口。
type ConversationRepoPort interface {
	ListByPatient(
		ctx context.Context, patientID int64, includeArchived bool, limit, offset int,
	) ([]*entity.Conversation, int64, error)
	GetByIDForPatient(
		ctx context.Context, id uuid.UUID, patientID int64,
	) (*entity.Conversation, error)
	Patch(
		ctx context.Context, id uuid.UUID, patientID int64,
		title *string, archived *bool,
	) (*entity.Conversation, error)
	Delete(ctx context.Context, id uuid.UUID, patientID int64) (int64, error)
}

// MessageRepoPort 消息仓储能力（消费者定义，ISP）。*repository.MessageRepo 实现此接口。
type MessageRepoPort interface {
	ConversationSources(ctx context.Context, convID uuid.UUID) ([]entity.Reference, error)
	ListByConversation(ctx context.Context, convID uuid.UUID, before *uuid.UUID, limit int) ([]*entity.Message, error)
	UpdateFeedback(ctx context.Context, messageID uuid.UUID, patientID int64, feedback string) (int64, error)
	FeedbackSummary(ctx context.Context, deptID int64) (repository.FeedbackCountRow, error)
	RecentFeedback(ctx context.Context, limit int, deptID int64) ([]repository.FeedbackRow, error)
}

// 消息反馈三态取值（宣教效果口径：回答是否解决患者问题）。
const (
	FeedbackSolved   = "solved"
	FeedbackPartial  = "partial"
	FeedbackUnsolved = "unsolved"
)

// ConversationService 会话管理：列表 / 详情 / 修改 / 删除 / 消息回看。
// 全部为单语句操作，无需事务；删除会话的级联由 DB ON DELETE CASCADE 处理（消息）。
// 含危机事件的会话不可删除（ON DELETE RESTRICT），保护安全审计轨迹。
type ConversationService struct {
	sources rag.SourceChecker
	conv    ConversationRepoPort
	msg     MessageRepoPort
}

// ConversationResponse 会话响应 DTO（契约 §3.2~3.5）。
type ConversationResponse struct {
	SourceStatus  string  `json:"source_status,omitempty"`
	ID            string  `json:"id"`
	Title         string  `json:"title"`
	LockedDeptID  *int64  `json:"locked_dept_id"`
	Archived      bool    `json:"archived"`
	LastMessageAt *string `json:"last_message_at"` // 尚无消息时为 null，避免零值时间 "0001-01-01T00:00:00Z"
	CreatedAt     string  `json:"created_at"`
}

// Reference 引用切片 DTO（契约 §3.6 references 字段）。
type Reference struct {
	ChunkID        string  `json:"chunk_id"`
	ArticleVersion int     `json:"article_version"`
	ArticleID      string  `json:"article_id"`
	ArticleTitle   string  `json:"article_title"`
	Content        string  `json:"content"`
	Score          float64 `json:"score"`
}

// MessageResponse 消息响应 DTO（契约 §3.6）。
type MessageResponse struct {
	ID             string      `json:"id"`
	ConversationID string      `json:"conversation_id"`
	Role           string      `json:"role"`
	Content        string      `json:"content"`
	ResultCode     *string     `json:"result_code"`
	References     []Reference `json:"references"`
	Feedback       *string     `json:"feedback"`
	CreatedAt      string      `json:"created_at"`
}

func toConversationResponse(c *entity.Conversation) ConversationResponse {
	var lastMsgAt *string
	if !c.LastMessageAt.IsZero() {
		v := c.LastMessageAt.Format(timeRFC3339)
		lastMsgAt = &v
	}
	return ConversationResponse{
		ID:            c.ID.String(),
		Title:         c.Title,
		LockedDeptID:  c.LockedDeptID,
		Archived:      c.IsArchived,
		LastMessageAt: lastMsgAt,
		CreatedAt:     c.CreatedAt.Format(timeRFC3339),
	}
}

func toMessageResponse(m *entity.Message) MessageResponse {
	refs := make([]Reference, 0, len(m.ReferencedChunks))
	for _, r := range m.ReferencedChunks {
		refs = append(refs, Reference{
			ChunkID:        r.ChunkID,
			ArticleID:      r.ArticleID,
			ArticleVersion: r.ArticleVersion,
			ArticleTitle:   r.ArticleTitle,
			Content:        r.Content,
			Score:          r.Score,
		})
	}
	var rc *string
	if m.ResultCode != "" {
		rc = &m.ResultCode
	}
	return MessageResponse{
		ID:             m.ID.String(),
		ConversationID: m.ConversationID.String(),
		Role:           m.Role,
		Content:        m.Content,
		ResultCode:     rc,
		References:     refs,
		Feedback:       m.Feedback,
		CreatedAt:      m.CreatedAt.Format(timeRFC3339),
	}
}

// NewConversationService 构造会话管理服务。
func NewConversationService(sources rag.SourceChecker, conv ConversationRepoPort,
	msg MessageRepoPort) *ConversationService {
	return &ConversationService{sources: sources, conv: conv, msg: msg}
}

// List 会话列表。includeArchived=true 时包含已归档会话。
func (s *ConversationService) List(
	ctx context.Context, patientID int64, includeArchived bool, limit, offset int,
) ([]*ConversationResponse, int64, error) {
	items, total, err := s.conv.ListByPatient(ctx, patientID, includeArchived, limit, offset)
	if err != nil {
		return nil, 0, err
	}
	out := make([]*ConversationResponse, 0, len(items))
	for _, c := range items {
		resp := toConversationResponse(c)
		out = append(out, &resp)
	}
	return out, total, nil
}

// Get 取会话详情。不存在或不属于该患者返回 AppError(404)。
func (s *ConversationService) Get(ctx context.Context, id uuid.UUID, patientID int64) (*ConversationResponse, error) {
	conv, err := s.ownedConversation(ctx, id, patientID)
	if err != nil {
		return nil, err
	}
	refs, err := s.msg.ConversationSources(ctx, id)
	resp := toConversationResponse(conv)
	resp.SourceStatus = sourceStatus(verifyConversationSources(ctx, s.sources, conv.LockedDeptID, refs, err))
	return &resp, nil
}

func (s *ConversationService) ownedConversation(ctx context.Context, id uuid.UUID,
	patientID int64) (*entity.Conversation, error) {
	conv, err := s.conv.GetByIDForPatient(ctx, id, patientID)
	if err != nil {
		return nil, fmt.Errorf("get conversation: %w", err)
	}
	if conv == nil {
		return nil, apperrors.NotFound("CHAT_CONVERSATION_NOT_FOUND", "会话不存在或不属于当前用户")
	}
	return conv, nil
}

// PatchInput 修改会话请求。指针字段为 nil 表示不更新；全 nil 返回 422。
type PatchInput struct {
	Title    *string
	Archived *bool
}

// Patch 修改会话标题/归档状态。返回更新后的 DTO。
func (s *ConversationService) Patch(
	ctx context.Context, id uuid.UUID, patientID int64, in PatchInput,
) (*ConversationResponse, error) {
	if in.Title == nil && in.Archived == nil {
		return nil, apperrors.Validation("CHAT_PATCH_EMPTY", "至少需要修改一个字段")
	}
	conv, err := s.conv.Patch(ctx, id, patientID, in.Title, in.Archived)
	if err != nil {
		return nil, fmt.Errorf("patch conversation: %w", err)
	}
	if conv == nil {
		return nil, apperrors.NotFound("CHAT_CONVERSATION_NOT_FOUND", "会话不存在或不属于当前用户")
	}
	resp := toConversationResponse(conv)
	return &resp, nil
}

// Delete 删除会话。不存在或不属于该患者返回 AppError(404)。
func (s *ConversationService) Delete(ctx context.Context, id uuid.UUID, patientID int64) error {
	rows, err := s.conv.Delete(ctx, id, patientID)
	if err != nil {
		// FK RESTRICT：含危机事件的会话不可删除，保护安全审计轨迹
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23503" {
			return apperrors.Conflict("CHAT_CRISIS_EVENT_EXISTS", "该会话包含危机事件记录，不可删除")
		}
		return fmt.Errorf("delete conversation: %w", err)
	}
	if rows == 0 {
		return apperrors.NotFound("CHAT_CONVERSATION_NOT_FOUND", "会话不存在或不属于当前用户")
	}
	return nil
}

// ListMessages 取会话消息列表（游标分页）。
// before 为 nil 时从最新开始；limit 控制单页大小（契约默认 50，最大 200）。
// 会话不存在或不属于该患者返回 AppError(404)。
func (s *ConversationService) ListMessages(
	ctx context.Context, convID uuid.UUID, patientID int64, before *uuid.UUID, limit int,
) ([]*MessageResponse, error) {
	// 先校验会话存在 + 所属
	conv, err := s.ownedConversation(ctx, convID, patientID)
	if err != nil {
		return nil, err
	}
	msgs, err := s.msg.ListByConversation(ctx, convID, before, limit)
	if err != nil {
		return nil, fmt.Errorf("list messages: %w", err)
	}
	msgs, err = patientMessages(ctx, s.sources, conv.LockedDeptID, msgs)
	if err != nil {
		return nil, err
	}
	// repo 按 created_at DESC 返回（游标分页语义）；前端按时间升序渲染，此处反转。
	// 分页加载更旧消息时同样反转后拼接到当前页之前，整体仍为升序。
	for i, j := 0, len(msgs)-1; i < j; i, j = i+1, j-1 {
		msgs[i], msgs[j] = msgs[j], msgs[i]
	}
	out := make([]*MessageResponse, 0, len(msgs))
	for _, m := range msgs {
		resp := toMessageResponse(m)
		out = append(out, &resp)
	}
	return out, nil
}

// Feedback 记录消息反馈（三态：solved/partial/unsolved）。
// 消息不存在或不属于该患者返回 AppError(404)。
func (s *ConversationService) Feedback(
	ctx context.Context, messageID uuid.UUID, patientID int64, feedback string,
) error {
	rows, err := s.msg.UpdateFeedback(ctx, messageID, patientID, feedback)
	if err != nil {
		return fmt.Errorf("update feedback: %w", err)
	}
	if rows == 0 {
		return apperrors.NotFound("CHAT_MESSAGE_NOT_FOUND", "消息不存在或不属于当前用户")
	}
	return nil
}

// FeedbackStatsItem 最近反馈条目（医护端统计列表）。
type FeedbackStatsItem struct {
	MessageID      string
	ConversationID string
	Feedback       string
	Content        string
	CreatedAt      string
}

// FeedbackStats 反馈统计：三态汇总 + 最近反馈列表。
type FeedbackStats struct {
	Total    int64
	Solved   int64
	Partial  int64
	Unsolved int64
	Recent   []FeedbackStatsItem
}

// FeedbackStats 医护端反馈统计：三态汇总 + 最近反馈（最多 limit 条，按反馈时间倒序）。
// 仅供 STAFF 角色使用（由 handler 层路由门禁保证）。
// 数据隔离：非超管仅统计本科室会话（按 conversations.locked_dept_id）的反馈，
// 避免普通医护通过统计接口读到其他科室对话的正文片段与消息标识。
func (s *ConversationService) FeedbackStats(
	ctx context.Context, actor CrisisActor, limit int,
) (*FeedbackStats, error) {
	deptID := int64(0)
	if actor.Role != constants.RoleSuperAdmin {
		// 非超管必须绑定科室：DeptID=0 会被仓储解释为"不过滤科室"，导致跨科室泄露反馈正文与消息标识。
		if actor.DeptID <= 0 {
			return nil, apperrors.Forbidden("CHAT_FEEDBACK_FORBIDDEN", "未绑定科室，无法查看反馈统计")
		}
		deptID = actor.DeptID
	}
	counts, err := s.msg.FeedbackSummary(ctx, deptID)
	if err != nil {
		return nil, fmt.Errorf("feedback summary: %w", err)
	}
	rows, err := s.msg.RecentFeedback(ctx, limit, deptID)
	if err != nil {
		return nil, fmt.Errorf("recent feedback: %w", err)
	}
	recent := make([]FeedbackStatsItem, 0, len(rows))
	for _, row := range rows {
		recent = append(recent, FeedbackStatsItem{
			MessageID:      row.MessageID.String(),
			ConversationID: row.ConversationID.String(),
			Feedback:       row.Feedback,
			Content:        row.Content,
			CreatedAt:      row.CreatedAt.Format(timeRFC3339),
		})
	}
	return &FeedbackStats{
		Total:    counts.Total,
		Solved:   counts.Solved,
		Partial:  counts.Partial,
		Unsolved: counts.Unsolved,
		Recent:   recent,
	}, nil
}

// patientMessages 统一用于患者历史与幂等回放。隐藏时只替换返回副本。
func patientMessages(ctx context.Context, checker rag.SourceChecker, dept *int64,
	msgs []*entity.Message) ([]*entity.Message, error) {
	ids := historySourceIDs(msgs)
	var current map[string]int
	if len(ids) > 0 && dept != nil {
		var err error
		current, err = checker.CurrentVersions(ctx, ids, *dept)
		if err != nil {
			return nil, sourcesUnavailable(ctx, err)
		}
	}
	out := make([]*entity.Message, len(msgs))
	for i, m := range msgs {
		out[i] = m
		if m.Role == constants.MessageRoleUser {
			continue
		}
		if m.SafetyChecked && !rag.HasPrescriptionReplacement(m.Content) {
			switch m.ResultCode {
			case constants.ResultAnswered:
				if validSources(m.ReferencedChunks, current) {
					continue
				}
			case constants.ResultClarify, constants.ResultRejected, constants.ResultIntercepted, constants.ResultCrisis:
				if len(m.ReferencedChunks) == 0 {
					continue
				}
			}
		}
		hidden := *m
		hidden.Content = "该回答的依据已无法核验，请重新提问或咨询医护人员。"
		if m.ResultCode == constants.ResultAnswered && !validSources(m.ReferencedChunks, current) {
			hidden.Content = "该回答引用的资料已更新或失效，已隐藏。"
		}
		hidden.ReferencedChunks = nil
		hidden.ResultCode = constants.ResultRejected
		hidden.RejectReason = constants.RejectReasonReviewUnavailable
		out[i] = &hidden
	}
	return out, nil
}

func validSources(refs []entity.Reference, current map[string]int) bool {
	for _, ref := range refs {
		if ref.ArticleVersion <= 0 || current[ref.ArticleID] != ref.ArticleVersion {
			return false
		}
	}
	return len(refs) > 0
}

func historySourceIDs(msgs []*entity.Message) []string {
	var ids []string
	for _, m := range msgs {
		if m.Role == constants.MessageRoleAssistant && m.SafetyChecked && m.ResultCode == constants.ResultAnswered {
			for _, ref := range m.ReferencedChunks {
				ids = append(ids, ref.ArticleID)
			}
		}
	}
	return ids
}
