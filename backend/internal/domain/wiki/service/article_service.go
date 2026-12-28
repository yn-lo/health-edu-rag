// Package service 实现 wiki 域的业务编排：文章生命周期、审核状态机、跨科室引用授权、检索骨架。
// Service 层是唯一事务边界（data-flow.md §5），通过 postgres.TxManager.WithTx 开启；
// Repository 通过 ctx 内的事务句柄参与同一事务。
package service

import (
	"context"
	"errors"
	"fmt"
	"html"
	"log/slog"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"health-edu-rag/internal/domain/wiki/entity"
	"health-edu-rag/internal/domain/wiki/repository"
	"health-edu-rag/internal/shared/constants"
	"health-edu-rag/internal/shared/contenthash"
	apperrors "health-edu-rag/internal/shared/errors"
	"health-edu-rag/internal/shared/identity"
)

// summaryMaxRunes 文章摘要自动截取的字符数上限（REQ-WIKI-007）。
const summaryMaxRunes = 100

// titleMaxRunes 文章标题字符数上限，对齐 articles.title VARCHAR(255)。
// 前置校验避免超长标题落库触发 DB 错误（500），统一返回 422。
const titleMaxRunes = 255

// Actor 操作者上下文（由 handler 从 JWT ctx 提取后传入）。
type Actor = identity.Actor

// VectorizeEnqueuer 文章向量化任务入队（消费者定义，ISP）。
// 实现由 adapter.AsynqVectorizeEnqueuer 提供，将 int64 articleID 序列化为 asynq payload。
// ponytail: asynq 包仅暴露任务类型常量，入队由 adapter 实现；wiki 域不依赖 asynq 包，保持领域纯净，简化
type VectorizeEnqueuer interface {
	Enqueue(ctx context.Context, articleID int64) error
}

// ArticleRepoPort 文章持久化能力（消费者定义，ISP）。由 repository.ArticleRepo 实现。
type ArticleRepoPort interface {
	Create(ctx context.Context, a *entity.Article) error
	GetByID(ctx context.Context, id int64) (*entity.Article, error)
	GetPublishedByID(ctx context.Context, id int64) (*entity.Article, error)
	ListPublished(
		ctx context.Context, f repository.ListPublishedFilter, limit, offset int,
	) ([]*entity.Article, int64, error)
	ListForStaff(ctx context.Context, f repository.ListStaffFilter,
		limit, offset int) ([]*entity.Article, entity.StaffArticleCounts, error)
	UpdateFields(ctx context.Context, id int64, fields repository.UpdateFields) (*entity.Article, error)
	UpdateStatus(ctx context.Context, id int64, fromStatus, toStatus string, opts repository.StatusUpdateOpts) error
	ListFeatured(ctx context.Context, departmentID *int64, limit int) ([]*entity.Article, error)
	SetFeaturedRank(ctx context.Context, id int64, rank int) error
	ListFeaturedRanksByDept(ctx context.Context, departmentID int64) ([]entity.FeaturedRankEntry, error)
	SoftDelete(ctx context.Context, id int64) error
}

// AuditRepoPort 审计日志持久化能力。
type AuditRepoPort interface {
	Create(ctx context.Context, log *entity.ArticleAuditLog) error
}

// ChunkRepoPort 文章切片持久化能力（消费者定义，ISP）。由 repository.ChunkRepo 实现。
// 失效旧切片用于已发布文章内容变更后的版本切换（REQ-WIKI-016）；
// 列出生效切片用于医护端诊断 RAG 切片状态（契约 §4.12）。
type ChunkRepoPort interface {
	DeactivateByArticle(ctx context.Context, articleID int64) (int64, error)
	ListActiveByArticle(ctx context.Context, articleID int64) ([]*entity.ArticleChunk, error)
}

// OutboxRepoPort 向量化任务 outbox 持久化能力（消费者定义，ISP）。
// 事务内写入 outbox 记录，由 relay 进程扫描投递到 asynq，
// 保证文章发布/更新/恢复后向量化任务最终一致投递。
type OutboxRepoPort interface {
	Insert(ctx context.Context, articleID int64) error
}

// ReferenceRevoker 文章变动时撤销相关引用（消费者定义，ISP）。
// 由引用域 ReferenceService 实现，用于文章删除/归档时自动撤销已通过的引用。
type ReferenceRevoker interface {
	RevokeByArticle(ctx context.Context, articleID int64) error
}

// TxRunner 事务执行能力（消费者定义，ISP）。由 postgres.TxManager 实现；
// 抽成接口仅为单测可注入伪实现（直接同步执行 fn，不开真实事务）。
type TxRunner interface {
	WithTx(ctx context.Context, fn func(ctx context.Context) error) error
}

// ArticleService 文章生命周期服务：创建/查询/更新/审核状态机/软删除。
// 状态机：draft → pending → published → archived → deleted（REQ-WIKI-001）。
type ArticleService struct {
	repo       ArticleRepoPort
	audit      AuditRepoPort
	chunks     ChunkRepoPort
	tx         TxRunner
	vector     VectorizeEnqueuer
	outbox     OutboxRepoPort   // nil = 不写 outbox（旧版本兼容）
	refRevoker ReferenceRevoker // nil = 不撤销引用（旧版本兼容）
}

// NewArticleService 构造文章服务。
// vector 可为 nil（阶段 1 不入队，仅日志告警）。
// chunks 可为 nil（旧版本调用兼容，但已发布文章内容变更将无法失效旧切片，REQ-WIKI-016 会降级）。
// outbox 可为 nil（不写 outbox，仅事务外直接入队）。
// refRevoker 可为 nil（不撤销引用，文章删除/归档时不自动撤销关联引用）。
func NewArticleService(
	repo ArticleRepoPort, audit AuditRepoPort, chunks ChunkRepoPort, tx TxRunner, vector VectorizeEnqueuer,
	outbox OutboxRepoPort, refRevoker ReferenceRevoker,
) *ArticleService {
	return &ArticleService{
		repo: repo, audit: audit, chunks: chunks, tx: tx,
		vector: vector, outbox: outbox, refRevoker: refRevoker,
	}
}

// ============ DTO ============

// ArticleListItemDTO 已发布文章列表项（契约 §4.1）。
type ArticleListItemDTO struct {
	ID             int64      `json:"id"`
	Title          string     `json:"title"`
	Summary        string     `json:"summary"`
	CoverURL       string     `json:"cover_url"`
	DepartmentID   *int64     `json:"department_id"`
	DepartmentName string     `json:"department_name"`
	ViewCount      int64      `json:"view_count"`
	Version        int        `json:"version"`
	AllowReference bool       `json:"allow_reference"`
	FeaturedRank   int        `json:"featured_rank"`
	PublishedAt    *time.Time `json:"published_at"`
	CreatedAt      time.Time  `json:"created_at"`
}

// ArticleDetailDTO 已发布文章详情（契约 §4.2）。
type ArticleDetailDTO struct {
	ApplicablePopulation string     `json:"applicable_population"`
	ID                   int64      `json:"id"`
	Title                string     `json:"title"`
	Content              string     `json:"content"`
	Summary              string     `json:"summary"`
	CoverURL             string     `json:"cover_url"`
	DepartmentID         *int64     `json:"department_id"`
	DepartmentName       string     `json:"department_name"`
	ViewCount            int64      `json:"view_count"`
	Version              int        `json:"version"`
	AllowReference       bool       `json:"allow_reference"`
	AuthorID             int64      `json:"author_id"`
	AuthorName           string     `json:"author_name"`
	PublishedAt          *time.Time `json:"published_at"`
	CreatedAt            time.Time  `json:"created_at"`
}

