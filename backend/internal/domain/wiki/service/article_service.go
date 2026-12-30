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

// 标题、知识来源和适用人群均为 VARCHAR(255)，按字符数校验。
const articleFieldMaxRunes = 255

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
	if err := validateArticleText(&in.Title, &in.Content, &in.Source, &in.ApplicablePopulation); err != nil {
		return nil, err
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
	if err := validateArticleText(in.Title, in.Content, in.Source, in.ApplicablePopulation); err != nil {
		return nil, err
	}
	if in.ContentRisk != nil && !entity.IsContentRiskValid(*in.ContentRisk) {
		return nil, apperrors.Validation("WIKI_CONTENT_RISK_INVALID", "content_risk 只能为 normal 或 high")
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

// 更新时只校验显式传入的字段。来源和适用人群允许清空。
func validateArticleText(title, content, source, population *string) error {
	if title != nil && strings.TrimSpace(*title) == "" {
		return apperrors.Validation("WIKI_TITLE_REQUIRED", "title 不能为空")
	}
	if title != nil && utf8.RuneCountInString(*title) > articleFieldMaxRunes {
		return apperrors.Validation("WIKI_TITLE_TOO_LONG", "title 长度不能超过 255 字符")
	}
	if content != nil && strings.TrimSpace(*content) == "" {
		return apperrors.Validation("WIKI_CONTENT_REQUIRED", "content 不能为空")
	}
	if source != nil && utf8.RuneCountInString(*source) > articleFieldMaxRunes {
		return apperrors.Validation("WIKI_SOURCE_TOO_LONG", "知识来源不能超过 255 字")
	}
	if population != nil && utf8.RuneCountInString(*population) > articleFieldMaxRunes {
		return apperrors.Validation("WIKI_APPLICABLE_POPULATION_TOO_LONG", "适用人群不能超过 255 字")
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
