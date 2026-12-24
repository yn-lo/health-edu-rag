package service

import (
	"context"
	"errors"
	"fmt"
	"time"

	"health-edu-rag/internal/domain/chat/entity"
	"health-edu-rag/internal/domain/chat/repository"
	"health-edu-rag/internal/shared/constants"
	apperrors "health-edu-rag/internal/shared/errors"
	"health-edu-rag/internal/shared/identity"
)

// timeRFC3339 时间格式常量（与契约 §0.1 对齐）。
const timeRFC3339 = "2006-01-02T15:04:05Z07:00"

// CrisisListItem 危机事件列表 DTO（handler 层消费，断绝 handler→repository 依赖）。
type CrisisListItem struct {
	ID               int64
	PatientID        int64
	PatientName      string
	ConversationID   string
	TriggeredContent string
	MatchedKeywords  []string
	Level            string
	IsHandled        bool
	HandlerID        *int64
	HandledAt        *string
	HandleNote       string
	CreatedAt        string
	// 接单响应时限与升级状态（P1 人工闭环）：医护端据此看出"还剩多久到期 / 是否已升级"。
	AcknowledgeDueAt   *string
	EscalatedAt        *string
	AcknowledgeOverdue bool
}

// CrisisRepoPort 危机事件仓储能力（消费者定义，ISP）。*repository.CrisisRepo 实现此接口。
type CrisisRepoPort interface {
	GetByID(ctx context.Context, id int64) (*entity.CrisisEvent, error)
	List(
		ctx context.Context, filter repository.CrisisFilter, limit, offset int,
	) ([]*repository.CrisisListRow, int64, error)
	MarkHandled(ctx context.Context, id, handlerID int64, note string) (bool, error)
}

// CrisisService 危机事件管理：医护端列表 + 处理。
type CrisisService struct {
	crisis CrisisRepoPort
}

// NewCrisisService 构造危机事件服务。
func NewCrisisService(crisis CrisisRepoPort) *CrisisService {
	return &CrisisService{crisis: crisis}
}

// CrisisActor 危机事件操作者上下文。
type CrisisActor = identity.Actor

// List 危机事件列表。level/handled 为空/nil 表示不过滤。
// 数据隔离：非超管仅查看本科室（按会话锁定科室过滤）的危机事件。
func (s *CrisisService) List(
	ctx context.Context, level, search string, handled *bool, actor CrisisActor, limit, offset int,
) ([]*CrisisListItem, int64, error) {
	filter := repository.CrisisFilter{Search: search, Level: level, Handled: handled}
	if actor.Role != constants.RoleSuperAdmin {
		// 非超管必须绑定科室：DeptID=0 会被仓储解释为"不过滤科室"，导致跨科室泄露患者姓名/触发内容。
		// 超管的全局权限不与该零值共用语义。
		if actor.DeptID <= 0 {
			return nil, 0, apperrors.Forbidden("CHAT_CRISIS_FORBIDDEN", "未绑定科室，无法查看危机事件")
		}
		filter.DeptID = actor.DeptID
	}
	rows, total, err := s.crisis.List(ctx, filter, limit, offset)
	if err != nil {
		return nil, 0, err
	}
	out := make([]*CrisisListItem, 0, len(rows))
	for _, r := range rows {
		item := &CrisisListItem{
			ID:               r.ID,
			PatientID:        r.PatientID,
			PatientName:      r.PatientName,
			ConversationID:   r.ConversationID.String(),
			TriggeredContent: r.TriggeredContent,
			MatchedKeywords:  r.MatchedKeywords,
			Level:            r.Level,
			IsHandled:        r.IsHandled,
			HandleNote:       r.HandleNote,
			CreatedAt:        r.CreatedAt.Format(timeRFC3339),
		}
		if r.HandlerID != nil {
			item.HandlerID = r.HandlerID
		}
		if r.HandledAt != nil {
			s := r.HandledAt.Format(timeRFC3339)
			item.HandledAt = &s
		}
		if r.AcknowledgeDueAt != nil {
			s := r.AcknowledgeDueAt.Format(timeRFC3339)
			item.AcknowledgeDueAt = &s
			// 未处理且已过接单时限 → 标记超时（供列表高亮；升级由 worker 定时扫描完成）。
			item.AcknowledgeOverdue = !r.IsHandled && r.AcknowledgeDueAt.Before(time.Now())
		}
		if r.EscalatedAt != nil {
			s := r.EscalatedAt.Format(timeRFC3339)
			item.EscalatedAt = &s
		}
		if item.MatchedKeywords == nil {
			item.MatchedKeywords = []string{}
		}
		out = append(out, item)
	}
	return out, total, nil
}

// Handle 标记危机事件为已处理。
// 数据隔离：非超管仅可处理本科室（会话锁定科室）的危机事件；未锁定科室的事件仅超管可处理
// （与 List 可见性一致，防止跨科室 IDOR 篡改/掩盖危机处置记录）。
// 不存在返回 AppError(404)；无权返回 AppError(403)；已处理返回 AppError(409)。
func (s *CrisisService) Handle(ctx context.Context, actor CrisisActor, eventID int64, note string) error {
	// 先校验存在（404 优先于 409）。D-MED-05: 用 errors.Is 判断哨兵错误，对齐 wiki repo 模式。
	existing, err := s.crisis.GetByID(ctx, eventID)
	if err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return apperrors.NotFound("CHAT_CRISIS_NOT_FOUND", "危机事件不存在")
		}
		return fmt.Errorf("get crisis event: %w", err)
	}
	if actor.Role != constants.RoleSuperAdmin &&
		(existing.LockedDeptID == 0 || existing.LockedDeptID != actor.DeptID) {
		return apperrors.Forbidden("CHAT_CRISIS_FORBIDDEN", "无权处理其他科室的危机事件")
	}
	if existing.IsHandled {
		return apperrors.Conflict("CHAT_CRISIS_ALREADY_HANDLED", "危机事件已处理")
	}
	ok, err := s.crisis.MarkHandled(ctx, eventID, actor.UserID, note)
	if err != nil {
		return fmt.Errorf("mark crisis handled: %w", err)
	}
	if !ok {
		// 并发场景：已被其他请求处理
		return apperrors.Conflict("CHAT_CRISIS_ALREADY_HANDLED", "危机事件已处理")
	}
	return nil
}