// ArticleStaffDTO 医护端文章视图（含所有状态）。
type ArticleStaffDTO struct {
	ID      int64  `json:"id"`
	Title   string `json:"title"`
	Content string `json:"content"`
	// PublishedContent 最近审核通过的正文快照（患者端所见版本）。
	// 待重新审核期间与 Content 不同，供审核页对比"当前生效版本 / 待审核版本"。
	PublishedContent string     `json:"published_content"`
	Summary          string     `json:"summary"`
	CoverURL         string     `json:"cover_url"`
	Status           string     `json:"status"`
	Version          int        `json:"version"`
	DepartmentID     *int64     `json:"department_id"`
	DepartmentName   string     `json:"department_name"`
	AuthorID         int64      `json:"author_id"`
	AuthorName       string     `json:"author_name"`
	ReviewerID       *int64     `json:"reviewer_id"`
	ReviewComment    string     `json:"review_comment"`
	ViewCount        int64      `json:"view_count"`
	AllowReference   bool       `json:"allow_reference"`
	FeaturedRank     int        `json:"featured_rank"`
	PublishedAt      *time.Time `json:"published_at"`
	// 知识条目元数据（P1）：来源 / 适用人群 / 有效期 / 内容风险等级 / 复审逾期。
	Source               string     `json:"source"`
	ApplicablePopulation string     `json:"applicable_population"`
	ValidUntil           *time.Time `json:"valid_until"`
	ContentRisk          string     `json:"content_risk"`
	ReviewOverdue        bool       `json:"review_overdue"`
	NeedsLegacyReview    bool       `json:"needs_legacy_review"`
	CreatedAt            time.Time  `json:"created_at"`
	UpdatedAt            time.Time  `json:"updated_at"`
}

// ============ Create ============

// CreateInput 创建文章输入。
type CreateInput struct {
	Title          string
	Content        string
	Summary        string // 空则自动截取前 100 字（REQ-WIKI-007）
	CoverImageURL  string
	DepartmentID   int64
	AllowReference bool
	// 知识条目元数据（P1）：来源 / 适用人群 / 有效期 / 内容风险等级（空值按普通处理）。
	Source               string
	ApplicablePopulation string
	ValidUntil           *time.Time
	ContentRisk          string
	Actor                Actor
}

// Create 创建草稿文章（REQ-WIKI-003）。事务内：插入文章 + 审计日志。
func (s *ArticleService) Create(ctx context.Context, in CreateInput) (*ArticleStaffDTO, error) {
	if strings.TrimSpace(in.Title) == "" {
		return nil, apperrors.Validation("WIKI_TITLE_REQUIRED", "title 不能为空")
	}
	if utf8.RuneCountInString(in.Title) > titleMaxRunes {
		return nil, apperrors.Validation("WIKI_TITLE_TOO_LONG", "title 长度不能超过 255 字符")
	}
	if strings.TrimSpace(in.Content) == "" {
		return nil, apperrors.Validation("WIKI_CONTENT_REQUIRED", "content 不能为空")
	}
	if in.DepartmentID <= 0 {
		return nil, apperrors.Validation("WIKI_DEPT_REQUIRED", "department_id 不能为空")
	}
	// 内容风险等级决定复审周期与检索可见性，非法取值直接拒绝（P1）。
	if in.ContentRisk != "" && !entity.IsContentRiskValid(in.ContentRisk) {
		return nil, apperrors.Validation("WIKI_CONTENT_RISK_INVALID", "content_risk 只能为 normal 或 high")
	}
	// 数据隔离：非超管只能在本科室创建（REQ-SEC-001）
	if in.Actor.Role != constants.RoleSuperAdmin && in.DepartmentID != in.Actor.DeptID {
		return nil, apperrors.Forbidden("WIKI_DEPT_FORBIDDEN", "只能在本科室创建文章")
	}

	summary := in.Summary
	if summary == "" {
		summary = truncateRunes(stripHTMLTags(in.Content))
	}
	// 客户端提供的 summary 也统一规范化：剥离残留 HTML 标签并反转义实体（&quot;→"），
	// 避免前端纯文本渲染时字面量残留 &quot;（与自动生成的摘要行为一致）。
	summary = truncateRunes(stripHTMLTags(summary))
	deptID := in.DepartmentID
	a := &entity.Article{
		Title:                in.Title,
		Content:              in.Content,
		Summary:              summary,
		CoverImageURL:        in.CoverImageURL,
		Status:               constants.ArticleStatusDraft,
		Version:              1,
		ContentHash:          contenthash.SHA256(in.Content),
		AuthorID:             in.Actor.UserID,
		DepartmentID:         &deptID,
		AllowReference:       in.AllowReference,
		Source:               in.Source,
		ApplicablePopulation: in.ApplicablePopulation,
		ValidUntil:           in.ValidUntil,
		ContentRisk:          in.ContentRisk,
	}

	var created *entity.Article
	err := s.tx.WithTx(ctx, func(ctx context.Context) error {
		if err := s.repo.Create(ctx, a); err != nil {
			return fmt.Errorf("create article: %w", err)
		}
		if err := s.audit.Create(ctx, &entity.ArticleAuditLog{
			ArticleID:  a.ID,
			OperatorID: in.Actor.UserID,
			Action:     entity.AuditActionCreate,
			FromStatus: "",
			ToStatus:   constants.ArticleStatusDraft,
			Summary:    auditSummary(a),
		}); err != nil {
			return fmt.Errorf("audit create: %w", err)
		}
		created = a
		return nil
	})
	if err != nil {
		return nil, err
	}
	dto := toStaffDTO(created)
	return &dto, nil
}

// ============ Public Read ============

// ListPublished 已发布文章列表（匿名可访问，契约 §4.1）。departmentID 为 nil 表示不限定。
// allowReference 为 nil 表示不限定；true 表示仅公开文章。
// excludeDeptID 为 nil 表示不排除；非 nil 表示排除指定科室的文章。
// search 非空时按 title/summary 模糊匹配（前端搜索）。
func (s *ArticleService) ListPublished(
	ctx context.Context, departmentID *int64, allowReference *bool, excludeDeptID *int64,
	search string, limit, offset int,
) ([]ArticleListItemDTO, int64, error) {
	list, total, err := s.repo.ListPublished(
		ctx, repository.ListPublishedFilter{
			DepartmentID:   departmentID,
			AllowReference: allowReference,
			ExcludeDeptID:  excludeDeptID,
			Search:         search,
		}, limit, offset)
	if err != nil {
		return nil, 0, fmt.Errorf("list published: %w", err)
	}
	dtos := make([]ArticleListItemDTO, 0, len(list))
	for _, a := range list {
		dtos = append(dtos, toListItemDTO(a))
	}
	return dtos, total, nil
}

// GetPublished 已发布文章详情（匿名可访问，契约 §4.2）。
// 副作用：每次访问阅读量 +1（契约 §4.2 仅规定 +1，未定义去重，故不去重）。
func (s *ArticleService) GetPublished(ctx context.Context, id int64) (*ArticleDetailDTO, error) {
	a, err := s.repo.GetPublishedByID(ctx, id)
	if err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return nil, apperrors.NotFound("WIKI_ARTICLE_NOT_FOUND", "文章不存在或未发布")
		}
		return nil, fmt.Errorf("get published article: %w", err)
	}
	dto := toDetailDTO(a)
	return &dto, nil
}

