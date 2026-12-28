package handler

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"time"

	"health-edu-rag/internal/domain/wiki/service"
	apperrors "health-edu-rag/internal/shared/errors"
	"health-edu-rag/internal/shared/pagination"
	"health-edu-rag/internal/shared/response"
)

// StaffArticleHandler 医护端文章管理（10 个端点，契约 §4.3~4.13）。
// 所有方法需 JWTAuth + RequireStaff 中间件（在 router.Mount 中挂载）。
type StaffArticleHandler struct {
	svc *service.ArticleService
}

// NewStaffArticleHandler 构造医护端文章 handler。
func NewStaffArticleHandler(svc *service.ArticleService) *StaffArticleHandler {
	return &StaffArticleHandler{svc: svc}
}

// createArticleRequest 创建文章请求体（契约 §4.3）。
// 知识条目元数据（P1）可选：来源/适用人群/有效期/内容风险等级（决定复审与检索可见性）。
type createArticleRequest struct {
	Title                string  `json:"title"`
	Content              string  `json:"content"`
	Summary              string  `json:"summary"`
	CoverURL             string  `json:"cover_url"`
	DepartmentID         int64   `json:"department_id"`
	AllowReference       bool    `json:"allow_reference"`
	Source               string  `json:"source"`
	ApplicablePopulation string  `json:"applicable_population"`
	ValidUntil           *string `json:"valid_until"`
	ContentRisk          string  `json:"content_risk"`
}

// Create POST /api/staff/wiki/articles — 创建草稿文章（REQ-WIKI-003）。
func (h *StaffArticleHandler) Create(w http.ResponseWriter, r *http.Request) {
	actor, err := currentActor(r)
	if err != nil {
		response.WriteError(w, r, err)
		return
	}
	var req createArticleRequest
	if err := decodeJSON(r, &req); err != nil {
		response.WriteError(w, r, err)
		return
	}
	validUntil, _, err := parseOptionalTime(req.ValidUntil)
	if err != nil {
		response.WriteError(w, r, err)
		return
	}
	dto, err := h.svc.Create(r.Context(), service.CreateInput{
		Title:                req.Title,
		Content:              req.Content,
		Summary:              req.Summary,
		CoverImageURL:        req.CoverURL,
		DepartmentID:         req.DepartmentID,
		AllowReference:       req.AllowReference,
		Source:               req.Source,
		ApplicablePopulation: req.ApplicablePopulation,
		ValidUntil:           validUntil,
		ContentRisk:          req.ContentRisk,
		Actor:                actor,
	})
	if err != nil {
		response.WriteError(w, r, err)
		return
	}
	response.WriteCreated(w, dto)
}

// List GET /api/staff/wiki/articles — 我的文章列表（含所有状态）。
// 查询参数：status、search、only_mine（可选）、department_id（可选，仅超管生效）、page、page_size。
func (h *StaffArticleHandler) List(w http.ResponseWriter, r *http.Request) {
	actor, err := currentActor(r)
	if err != nil {
		response.WriteError(w, r, err)
		return
	}
	p, err := pagination.Parse(r)
	if err != nil {
		response.WriteError(w, r, err)
		return
	}
	deptID, err := parseOptionalInt64Query(r, "department_id")
	if err != nil {
		response.WriteError(w, r, err)
		return
	}
	var onlyMine bool
	if raw := r.URL.Query().Get("only_mine"); raw != "" {
		onlyMine, err = strconv.ParseBool(raw)
		if err != nil {
			response.WriteError(w, r, apperrors.BadRequest("VALIDATION_INVALID_BOOL", "only_mine 参数无效"))
			return
		}
	}
	items, counts, err := h.svc.ListMine(r.Context(), service.ListMineInput{
		OnlyMine:     onlyMine,
		Status:       r.URL.Query().Get("status"),
		DepartmentID: deptID,
		Search:       r.URL.Query().Get("search"),
		Actor:        actor,
	}, p.PageSize, p.Offset())
	if err != nil {
		response.WriteError(w, r, err)
		return
	}
	response.WriteOK(w, struct {
		pagination.Result[service.ArticleStaffDTO]
		LegacyReviewCount int64 `json:"legacy_review_count"`
	}{pagination.NewResult(items, counts.Total, p), counts.LegacyReview})
}

