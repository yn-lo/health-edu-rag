package service

import (
	"context"
	"errors"
	"fmt"
	"time"

	"health-edu-rag/internal/domain/wiki/entity"
	"health-edu-rag/internal/domain/wiki/repository"
	"health-edu-rag/internal/shared/constants"
	apperrors "health-edu-rag/internal/shared/errors"
)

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