func (s *ArticleService) ListFeatured(
	ctx context.Context, departmentID *int64, limit int,
) ([]ArticleListItemDTO, error) {
	list, err := s.repo.ListFeatured(ctx, departmentID, limit)
	if err != nil {
		return nil, fmt.Errorf("list featured: %w", err)
	}
	dtos := make([]ArticleListItemDTO, 0, len(list))
	for _, a := range list {
		dtos = append(dtos, toListItemDTO(a))
	}
	return dtos, nil
}

// SetFeaturedRank 设置文章置顶顺序：0 = 取消置顶，>0 = 置顶且数值为科室内顺序（1 最靠前），不限数量。
func (s *ArticleService) SetFeaturedRank(ctx context.Context, articleID int64, rank int, actor Actor) error {
	if rank < 0 {
		return apperrors.Validation("WIKI_INVALID_FEATURED_RANK", "置顶顺序必须为非负整数")
	}
	return s.tx.WithTx(ctx, func(ctx context.Context) error {
		a, err := s.repo.GetByID(ctx, articleID)
		if err != nil {
			return translateArticleErr(err)
		}
		if err := assertCanFeature(a, actor); err != nil {
			return err
		}
		if a.Status != constants.ArticleStatusPublished {
			return apperrors.Conflict("WIKI_FEATURED_NOT_PUBLISHED", "仅已发布文章可置顶")
		}
		if err := s.repo.SetFeaturedRank(ctx, articleID, rank); err != nil {
			return translateArticleErr(err)
		}
		return s.audit.Create(ctx, &entity.ArticleAuditLog{
			ArticleID:  articleID,
			OperatorID: actor.UserID,
			Action:     entity.AuditActionFeature,
			FromStatus: a.Status,
			ToStatus:   a.Status,
			Summary:    fmt.Sprintf("置顶顺序：%d", rank),
		})
	})
}

// MoveFeatured 在同科室置顶序列内上移/下移一篇文章（顺序仅对本科室患者列表生效）。
// 到两端时幂等成功，不报错。
func (s *ArticleService) MoveFeatured(ctx context.Context, articleID int64, direction string, actor Actor) error {
	if direction != "up" && direction != "down" {
		return apperrors.Validation("WIKI_INVALID_FEATURED_DIRECTION", "direction 必须为 up 或 down")
	}
	return s.tx.WithTx(ctx, func(ctx context.Context) error {
		a, err := s.repo.GetByID(ctx, articleID)
		if err != nil {
			return translateArticleErr(err)
		}
		if err := assertCanFeature(a, actor); err != nil {
			return err
		}
		neighbor, err := s.featuredNeighbor(ctx, a, direction)
		if err != nil {
			return err
		}
		if neighbor == nil {
			return nil
		}
		if err := s.swapFeaturedRank(ctx, a, neighbor); err != nil {
			return err
		}
		return s.audit.Create(ctx, &entity.ArticleAuditLog{
			ArticleID:  articleID,
			OperatorID: actor.UserID,
			Action:     entity.AuditActionFeature,
			FromStatus: a.Status,
			ToStatus:   a.Status,
			Summary:    "置顶排序：" + direction,
		})
	})
}

// featuredNeighbor 定位同科室置顶序列中的相邻文章；已在端点时返回 nil（幂等成功）。
func (s *ArticleService) featuredNeighbor(
	ctx context.Context, a *entity.Article, direction string,
) (*entity.FeaturedRankEntry, error) {
	if a.FeaturedRank <= 0 || a.DepartmentID == nil {
		return nil, apperrors.Conflict("WIKI_FEATURED_NOT_PINNED", "文章未置顶，无法调整顺序")
	}
	entries, err := s.repo.ListFeaturedRanksByDept(ctx, *a.DepartmentID)
	if err != nil {
		return nil, err
	}
	idx := -1
	for i, e := range entries {
		if e.ArticleID == a.ID {
			idx = i
			break
		}
	}
	if idx < 0 {
		return nil, apperrors.Conflict("WIKI_FEATURED_NOT_PINNED", "文章未置顶，无法调整顺序")
	}
	neighborIdx := idx - 1
	if direction == "down" {
		neighborIdx = idx + 1
	}
	if neighborIdx < 0 || neighborIdx >= len(entries) {
		return nil, nil
	}
	neighbor := entries[neighborIdx]
	return &neighbor, nil
}

// swapFeaturedRank 三步交换：先腾出当前位，再让相邻项占位，最后回填当前项，
// 避免 uq_articles_featured_rank 在中间态冲突（唯一索引不可延迟）。
func (s *ArticleService) swapFeaturedRank(
	ctx context.Context, a *entity.Article, neighbor *entity.FeaturedRankEntry,
) error {
	if err := s.repo.SetFeaturedRank(ctx, a.ID, 0); err != nil {
		return translateArticleErr(err)
	}
	if err := s.repo.SetFeaturedRank(ctx, neighbor.ArticleID, a.FeaturedRank); err != nil {
		return translateArticleErr(err)
	}
	return translateArticleErr(s.repo.SetFeaturedRank(ctx, a.ID, neighbor.Rank))
}

// ============ Staff Read ============

// ListMineInput 我的文章列表查询（契约 §4.4）。
type ListMineInput struct {
	OnlyMine     bool
	Status       string // 空 = 全部状态
	DepartmentID *int64 // 超管可指定；非超管强制为本科室
	Search       string // 标题/摘要模糊搜索（服务端分页，避免只搜当前页）
	Actor        Actor
}

// ListMine 医护端文章列表。数据隔离：非超管仅本科室；超管可指定 department_id 或全部（REQ-SEC-001）。
func (s *ArticleService) ListMine(
	ctx context.Context, in ListMineInput, limit, offset int,
) ([]ArticleStaffDTO, entity.StaffArticleCounts, error) {
	if in.Status != "" && !isValidArticleStatus(in.Status) {
		// Medium 2: 用独立错误码区分"查询参数校验"(422)与"状态机迁移冲突"(409)，
		// 避免 WIKI_INVALID_STATUS 同时承载 409/422 两个 HTTP 状态码语义冲突。
		return nil, entity.StaffArticleCounts{}, apperrors.Validation("WIKI_INVALID_STATUS_PARAM", "status 参数无效")
	}
	filter := repository.ListStaffFilter{Status: in.Status, Search: in.Search}
	if in.OnlyMine {
		filter.AuthorID = in.Actor.UserID
	}
	if in.Actor.Role == constants.RoleSuperAdmin {
		filter.DepartmentID = in.DepartmentID // nil = 全部
	} else {
		deptID := in.Actor.DeptID
		filter.DepartmentID = &deptID
	}
	list, counts, err := s.repo.ListForStaff(ctx, filter, limit, offset)
	if err != nil {
		return nil, entity.StaffArticleCounts{}, fmt.Errorf("list mine: %w", err)
	}
	dtos := make([]ArticleStaffDTO, 0, len(list))
	for _, a := range list {
		dtos = append(dtos, toStaffDTO(a))
	}
	return dtos, counts, nil
}

// GetMine 医护端按 ID 获取单篇文章（编辑回填用）。鉴权：仅作者或超管可读。
func (s *ArticleService) GetMine(ctx context.Context, articleID int64, actor Actor) (*ArticleStaffDTO, error) {
	article, err := s.repo.GetByID(ctx, articleID)
	if err != nil {
		return nil, translateArticleErr(err)
	}
	if err := assertCanAuthorOrAdmin(article, actor); err != nil {
		return nil, err
	}
	dto := toStaffDTO(article)
	return &dto, nil
}