// Get GET /api/staff/wiki/articles/{article_id} — 获取单篇文章详情（编辑回填用）。
// 鉴权：仅作者或超管可读（由 service.GetMine 校验）。
func (h *StaffArticleHandler) Get(w http.ResponseWriter, r *http.Request) {
	actor, err := currentActor(r)
	if err != nil {
		response.WriteError(w, r, err)
		return
	}
	id, err := parseArticleID(r)
	if err != nil {
		response.WriteError(w, r, err)
		return
	}
	dto, err := h.svc.GetMine(r.Context(), id, actor)
	if err != nil {
		response.WriteError(w, r, err)
		return
	}
	response.WriteOK(w, dto)
}

// Chunks GET /api/staff/wiki/articles/{article_id}/chunks — 列出文章生效切片（契约 §4.12）。
// 鉴权：仅作者或超管可读。用于编辑页诊断 RAG 切片状态。
func (h *StaffArticleHandler) Chunks(w http.ResponseWriter, r *http.Request) {
	actor, err := currentActor(r)
	if err != nil {
		response.WriteError(w, r, err)
		return
	}
	id, err := parseArticleID(r)
	if err != nil {
		response.WriteError(w, r, err)
		return
	}
	items, err := h.svc.ListChunks(r.Context(), id, actor)
	if err != nil {
		response.WriteError(w, r, err)
		return
	}
	response.WriteOK(w, map[string]any{"items": items, "total": len(items)})
}

// Revectorize POST /api/staff/wiki/articles/{article_id}/revectorize — 重新切片向量化（契约 §4.13）。
// 鉴权：仅作者或超管可触发；仅 published 状态可重新切片。
func (h *StaffArticleHandler) Revectorize(w http.ResponseWriter, r *http.Request) {
	actor, err := currentActor(r)
	if err != nil {
		response.WriteError(w, r, err)
		return
	}
	id, err := parseArticleID(r)
	if err != nil {
		response.WriteError(w, r, err)
		return
	}
	if err := h.svc.Revectorize(r.Context(), id, actor); err != nil {
		response.WriteError(w, r, err)
		return
	}
	writeSuccess(w)
}

// updateArticleRequest 更新文章请求体（指针字段 nil 表示不更新，契约 §4.5）。
// version 为客户端加载文章时的版本号；传入则启用乐观锁，并发编辑冲突返回 409。
// 知识条目元数据（P1）：来源/适用人群/有效期/内容风险等级，决定复审与检索可见性。
type updateArticleRequest struct {
	Title                *string `json:"title,omitempty"`
	Content              *string `json:"content,omitempty"`
	Summary              *string `json:"summary,omitempty"`
	CoverURL             *string `json:"cover_url,omitempty"`
	AllowReference       *bool   `json:"allow_reference,omitempty"`
	Source               *string `json:"source,omitempty"`
	ApplicablePopulation *string `json:"applicable_population,omitempty"`
	ValidUntil           *string `json:"valid_until,omitempty"`
	ContentRisk          *string `json:"content_risk,omitempty"`
	Version              *int    `json:"version,omitempty"`
}