// ArticleChunkDTO 文章切片视图（契约 §4.12）。隐藏 embedding 等内部字段。
type ArticleChunkDTO struct {
	ID          int64     `json:"id"`
	ChunkIndex  int       `json:"chunk_index"`
	Content     string    `json:"content"`
	ContentHash string    `json:"content_hash"`
	Version     int       `json:"version"`
	CreatedAt   time.Time `json:"created_at"`
}

// ListChunks 列出文章当前生效切片（契约 §4.12）。鉴权：仅作者或超管可读。
// 用于编辑页诊断 RAG 切片状态——published 文章应有切片，否则说明向量化失败。
func (s *ArticleService) ListChunks(ctx context.Context, articleID int64, actor Actor) ([]ArticleChunkDTO, error) {
	article, err := s.repo.GetByID(ctx, articleID)
	if err != nil {
		return nil, translateArticleErr(err)
	}
	if err := assertCanAuthorOrAdmin(article, actor); err != nil {
		return nil, err
	}
	if s.chunks == nil {
		return []ArticleChunkDTO{}, nil
	}
	chunks, err := s.chunks.ListActiveByArticle(ctx, articleID)
	if err != nil {
		return nil, fmt.Errorf("list chunks: %w", err)
	}
	dtos := make([]ArticleChunkDTO, 0, len(chunks))
	for _, c := range chunks {
		dtos = append(dtos, ArticleChunkDTO{
			ID:          c.ID,
			ChunkIndex:  c.ChunkIndex,
			Content:     c.Content,
			ContentHash: c.ContentHash,
			Version:     c.Version,
			CreatedAt:   c.CreatedAt,
		})
	}
	return dtos, nil
}

// Revectorize 重新切片向量化（契约 §4.13）。鉴权：仅作者或超管可触发。
// 仅 published 状态可重新切片；入队失败仅日志告警（与 Approve/Update 一致）。
func (s *ArticleService) Revectorize(ctx context.Context, articleID int64, actor Actor) error {
	article, err := s.repo.GetByID(ctx, articleID)
	if err != nil {
		return translateArticleErr(err)
	}
	if err := assertCanAuthorOrAdmin(article, actor); err != nil {
		return err
	}
	if article.Status != constants.ArticleStatusPublished {
		return apperrors.Conflict("WIKI_NOT_PUBLISHED", "仅已发布文章可重新切片")
	}
	if s.vector == nil {
		return apperrors.ServiceUnavailable("WIKI_VECTORIZE_UNAVAILABLE", "向量化服务未配置")
	}
	if err := s.vector.Enqueue(ctx, articleID); err != nil {
		// ponytail: 入队失败仅日志告警，不阻塞响应；worker 兜底重试或运维补偿，折中。
		slog.ErrorContext(ctx, "wiki: enqueue revectorize failed",
			"article_id", articleID, "err", err)
		return apperrors.ServiceUnavailable("WIKI_VECTORIZE_ENQUEUE_FAILED", "入队失败，请稍后重试")
	}
	return nil
}

// ============ Update ============

// UpdateInput 更新文章输入（指针字段为 nil 表示不更新）。
type UpdateInput struct {
	Title          *string
	Content        *string
	Summary        *string
	CoverImageURL  *string
	AllowReference *bool
	// 知识条目元数据（P1）：来源 / 适用人群 / 有效期 / 内容风险等级。
	Source               *string
	ApplicablePopulation *string
	ValidUntil           *time.Time
	// ClearValidUntil 显式清空有效期（客户端提交空字符串），与"未提交该字段"区分。
	ClearValidUntil bool
	ContentRisk     *string
	ArticleID       int64
	Actor           Actor
	// ExpectedVersion 客户端编辑时加载到的版本号；非 nil 时启用乐观锁，
	// 版本已被他人改动则返回 409，避免并发编辑丢失更新。nil 表示不校验（向后兼容旧客户端）。
	ExpectedVersion *int
}

// Update 更新文章（契约 §4.5）。检测 content_hash；已发布文章修改后版本号递增（REQ-WIKI-005/015）。
//
// P1 修复：已发布文章的**内容**修改视为"待审核修改版"，状态回到 pending（重新审核），
// 且不失效原切片、不触发重新向量化——审核通过前检索继续服务上一次审核通过的版本，
// 避免未审核内容直接进入患者可见的知识库。
// archived 状态为终态只读（REQ-WIKI-001 状态机）——禁止修改以保留历史完整性。
func (s *ArticleService) Update(ctx context.Context, in UpdateInput) (*ArticleStaffDTO, error) {
	if err := validateUpdateInput(in); err != nil {
		return nil, err
	}
	// 先取文章并鉴权（不在事务内，减少事务持有时间）
	article, err := s.repo.GetByID(ctx, in.ArticleID)
	if err != nil {
		return nil, translateArticleErr(err)
	}
	if err := assertCanAuthorOrAdmin(article, in.Actor); err != nil {
		return nil, err
	}
	// archived 终态只读：保留历史版本完整性，避免改内容后旧切片未失效/未重排版本。
	if article.Status == constants.ArticleStatusArchived {
		return nil, apperrors.Conflict("WIKI_ARCHIVED_READONLY", "归档文章不可修改")
	}

	fields := prepareUpdateFields(article, in)
	updated, err := s.commitUpdate(ctx, in.ArticleID, article.Status, in.Actor, fields)
	if err != nil {
		return nil, err
	}
	// 仅"仍为已发布"的文章才在修改后立即重建切片；回到待审核的文章等审核通过后再重建。
	s.enqueueVectorizeAfterUpdate(ctx, in.ArticleID, updated, fields.ContentHash != nil)
	dto := toStaffDTO(updated)
	return &dto, nil
}

// validateUpdateInput 显式传入的字段不可置空（与 Create 校验对齐，防止清空 title/content 造成脏数据）。
func validateUpdateInput(in UpdateInput) error {
	if in.Title != nil && strings.TrimSpace(*in.Title) == "" {
		return apperrors.Validation("WIKI_TITLE_REQUIRED", "title 不能为空")
	}
	if in.Title != nil && utf8.RuneCountInString(*in.Title) > titleMaxRunes {
		return apperrors.Validation("WIKI_TITLE_TOO_LONG", "title 长度不能超过 255 字符")
	}
	if in.Content != nil && strings.TrimSpace(*in.Content) == "" {
		return apperrors.Validation("WIKI_CONTENT_REQUIRED", "content 不能为空")
	}
	if in.ContentRisk != nil && !entity.IsContentRiskValid(*in.ContentRisk) {
		return apperrors.Validation("WIKI_CONTENT_RISK_INVALID", "content_risk 只能为 normal 或 high")
	}
	return nil
}

// prepareUpdateFields 构建待更新字段：内容变化时检测 content_hash（REQ-WIKI-015），
// summary 空则自动截取（仅在 content 也更新时生效），已发布文章修改后版本号递增（REQ-WIKI-005）。
// P1：已发布文章的患者可见/安全字段（正文、标题、摘要、风险等级）变更必须重新审核才对患者生效。
func prepareUpdateFields(article *entity.Article, in UpdateInput) repository.UpdateFields {
	fields := repository.UpdateFields{
		Title:                in.Title,
		Summary:              in.Summary,
		CoverImageURL:        in.CoverImageURL,
		AllowReference:       in.AllowReference,
		Source:               in.Source,
		ApplicablePopulation: in.ApplicablePopulation,
		ValidUntil:           in.ValidUntil,
		ClearValidUntil:      in.ClearValidUntil,
		ContentRisk:          in.ContentRisk,
		ExpectedVersion:      in.ExpectedVersion,
	}
	// 客户端提供的 summary 统一规范化：剥离 HTML 标签并反转义实体（&quot;→"）。
	if in.Summary != nil {
		normalized := truncateRunes(stripHTMLTags(*in.Summary))
		fields.Summary = &normalized
	}
	// 乐观锁守卫：客户端未传 ExpectedVersion 时，自动使用读取时的 version 防并发丢失更新。
	if fields.ExpectedVersion == nil {
		v := article.Version
		fields.ExpectedVersion = &v
	}
	if in.Content != nil && *in.Content != article.Content {
		newHash := contenthash.SHA256(*in.Content)
		if newHash != article.ContentHash {
			fields.Content = in.Content
			fields.ContentHash = &newHash
		}
	}
	if fields.Content != nil && (in.Summary == nil || *in.Summary == "") {
		summary := truncateRunes(stripHTMLTags(*fields.Content))
		fields.Summary = &summary
	}
	// 内容变更，或患者可见/安全相关字段（标题、摘要、风险等级）变更，一律要求在 SQL 内判定重新
	// 审核（published → pending + 版本递增），不依赖此处读到的状态——它与写入时的实际状态可能已
	// 漂移（P1 并发编辑绕过审核）。非 published 的文章由 SQL 的 CASE 保持原状态与版本
	// （draft/pending 内容编辑不变状态）。
	if fields.ContentHash != nil || patientVisibleFieldChanged(article, in, fields.Summary) {
		fields.ReReviewOnContentChange = true
	} else if article.Status == constants.ArticleStatusPublished {
		fields.IncrementVersion = true
	}
	return fields
}

// patientVisibleFieldChanged 判断患者可见/安全相关字段（标题、摘要、风险等级）是否相对当前值发生变化。
// 只认 content_hash 会放过"单独改标题/摘要/content_risk"——患者端读取的是当前标题与摘要，
// 降低风险等级还会改变检索与答案审核策略（P1 绕过审核）。summary 传规范化后的待写入值（nil 表示未改）。
func patientVisibleFieldChanged(article *entity.Article, in UpdateInput, summary *string) bool {
	if changedText(in.ApplicablePopulation, article.ApplicablePopulation) ||
		changedText(in.Title, article.Title) || changedText(summary, article.Summary) {
		return true
	}
	if in.ContentRisk != nil {
		risk := *in.ContentRisk
		if risk == "" {
			risk = entity.ContentRiskNormal
		}
		if risk != article.ContentRisk {
			return true
		}
	}
	// 封面与有效期同样影响患者所见/检索可见性：延长有效期可让过期资料继续被检索命中。
	if changedText(in.CoverImageURL, article.CoverImageURL) {
		return true
	}
	if in.ClearValidUntil && article.ValidUntil != nil {
		return true
	}
	if in.ValidUntil != nil &&
		(article.ValidUntil == nil || !in.ValidUntil.Equal(*article.ValidUntil)) {
		return true
	}
	return false
}

func changedText(next *string, current string) bool { return next != nil && *next != current }

// commitUpdate 事务内落库更新（REQ-WIKI-016/High 3/High 4）：
// 已发布文章内容变更后回到待审核（P1）——不失效旧切片、不写 outbox，
// 审核通过前检索继续服务上一次审核通过的切片；审核通过时（Approve）再重建切片。
// 审计日志在触发重新审核的更新时记录（正文/标题/摘要/content_risk 变更），
// 记录状态迁移（published→pending）与版本递增；纯元数据变更（封面/来源等）不记审计，
// 避免 FromStatus==ToStatus 的混淆噪声。
func (s *ArticleService) commitUpdate(
	ctx context.Context, articleID int64, fromStatus string, actor Actor, fields repository.UpdateFields,
) (*entity.Article, error) {
	var updated *entity.Article
	err := s.tx.WithTx(ctx, func(ctx context.Context) error {
		a, err := s.repo.UpdateFields(ctx, articleID, fields)
		if err != nil {
			if errors.Is(err, repository.ErrVersionConflict) {
				return apperrors.Conflict("WIKI_VERSION_CONFLICT", "文章已被他人修改，请刷新后重试")
			}
			return translateArticleErr(err)
		}
		// 防御分支：内容变更后状态理论上必为 pending（SQL 内 CASE 保证），
		// 故此分支仅在"直接改库等带外写入使行仍为 published"时兜底失效旧切片并写 outbox。
		// 正常路径不在此处理——切片留待 Approve 后重建。
		stillPublished := a.Status == constants.ArticleStatusPublished
		if fields.ContentHash != nil && stillPublished && s.chunks != nil {
			if _, dErr := s.chunks.DeactivateByArticle(ctx, articleID); dErr != nil {
				return fmt.Errorf("deactivate chunks on update: %w", dErr)
			}
		}
		if fields.ContentHash != nil && stillPublished && s.outbox != nil {
			if oErr := s.outbox.Insert(ctx, articleID); oErr != nil {
				return fmt.Errorf("outbox insert on update: %w", oErr)
			}
		}
		// 审计覆盖所有更新，而不只触发重新审核的更新：来源/适用人群/允许引用/封面等元数据
		// 也影响患者可见面与检索授权，只改这些字段即可绕过审计（P2）。
		if err := s.audit.Create(ctx, &entity.ArticleAuditLog{
			ArticleID:  a.ID,
			OperatorID: actor.UserID,
			Action:     entity.AuditActionUpdate,
			FromStatus: fromStatus,
			ToStatus:   a.Status,
			Summary:    auditSummary(a),
		}); err != nil {
			return fmt.Errorf("audit update: %w", err)
		}
		updated = a
		return nil
	})
	if err != nil {
		return nil, err
	}
	return updated, nil
}

// enqueueVectorizeAfterUpdate 事务提交后异步入队重新切片向量化（快速路径，与 Approve 模式一致）。
// 内容变更后状态一律回 pending（SQL 内 CASE 保证），故正常路径不会入队——重建发生在 Approve；
// 此处仅兜底"带外写入使行仍为 published"的场景。outbox 已在事务内写入（如触发）。
func (s *ArticleService) enqueueVectorizeAfterUpdate(
	ctx context.Context, articleID int64, updated *entity.Article, contentChanged bool,
) {
	if !contentChanged || updated.Status != constants.ArticleStatusPublished || s.vector == nil {
		return
	}
	if enqErr := s.vector.Enqueue(ctx, articleID); enqErr != nil {
		slog.ErrorContext(ctx, "wiki: enqueue vectorize on update failed (outbox will retry)",
			"article_id", articleID, "err", enqErr)
	}
}

// ============ Submit ============