// Update PUT /api/staff/wiki/articles/{article_id} — 更新文章（REQ-WIKI-005/015）。
func (h *StaffArticleHandler) Update(w http.ResponseWriter, r *http.Request) {
	actor, err := currentActor(r)
	if err != nil {
		response.WriteError(w, r, err)
		return
	}
	id, err := parseArticleID(r)
	if err != nil {
		response.WriteError(w, r, err)
		return
	}
	var req updateArticleRequest
	if err := decodeJSON(r, &req); err != nil {
		response.WriteError(w, r, err)
		return
	}
	validUntil, clearValidUntil, err := parseOptionalTime(req.ValidUntil)
	if err != nil {
		response.WriteError(w, r, err)
		return
	}
	dto, err := h.svc.Update(r.Context(), service.UpdateInput{
		Title:                req.Title,
		Content:              req.Content,
		Summary:              req.Summary,
		CoverImageURL:        req.CoverURL,
		AllowReference:       req.AllowReference,
		Source:               req.Source,
		ApplicablePopulation: req.ApplicablePopulation,
		ValidUntil:           validUntil,
		ClearValidUntil:      clearValidUntil,
		ContentRisk:          req.ContentRisk,
		ArticleID:            id,
		Actor:                actor,
		ExpectedVersion:      req.Version,
	})
	if err != nil {
		response.WriteError(w, r, err)
		return
	}
	response.WriteOK(w, dto)
}

// parseOptionalTime 解析可选时间字段（RFC3339）：
// nil → 不更新；空字符串 → 显式清空；非法格式 → 422。
func parseOptionalTime(raw *string) (parsed *time.Time, shouldClear bool, err error) {
	if raw == nil {
		return nil, false, nil
	}
	s := strings.TrimSpace(*raw)
	if s == "" {
		return nil, true, nil
	}
	t, perr := time.Parse(time.RFC3339, s)
	if perr != nil {
		return nil, false, apperrors.Validation("WIKI_VALID_UNTIL_INVALID", "valid_until 需为 RFC3339 时间格式")
	}
	return &t, false, nil
}

// Delete DELETE /api/staff/wiki/articles/{article_id} — 软删除文章（REQ-WIKI-004）。
func (h *StaffArticleHandler) Delete(w http.ResponseWriter, r *http.Request) {
	actor, err := currentActor(r)
	if err != nil {
		response.WriteError(w, r, err)
		return
	}
	id, err := parseArticleID(r)
	if err != nil {
		response.WriteError(w, r, err)
		return
	}
	if err := h.svc.Delete(r.Context(), id, actor); err != nil {
		response.WriteError(w, r, err)
		return
	}
	writeSuccess(w)
}

// Submit POST /api/staff/wiki/articles/{article_id}/submit — 提交审核（draft→pending，REQ-WIKI-009）。
func (h *StaffArticleHandler) Submit(w http.ResponseWriter, r *http.Request) {
	actor, err := currentActor(r)
	if err != nil {
		response.WriteError(w, r, err)
		return
	}
	id, err := parseArticleID(r)
	if err != nil {
		response.WriteError(w, r, err)
		return
	}
	if err := h.svc.SubmitForReview(r.Context(), id, actor); err != nil {
		response.WriteError(w, r, err)
		return
	}
	writeSuccess(w)
}

// approveArticleRequest 审核通过请求体（契约 §4.8）。
// version 为审核者实际审阅到的文章版本号（必填）：审核期间内容被编辑则返回 409，要求重新审阅。
type approveArticleRequest struct {
	Note    string `json:"note,omitempty"`
	Version int    `json:"version"`
}

// Approve POST /api/staff/wiki/articles/{article_id}/approve — 审核通过（pending→published，REQ-WIKI-009~012）。
// 管理员可自审；事务提交后异步入队向量化任务。
// 必须携带 version：审批绑定实际审阅版本，避免批准未审阅的新版本（P1）。
func (h *StaffArticleHandler) Approve(w http.ResponseWriter, r *http.Request) {
	actor, err := currentActor(r)
	if err != nil {
		response.WriteError(w, r, err)
		return
	}
	id, err := parseArticleID(r)
	if err != nil {
		response.WriteError(w, r, err)
		return
	}
	var req approveArticleRequest
	// spec §4.8：请求体 {note?: string, version: int}；body 可选——空 body 会在 service 层
	// 因缺少审阅版本被判 422，迫使客户端显式带上审阅版本。
	if r.ContentLength > 0 {
		if err := decodeJSON(r, &req); err != nil {
			response.WriteError(w, r, err)
			return
		}
	}
	if err := h.svc.Approve(r.Context(), service.ApproveInput{
		ArticleID:       id,
		Note:            req.Note,
		ExpectedVersion: req.Version,
		Actor:           actor,
	}); err != nil {
		response.WriteError(w, r, err)
		return
	}
	writeSuccess(w)
}