// SubmitForReview 提交审核（draft → pending，契约 §4.6）。
func (s *ArticleService) SubmitForReview(ctx context.Context, articleID int64, actor Actor) error {
	article, err := s.repo.GetByID(ctx, articleID)
	if err != nil {
		return translateArticleErr(err)
	}
	if err := assertCanManage(article, actor); err != nil {
		return err
	}
	if article.Status != constants.ArticleStatusDraft {
		return apperrors.Conflict("WIKI_INVALID_STATUS", "仅草稿文章可提交审核")
	}
	return s.tx.WithTx(ctx, func(ctx context.Context) error {
		if err := s.repo.UpdateStatus(ctx, articleID,
			constants.ArticleStatusDraft, constants.ArticleStatusPending,
			repository.StatusUpdateOpts{}); err != nil {
			return s.translateArticleStatusErr(ctx, articleID, err)
		}
		return s.audit.Create(ctx, &entity.ArticleAuditLog{
			ArticleID:  articleID,
			OperatorID: actor.UserID,
			Action:     entity.AuditActionSubmit,
			FromStatus: constants.ArticleStatusDraft,
			ToStatus:   constants.ArticleStatusPending,
			Summary:    auditSummary(article),
		})
	})
}

// ============ Delete ============

// Delete 软删除文章（契约 §4.7）。任意状态可删除；is_deleted=true。
// 仅作者本人或超管可删除（契约 §4.7 "非作者或非本科室" → 403；超管除外）。
// 删除后自动撤销该文章的所有 approved 引用。
func (s *ArticleService) Delete(ctx context.Context, articleID int64, actor Actor) error {
	article, err := s.repo.GetByID(ctx, articleID)
	if err != nil {
		return translateArticleErr(err)
	}
	if err := assertCanAuthorOrAdmin(article, actor); err != nil {
		return err
	}
	err = s.tx.WithTx(ctx, func(ctx context.Context) error {
		if err := s.repo.SoftDelete(ctx, articleID); err != nil {
			return translateArticleErr(err)
		}
		// 失效该文章的生效切片：避免软删除后 DB 残留 active 切片（数据卫生）。
		if s.chunks != nil {
			if _, dErr := s.chunks.DeactivateByArticle(ctx, articleID); dErr != nil {
				return fmt.Errorf("deactivate chunks on delete: %w", dErr)
			}
		}
		return s.audit.Create(ctx, &entity.ArticleAuditLog{
			ArticleID:  articleID,
			OperatorID: actor.UserID,
			Action:     entity.AuditActionDelete,
			FromStatus: article.Status,
			ToStatus:   constants.ArticleStatusDeleted,
			Summary:    auditSummary(article),
		})
	})
	if err != nil {
		return err
	}
	// 事务外：撤销该文章的所有 approved 引用（fire-and-forget，不阻断删除主流程）。
	s.revokeReferencesAfterArticleChange(ctx, articleID)
	return nil
}

// ============ Approve ============

// ApproveInput 审核通过输入。
type ApproveInput struct {
	ArticleID int64
	Note      string // 可选审核备注
	Actor     Actor
	// ExpectedVersion 审核者实际审阅到的版本号（必填，由前端从列表/详情带上）。
	// 条件更新：版本不一致（审核期间被作者改成新内容）返回 409，要求重新审阅——
	// 避免"管理员看过 A 后作者改成 B，旧页面仍能批准 B"（P1）。
	ExpectedVersion int
}

// reviewedArticle 确认审核人看到的仍是当前待审版本，写入时还要用相同版本做条件更新。
func (s *ArticleService) reviewedArticle(ctx context.Context, id int64,
	actor Actor, version int) (*entity.Article, error) {
	if version <= 0 {
		return nil, apperrors.Validation("WIKI_REVIEW_VERSION_REQUIRED", "缺少审阅版本号，请刷新后重新审阅")
	}
	article, err := s.repo.GetByID(ctx, id)
	if err != nil {
		return nil, translateArticleErr(err)
	}
	if err := assertCanReview(article, actor); err != nil {
		return nil, err
	}
	if article.Status != constants.ArticleStatusPending {
		return nil, apperrors.Conflict("WIKI_INVALID_STATUS", "文章已不在待审核列表，请刷新")
	}
	if article.Version != version {
		return nil, apperrors.Conflict("WIKI_REVIEW_VERSION_CONFLICT", "文章内容已被修改，请刷新后重新审阅")
	}
	return article, nil
}

// Approve 审核通过（pending → published，契约 §4.8）。
// 管理员可自审（含自己的文章）；非本科室不可审核（超管除外）。
// 事务内写 outbox 记录 + 事务外直接入队向量化任务（快速路径），保证最终一致性。
// 审批绑定审阅版本：ExpectedVersion 与当前 version 不一致返回 409，要求重新审阅（P1）。
func (s *ArticleService) Approve(ctx context.Context, in ApproveInput) error {
	article, err := s.reviewedArticle(ctx, in.ArticleID, in.Actor, in.ExpectedVersion)
	if err != nil {
		return err
	}
	reviewerID := in.Actor.UserID
	err = s.tx.WithTx(ctx, func(ctx context.Context) error {
		if err := s.repo.UpdateStatus(ctx, in.ArticleID,
			constants.ArticleStatusPending, constants.ArticleStatusPublished,
			repository.StatusUpdateOpts{
				ReviewerID:         &reviewerID,
				ReviewComment:      strPtrOrNil(in.Note),
				SetPublishedAt:     true,
				ClearReviewOverdue: true,
				// 审批版本守卫：事务内再校验一次，覆盖"读取后、事务前"被编辑的窗口（P1）。
				ExpectedVersion: &in.ExpectedVersion,
			}); err != nil {
			return s.translateArticleStatusErr(ctx, in.ArticleID, err)
		}
		// 事务内写 outbox：保证向量化任务最终投递（即使事务外 Enqueue 失败，relay 兜底）。
		if s.outbox != nil {
			if oErr := s.outbox.Insert(ctx, in.ArticleID); oErr != nil {
				return fmt.Errorf("outbox insert on approve: %w", oErr)
			}
		}
		return s.audit.Create(ctx, &entity.ArticleAuditLog{
			ArticleID:  in.ArticleID,
			OperatorID: in.Actor.UserID,
			Action:     entity.AuditActionPublish,
			FromStatus: constants.ArticleStatusPending,
			ToStatus:   constants.ArticleStatusPublished,
			Summary:    auditSummary(article),
			Reason:     in.Note,
		})
	})
	if err != nil {
		return err
	}
	s.enqueuePublishedArticle(ctx, in.ArticleID)
	return nil
}

// 发布与恢复归档共用快速投递路径。任务已在事务内写入 outbox，投递失败由 relay 重试。
func (s *ArticleService) enqueuePublishedArticle(ctx context.Context, articleID int64) {
	if s.vector == nil {
		return
	}
	if err := s.vector.Enqueue(ctx, articleID); err != nil {
		slog.ErrorContext(ctx, "wiki: enqueue vectorize failed (outbox will retry)",
			"article_id", articleID, "err", err)
	}
}

// ============ Reject ============

// RejectInput 驳回输入。
type RejectInput struct {
	ExpectedVersion int
	ArticleID       int64
	Reason          string // 必填
	Actor           Actor
}

// Reject 驳回（pending → draft，契约 §4.9）。记录驳回原因。
func (s *ArticleService) Reject(ctx context.Context, in RejectInput) error {
	reason := strings.TrimSpace(in.Reason)
	if reason == "" {
		return apperrors.Validation("WIKI_REASON_REQUIRED", "reason 不能为空")
	}
	article, err := s.reviewedArticle(ctx, in.ArticleID, in.Actor, in.ExpectedVersion)
	if err != nil {
		return err
	}
	reviewerID := in.Actor.UserID
	return s.tx.WithTx(ctx, func(ctx context.Context) error {
		if err := s.repo.UpdateStatus(ctx, in.ArticleID,
			constants.ArticleStatusPending, constants.ArticleStatusDraft,
			repository.StatusUpdateOpts{
				ExpectedVersion: &in.ExpectedVersion,
				ReviewerID:      &reviewerID,
				ReviewComment:   &reason,
			}); err != nil {
			return s.translateArticleStatusErr(ctx, in.ArticleID, err)
		}
		return s.audit.Create(ctx, &entity.ArticleAuditLog{
			ArticleID:  in.ArticleID,
			OperatorID: in.Actor.UserID,
			Action:     entity.AuditActionReject,
			FromStatus: constants.ArticleStatusPending,
			ToStatus:   constants.ArticleStatusDraft,
			Summary:    auditSummary(article),
			Reason:     reason,
		})
	})
}