// rejectArticleRequest 驳回请求体（version 和 reason 必填，契约 §4.9）。
type rejectArticleRequest struct {
	Version int    `json:"version"`
	Reason  string `json:"reason"`
}

// Reject POST /api/staff/wiki/articles/{article_id}/reject — 驳回（pending→draft，REQ-WIKI-009/010）。
func (h *StaffArticleHandler) Reject(w http.ResponseWriter, r *http.Request) {
	actor, err := currentActor(r)
	if err != nil {
		response.WriteError(w, r, err)
		return
	}
	id, err := parseArticleID(r)
	if err != nil {
		response.WriteError(w, r, err)
		return
	}
	var req rejectArticleRequest
	if err := decodeJSON(r, &req); err != nil {
		response.WriteError(w, r, err)
		return
	}
	if err := h.svc.Reject(r.Context(), service.RejectInput{
		ExpectedVersion: req.Version,
		ArticleID:       id,
		Reason:          req.Reason,
		Actor:           actor,
	}); err != nil {
		response.WriteError(w, r, err)
		return
	}
	writeSuccess(w)
}

// Archive POST /api/staff/wiki/articles/{article_id}/archive — 归档已发布文章（published→archived，REQ-WIKI-001）。
func (h *StaffArticleHandler) Archive(w http.ResponseWriter, r *http.Request) {
	actor, err := currentActor(r)
	if err != nil {
		response.WriteError(w, r, err)
		return
	}
	id, err := parseArticleID(r)
	if err != nil {
		response.WriteError(w, r, err)
		return
	}
	if err := h.svc.Archive(r.Context(), id, actor); err != nil {
		response.WriteError(w, r, err)
		return
	}
	writeSuccess(w)
}

// Unarchive POST /api/staff/wiki/articles/{article_id}/unarchive — 恢复归档文章（旧版缺快照时进入待审核）。
// 仅管理员可执行；有审核快照时直接恢复发布并重建切片。
func (h *StaffArticleHandler) Unarchive(w http.ResponseWriter, r *http.Request) {
	actor, err := currentActor(r)
	if err != nil {
		response.WriteError(w, r, err)
		return
	}
	id, err := parseArticleID(r)
	if err != nil {
		response.WriteError(w, r, err)
		return
	}
	if err := h.svc.Unarchive(r.Context(), id, actor); err != nil {
		response.WriteError(w, r, err)
		return
	}
	writeSuccess(w)
}

type setFeaturedRequest struct {
	Rank int `json:"rank"`
}

func (h *StaffArticleHandler) SetFeatured(w http.ResponseWriter, r *http.Request) {
	actorIDAction(w, r, parseArticleID,
		func(ctx context.Context, id int64, req *setFeaturedRequest, actor service.Actor) error {
			return h.svc.SetFeaturedRank(ctx, id, req.Rank, actor)
		})
}

type moveFeaturedRequest struct {
	Direction string `json:"direction"`
}

// MoveFeatured 在本科室置顶序列内上移/下移一篇文章。
func (h *StaffArticleHandler) MoveFeatured(w http.ResponseWriter, r *http.Request) {
	actorIDAction(w, r, parseArticleID,
		func(ctx context.Context, id int64, req *moveFeaturedRequest, actor service.Actor) error {
			return h.svc.MoveFeatured(ctx, id, req.Direction, actor)
		})
}