// ============ Archive ============

// Archive 归档已发布文章（published → archived，REQ-WIKI-001）。
// 仅 published 状态可归档；归档后文章对公众不可见，但保留版本以便历史回看。
// 事务内：状态迁移 + 失效切片 + 审计日志（AuditActionArchive）。
// 归档后自动撤销该文章的所有 approved 引用。
func (s *ArticleService) Archive(ctx context.Context, articleID int64, actor Actor) error {
	article, err := s.repo.GetByID(ctx, articleID)
	if err != nil {
		return translateArticleErr(err)
	}
	if err := assertCanManage(article, actor); err != nil {
		return err
	}
	if article.Status != constants.ArticleStatusPublished {
		return apperrors.Conflict("WIKI_INVALID_STATUS", "仅已发布文章可归档")
	}
	err = s.tx.WithTx(ctx, func(ctx context.Context) error {
		if err := s.repo.UpdateStatus(ctx, articleID,
			constants.ArticleStatusPublished, constants.ArticleStatusArchived,
			repository.StatusUpdateOpts{}); err != nil {
			return s.translateArticleStatusErr(ctx, articleID, err)
		}
		// 失效该文章的生效切片：归档文章不应再被检索命中（数据卫生）。
		if s.chunks != nil {
			if _, dErr := s.chunks.DeactivateByArticle(ctx, articleID); dErr != nil {
				return fmt.Errorf("deactivate chunks on archive: %w", dErr)
			}
		}
		return s.audit.Create(ctx, &entity.ArticleAuditLog{
			ArticleID:  articleID,
			OperatorID: actor.UserID,
			Action:     entity.AuditActionArchive,
			FromStatus: constants.ArticleStatusPublished,
			ToStatus:   constants.ArticleStatusArchived,
			Summary:    auditSummary(article),
		})
	})
	if err != nil {
		return err
	}
	// 事务外：撤销该文章的所有 approved 引用（fire-and-forget，不阻断归档主流程）。
	s.revokeReferencesAfterArticleChange(ctx, articleID)
	return nil
}

// Unarchive 恢复归档文章。未留存适用人群快照的旧文须先复审，通过后再重建切片。
// 事务内：状态迁移 + outbox 记录 + 审计日志；事务外：直接入队向量化任务（快速路径）。
func (s *ArticleService) Unarchive(ctx context.Context, articleID int64, actor Actor) error {
	article, err := s.repo.GetByID(ctx, articleID)
	if err != nil {
		return translateArticleErr(err)
	}
	if !constants.IsAdmin(actor.Role) {
		return apperrors.Forbidden("WIKI_FORBIDDEN", "仅管理员可恢复归档文章")
	}
	// 数据隔离：科室管理员只能恢复本科室文章（超管不限）——
	// 否则跨科室恢复归档会让他人科室内容重新公开（与 Archive/Approve 的科室校验一致）。
	if actor.Role != constants.RoleSuperAdmin &&
		(article.DepartmentID == nil || *article.DepartmentID != actor.DeptID) {
		return apperrors.Forbidden("WIKI_DEPT_MISMATCH", "非本科室文章不可恢复")
	}
	if article.Status != constants.ArticleStatusArchived {
		return apperrors.Conflict("WIKI_INVALID_STATUS", "仅归档文章可恢复")
	}
	target := constants.ArticleStatusPublished
	if article.LegacySnapshot {
		target = constants.ArticleStatusPending
	}
	err = s.tx.WithTx(ctx, func(ctx context.Context) error {
		if err := s.repo.UpdateStatus(ctx, articleID,
			constants.ArticleStatusArchived, target,
			repository.StatusUpdateOpts{}); err != nil {
			return s.translateArticleStatusErr(ctx, articleID, err)
		}
		// 事务内写 outbox：保证向量化任务最终投递，重建切片。
		if target == constants.ArticleStatusPublished && s.outbox != nil {
			if oErr := s.outbox.Insert(ctx, articleID); oErr != nil {
				return fmt.Errorf("outbox insert on unarchive: %w", oErr)
			}
		}
		return s.audit.Create(ctx, &entity.ArticleAuditLog{
			ArticleID:  articleID,
			OperatorID: actor.UserID,
			Action:     entity.AuditActionUnarchive,
			FromStatus: constants.ArticleStatusArchived,
			ToStatus:   target,
			Summary:    auditSummary(article),
		})
	})
	if err != nil {
		return err
	}
	if target == constants.ArticleStatusPublished {
		s.enqueuePublishedArticle(ctx, articleID)
	}
	return nil
}

// ============ 鉴权辅助 ============

// revokeReferencesAfterArticleChange 文章删除/归档后撤销关联的 approved 引用。
// fire-and-forget：撤销失败仅记录日志，不阻断主业务。
// ponytail: 事务外调用，引用撤销与文章状态迁移非强一致——若需强一致可移入事务，折中。
func (s *ArticleService) revokeReferencesAfterArticleChange(ctx context.Context, articleID int64) {
	if s.refRevoker == nil {
		return
	}
	if err := s.refRevoker.RevokeByArticle(ctx, articleID); err != nil {
		slog.ErrorContext(ctx, "wiki: revoke references after article change failed",
			"article_id", articleID, "err", err)
	}
}

// assertCanManage 校验：超管 / 本科室管理员 / 作者本人可编辑/提交/删除（REQ-SEC-002）。
// 权限矩阵：超管任意科室任意文章；科室管理员本科室任意文章；普通医护仅本人文章。
// 策略与 assertCanAuthorOrAdmin 完全一致（dupl 门禁发现的历史克隆），保留双名
// 以在调用点表达意图；未来若 Manage 需更严权限，在此分叉实现。
func assertCanManage(a *entity.Article, actor Actor) error {
	return assertCanAuthorOrAdmin(a, actor)
}

// assertCanAuthorOrAdmin 校验：超管 / 本科室管理员 / 作者本人可操作（用于 Update/Delete，契约 §4.5/4.7）。
// 权限矩阵：超管任意文章；科室管理员本科室任意文章；普通医护仅本人文章。
func assertCanAuthorOrAdmin(a *entity.Article, actor Actor) error {
	if actor.Role == constants.RoleSuperAdmin {
		return nil
	}
	if a.AuthorID == actor.UserID {
		return nil
	}
	// 科室管理员可操作本科室任意文章（含他人）。
	if actor.Role == constants.RoleDeptAdmin && a.DepartmentID != nil && *a.DepartmentID == actor.DeptID {
		return nil
	}
	return apperrors.Forbidden("WIKI_FORBIDDEN", "无权操作该文章")
}

// assertCanFeature 校验置顶设置权限：仅管理员可操作；超管可操作所有文章；科室管理员限本科室。
func assertCanFeature(a *entity.Article, actor Actor) error {
	if !constants.IsAdmin(actor.Role) {
		return apperrors.Forbidden("WIKI_FEATURED_FORBIDDEN", "仅管理员可设置置顶文章")
	}
	if actor.Role != constants.RoleSuperAdmin && (a.DepartmentID == nil || *a.DepartmentID != actor.DeptID) {
		return apperrors.Forbidden("WIKI_DEPT_MISMATCH", "非本科室文章不可设置置顶")
	}
	return nil
}

// assertCanReview 校验审核权限：仅管理员可审核；超管可审核所有文章（含自审）；科室管理员可审核本科室文章（含自审）。
func assertCanReview(a *entity.Article, actor Actor) error {
	// 仅管理员可审核文章（SUPER_ADMIN / DEPT_ADMIN）。
	if !constants.IsAdmin(actor.Role) {
		return apperrors.Forbidden("WIKI_REVIEW_FORBIDDEN", "仅管理员可审核文章")
	}
	// 超级管理员可审核所有文章（含自己的）。
	if actor.Role == constants.RoleSuperAdmin {
		return nil
	}
	// 科室管理员可审核本科室所有文章（含自己的），不可审核其他科室文章。
	if a.DepartmentID == nil || *a.DepartmentID != actor.DeptID {
		return apperrors.Forbidden("WIKI_DEPT_MISMATCH", "非本科室文章不可审核")
	}
	return nil
}

// ============ DTO 转换 ============

func toListItemDTO(a *entity.Article) ArticleListItemDTO {
	return ArticleListItemDTO{
		ID:             a.ID,
		Title:          a.Title,
		Summary:        a.Summary,
		CoverURL:       a.CoverImageURL,
		DepartmentID:   a.DepartmentID,
		DepartmentName: a.DepartmentName,
		ViewCount:      a.ViewCount,
		Version:        a.Version,
		AllowReference: a.AllowReference,
		FeaturedRank:   a.FeaturedRank,
		PublishedAt:    a.PublishedAt,
		CreatedAt:      a.CreatedAt,
	}
}

func toDetailDTO(a *entity.Article) ArticleDetailDTO {
	return ArticleDetailDTO{ApplicablePopulation: a.ApplicablePopulation,
		ID:             a.ID,
		Title:          a.Title,
		Content:        a.Content,
		Summary:        a.Summary,
		CoverURL:       a.CoverImageURL,
		DepartmentID:   a.DepartmentID,
		DepartmentName: a.DepartmentName,
		ViewCount:      a.ViewCount,
		Version:        a.Version,
		AllowReference: a.AllowReference,
		AuthorID:       a.AuthorID,
		AuthorName:     a.AuthorName,
		PublishedAt:    a.PublishedAt,
		CreatedAt:      a.CreatedAt,
	}
}

func toStaffDTO(a *entity.Article) ArticleStaffDTO {
	return ArticleStaffDTO{
		ID:                   a.ID,
		Title:                a.Title,
		Content:              a.Content,
		PublishedContent:     a.PublishedContent,
		Summary:              a.Summary,
		CoverURL:             a.CoverImageURL,
		Status:               a.Status,
		Version:              a.Version,
		DepartmentID:         a.DepartmentID,
		DepartmentName:       a.DepartmentName,
		AuthorID:             a.AuthorID,
		AuthorName:           a.AuthorName,
		ReviewerID:           a.ReviewerID,
		ReviewComment:        a.ReviewComment,
		ViewCount:            a.ViewCount,
		AllowReference:       a.AllowReference,
		FeaturedRank:         a.FeaturedRank,
		PublishedAt:          a.PublishedAt,
		Source:               a.Source,
		ApplicablePopulation: a.ApplicablePopulation,
		ValidUntil:           a.ValidUntil,
		ContentRisk:          a.ContentRisk,
		ReviewOverdue:        a.ReviewOverdue,
		NeedsLegacyReview:    a.Status == constants.ArticleStatusPending && a.LegacySnapshot,
		CreatedAt:            a.CreatedAt,
		UpdatedAt:            a.UpdatedAt,
	}
}

// ============ 通用辅助 ============

// auditSummary 生成审计日志摘要：标题 + 内容前若干字符（REQ-WIKI-002）。
// 仅记 Title 会丢失内容语义；用 "Title | Content" 拼接后按 rune 截取 100 字，
// 既保留标题上下文，又包含正文摘要，避免 PII 外泄风险（审计日志仅记录摘要长度受限的字符串）。
func auditSummary(a *entity.Article) string {
	return truncateRunes(stripHTMLTags(a.Title + " | " + a.Content))
}

// stripHTMLTags 去除 HTML 标签，返回纯文本。
// 用于从富文本 content 生成 summary 时剥离标签，避免摘要中出现 &lt;p&gt; 等转义标签。
var reHTMLTags = regexp.MustCompile(`<[^>]*>`)

func stripHTMLTags(s string) string {
	// 先剥标签，再解码 HTML 实体（如 &quot;→"、&amp;→&），
	// 否则自动摘要会残留字面量实体，前端纯文本渲染时原样显示为 &quot;。
	return html.UnescapeString(reHTMLTags.ReplaceAllString(s, ""))
}

// truncateRunes 按 rune 截断字符串到 summaryMaxRunes，避免截断多字节字符。
func truncateRunes(s string) string {
	runes := []rune(s)
	if len(runes) <= summaryMaxRunes {
		return s
	}
	return string(runes[:summaryMaxRunes])
}

// strPtrOrNil 空字符串返回 nil，否则返回指针。
func strPtrOrNil(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// translateArticleErr 把 repo 的 ErrNotFound 翻译为 AppError 404；其他原样返回。
func translateArticleErr(err error) error {
	if errors.Is(err, repository.ErrNotFound) {
		return apperrors.NotFound("WIKI_ARTICLE_NOT_FOUND", "文章不存在")
	}
	return err
}

// translateStatusErr 区分 UpdateStatus 的"行不存在(404)"与"条件不命中(409)"（article/reference 通用）。
// UpdateStatus 用 WHERE status=$from（+可选 version）条件更新，RowsAffected==0 可能是不存在、
// 状态并发漂移，或审批版本已被编辑覆盖；在同事务内二次 GetByID 区分：存在则 409，不存在则 404。
func translateStatusErr[T any](ctx context.Context, id int64, err error,
	get func(context.Context, int64) (T, error),
	notFoundCode, notFoundMsg, conflictCode, conflictMsg string,
) error {
	if !errors.Is(err, repository.ErrStatusConflict) {
		return err
	}
	if _, getErr := get(ctx, id); errors.Is(getErr, repository.ErrNotFound) {
		return apperrors.NotFound(notFoundCode, notFoundMsg)
	} else if getErr != nil {
		return getErr
	}
	return apperrors.Conflict(conflictCode, conflictMsg)
}

// translateArticleStatusErr 区分 UpdateStatus 的"行不存在(404)"与"状态不匹配(409)"。
func (s *ArticleService) translateArticleStatusErr(ctx context.Context, id int64, err error) error {
	return translateStatusErr(ctx, id, err, s.repo.GetByID,
		"WIKI_ARTICLE_NOT_FOUND", "文章不存在", "WIKI_INVALID_STATUS", "状态非预期，无法操作")
}

// isValidArticleStatus 文章状态白名单校验（draft|pending|published|archived|deleted）。
func isValidArticleStatus(s string) bool {
	switch s {
	case constants.ArticleStatusDraft, constants.ArticleStatusPending,
		constants.ArticleStatusPublished, constants.ArticleStatusArchived,
		constants.ArticleStatusDeleted:
		return true
	}
	return false
}
