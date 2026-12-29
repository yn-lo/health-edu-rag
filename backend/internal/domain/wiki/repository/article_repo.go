// Package repository 实现 wiki 域的持久化（手写 SQL + pgx）。
// 事务由 Service 层通过 postgres.TxFromCtx(ctx) 注入；无事务时回退到 pool。
package repository

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"health-edu-rag/internal/domain/wiki/entity"
	"health-edu-rag/internal/platform/postgres"
	"health-edu-rag/internal/shared/constants"
)

// ErrNotFound 通用"未找到"哨兵错误，service 层翻译为 404。
var ErrNotFound = errors.New("article not found")

// ErrStatusConflict 状态机条件更新不命中：状态已漂移，或审批版本已被编辑覆盖。
// service 层翻译为 409（重新审阅 / 刷新后重试）。
var ErrStatusConflict = errors.New("article status conflict")

// ErrVersionConflict 乐观锁冲突：带 ExpectedVersion 更新时当前版本与期望版本不一致（并发编辑）。
// service 层翻译为 409。
var ErrVersionConflict = errors.New("article version conflict")

// onlineDepartmentSQL 返回"文章所属科室仍在线"的可见性条件。
// 科室禁用 = 该科室整体知识库下线：其全部文章立即退出检索候选库与所有患者可见面
// （列表/精选/详情），无需重建切片——恢复启用后即时恢复，不产生向量化成本。
// alias 为 articles 表别名（空串表示无别名，如 UPDATE 语句）。
// department_id 为空表示全院公共知识，不受任何科室启用状态影响。
func onlineDepartmentSQL(alias string) string {
	col := "department_id"
	if alias != "" {
		col = alias + ".department_id"
	}
	return fmt.Sprintf(`(%s IS NULL OR NOT EXISTS (
		SELECT 1 FROM departments d WHERE d.id = %s AND d.is_active = false))`, col, col)
}

// readableSnapshotSQL 统一约束患者阅读、检索和历史引用。期限不依赖定时任务或通知成功。
var readableSnapshotSQL = `a.published_at IS NOT NULL AND a.published_version > 0
 AND a.published_content <> '' AND a.published_applicable_population IS NOT NULL
 AND (a.published_valid_until IS NULL OR a.published_valid_until > now())
 AND (a.published_content_risk = 'normal' OR
      (a.published_content_risk = 'high' AND NOT a.review_overdue
       AND a.published_at > now() - interval '90 days'))
 AND ` + onlineDepartmentSQL("a")

// legacySnapshotSQL 将首次送审与历史复审区分开。部分旧文没有发布时间或版本，
// 此时依赖送审记录，不从当前编辑稿反推历史快照。归档文章恢复时也须检查快照。
func legacySnapshotSQL(alias string) string {
	return fmt.Sprintf(`%[1]s.published_applicable_population IS NULL AND (
		%[1]s.status = 'archived' OR (%[1]s.status = 'pending' AND (
			%[1]s.published_at IS NOT NULL OR %[1]s.published_version > 0 OR EXISTS (
				SELECT 1 FROM article_audit_logs l WHERE l.article_id = %[1]s.id
					AND l.from_status IN ('published', 'archived') AND l.to_status = 'pending'
			)
		))
	)`, alias)
}

// articleColumns articles 表的核心列（不含 view 字段），用于 INSERT/SELECT。
const articleColumns = `id, title, content, summary, cover_image_url, status, version,
	content_hash, author_id, department_id, reviewer_id, review_comment, view_count, featured_rank,
	is_deleted, allow_reference, review_overdue, review_overdue_at, published_at,
	source, applicable_population, valid_until, content_risk,
	published_content, published_content_hash, published_version,
	published_title, published_summary, published_content_risk,
	published_cover_image_url, published_valid_until,
	created_at, updated_at`

// articleScanCols 与 articleColumns 一一对应（两处必须同步修改）。
const articleScanCols = `i.id, i.title, i.content, i.summary, i.cover_image_url, i.status, i.version,
	i.content_hash, i.author_id, i.department_id, i.reviewer_id, i.review_comment, i.view_count, i.featured_rank,
	i.is_deleted, i.allow_reference, i.review_overdue, i.review_overdue_at, i.published_at,
	i.source, i.applicable_population, i.valid_until, i.content_risk,
	i.published_content, i.published_content_hash, i.published_version,
	i.published_title, i.published_summary, i.published_content_risk,
	i.published_cover_image_url, i.published_valid_until,
	i.created_at, i.updated_at`

// ArticleRepo 文章仓储。
type ArticleRepo struct {
	pool *pgxpool.Pool
}

// NewArticleRepo 构造文章仓储。
func NewArticleRepo(pool *pgxpool.Pool) *ArticleRepo {
	return &ArticleRepo{pool: pool}
}

// Create 插入新文章。a.ID/a.CreatedAt/a.UpdatedAt/DepartmentName/AuthorName 由 RETURNING + JOIN 回填。
// published_content 不在此写入：文章首次审核通过（UpdateStatus → published）时才建立快照。
func (r *ArticleRepo) Create(ctx context.Context, a *entity.Article) error {
	const sql = `WITH ins AS (
		INSERT INTO articles
		(title, content, summary, cover_image_url, status, version, content_hash,
		 author_id, department_id, allow_reference,
		 source, applicable_population, valid_until, content_risk)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14)
		RETURNING ` + articleColumns + `
	)
	SELECT ` + articleScanCols + `,
		COALESCE(d.name, ''), COALESCE(u.username, '')
	FROM ins i
	LEFT JOIN departments d ON d.id = i.department_id
	LEFT JOIN users u ON u.id = i.author_id`
	return postgres.Q(ctx, r.pool).QueryRow(ctx, sql,
		a.Title, a.Content, a.Summary, a.CoverImageURL, a.Status, a.Version, a.ContentHash,
		a.AuthorID, a.DepartmentID, a.AllowReference,
		a.Source, a.ApplicablePopulation, a.ValidUntil, contentRiskOrDefault(a.ContentRisk),
	).Scan(
		&a.ID, &a.Title, &a.Content, &a.Summary, &a.CoverImageURL, &a.Status, &a.Version,
		&a.ContentHash, &a.AuthorID, &a.DepartmentID, &a.ReviewerID, &a.ReviewComment, &a.ViewCount, &a.FeaturedRank,
		&a.IsDeleted, &a.AllowReference, &a.ReviewOverdue, &a.ReviewOverdueAt, &a.PublishedAt,
		&a.Source, &a.ApplicablePopulation, &a.ValidUntil, &a.ContentRisk,
		&a.PublishedContent, &a.PublishedContentHash, &a.PublishedVersion,
		&a.PublishedTitle, &a.PublishedSummary, &a.PublishedContentRisk,
		&a.PublishedCoverImageURL, &a.PublishedValidUntil,
		&a.CreatedAt, &a.UpdatedAt,
		&a.DepartmentName, &a.AuthorName,
	)
}

// GetByID 按 ID 查询文章（含所有状态，供 staff 端使用）。
// 未找到返回 (nil, ErrNotFound)。
func (r *ArticleRepo) GetByID(ctx context.Context, id int64) (*entity.Article, error) {
	sql := `SELECT ` + articleScanCols + `, COALESCE(d.name, ''), COALESCE(u.username, ''), ` +
		legacySnapshotSQL("i") + `
		FROM articles i
		LEFT JOIN departments d ON d.id = i.department_id
		LEFT JOIN users u ON u.id = i.author_id
		WHERE i.id = $1 AND NOT i.is_deleted`
	a, err := scanArticleWithNames(postgres.Q(ctx, r.pool).QueryRow(ctx, sql, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return a, nil
}

// LockPublishedVersion 事务内锁定文章行（FOR UPDATE）并返回当前**已发布快照版本**（published_version）。
// 供向量化 Worker 在写入切片前复核版本：切片与 published_version 绑定（检索条件 c.version = a.published_version），
// 因此复核对象必须是 published_version——纯元数据变更（封面/来源等）只递增 version，
// 若改用 version 复核会导致重建产物版本与检索条件不符、整篇被排除（P1）。
// 并发发布/重新审核会在锁上排队，保证同文章的"读版本 → 写切片"串行化。
// 必须在调用方事务内执行（postgres.Q 取 ctx 事务）；未找到返回 ErrNotFound。
func (r *ArticleRepo) LockPublishedVersion(ctx context.Context, id int64) (int, error) {
	const sql = `SELECT published_version FROM articles WHERE id = $1 AND is_deleted = false FOR UPDATE`
	var v int
	err := postgres.Q(ctx, r.pool).QueryRow(ctx, sql, id).Scan(&v)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, ErrNotFound
	}
	if err != nil {
		return 0, fmt.Errorf("lock article published version: %w", err)
	}
	return v, nil
}

// GetPublishedByID 取已发布文章详情（含 department_name/author_name JOIN）。
// 原子 +1 阅读量（CTE UPDATE+JOIN）；契约 §4.2 规定每次访问 +1，未定义去重。
// 可见性与检索层对齐：published，或 pending 且曾发布（published_at 非空）——
// 后者是"已发布文章被修改、正在重新审核"，其旧切片仍被 RAG 引用，原文必须可读。
// P1：正文取 published_content（上次审核通过的快照），绝不返回编辑稿 content——
// 否则待审核的新正文会直接对患者公开（无需并发即可绕过审核）。
// 未找到（不存在/不可见/已删除）返回 (nil, ErrNotFound)。
func (r *ArticleRepo) GetPublishedByID(ctx context.Context, id int64) (*entity.Article, error) {
	sql := `WITH bumped AS (
		UPDATE articles a SET view_count = view_count + 1, updated_at = now()
		WHERE id = $1 AND is_deleted = false
		  AND (status = $2 OR (status = $3 AND published_at IS NOT NULL))
		  AND ` + readableSnapshotSQL + `
		RETURNING ` + strings.Replace(articleColumns, "applicable_population",
		"published_applicable_population AS applicable_population", 1) + `
	)
	SELECT ` + articleScanCols + `,
		COALESCE(d.name, ''), COALESCE(u.username, ''), false AS legacy_snapshot
	FROM bumped i
	LEFT JOIN departments d ON d.id = i.department_id
	LEFT JOIN users u ON u.id = i.author_id`
	row := postgres.Q(ctx, r.pool).QueryRow(ctx, sql, id,
		constants.ArticleStatusPublished, constants.ArticleStatusPending)
	a, err := scanArticleWithNames(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	// 患者端只读已审核快照：正文、标题、摘要、风险等级一律替换为 published_* 快照。
	// 否则作者改标题/摘要（或把 risk 降为 normal）后，患者与检索策略会立即读取未审核的新值（P1）。
	a.Version = a.PublishedVersion
	a.Content = a.PublishedContent
	a.ContentHash = a.PublishedContentHash
	a.Title = a.PublishedTitle
	a.Summary = a.PublishedSummary
	a.ContentRisk = a.PublishedContentRisk
	a.CoverImageURL = a.PublishedCoverImageURL
	a.ValidUntil = a.PublishedValidUntil
	return a, nil
}

// ListPublishedFilter 已发布文章列表过滤参数。DepartmentID 为 nil 表示不限定科室。
type ListPublishedFilter struct {
	DepartmentID   *int64
	AllowReference *bool  // nil = 不限定；true = 仅公开文章
	ExcludeDeptID  *int64 // nil = 不排除；非 nil = 排除指定科室的文章
	Search         string // 非空时按 title/summary ILIKE 模糊匹配（前端搜索）
}

// ListPublished 列出已发布文章（含 department_name JOIN），分页。total 为符合条件的总数。
func (r *ArticleRepo) ListPublished(
	ctx context.Context, f ListPublishedFilter, limit, offset int,
) ([]*entity.Article, int64, error) {
	where := "a.status = $1 AND a.is_deleted = false AND " + readableSnapshotSQL
	args := []any{constants.ArticleStatusPublished}
	if f.DepartmentID != nil {
		args = append(args, *f.DepartmentID)
		where += fmt.Sprintf(" AND a.department_id = $%d", len(args))
	}
	if f.AllowReference != nil {
		args = append(args, *f.AllowReference)
		where += fmt.Sprintf(" AND a.allow_reference = $%d", len(args))
	}
	if f.ExcludeDeptID != nil {
		args = append(args, *f.ExcludeDeptID)
		where += fmt.Sprintf(" AND a.department_id != $%d", len(args))
	}
	if s := strings.TrimSpace(f.Search); s != "" {
		args = append(args, "%"+s+"%")
		where += fmt.Sprintf(" AND (a.published_title ILIKE $%d OR a.published_summary ILIKE $%d)",
			len(args), len(args))
	}

	var total int64
	countSQL := `SELECT count(*) FROM articles a WHERE ` + where
	if err := postgres.Q(ctx, r.pool).QueryRow(ctx, countSQL, args...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count published articles: %w", err)
	}

	// 置顶排序的生效范围：选定具体科室时置顶优先（rank 升序），
	// "全部科室"不跨科室提升置顶（各科室 rank 无全局可比性），保持发布时间序。
	orderBy := "a.published_at DESC NULLS LAST, a.created_at DESC"
	if f.DepartmentID != nil {
		orderBy = "CASE WHEN a.featured_rank > 0 THEN 0 ELSE 1 END, a.featured_rank ASC, " + orderBy
	}
	args = append(args, limit, offset)
	listSQL := fmt.Sprintf(`SELECT a.id, a.published_title, '' AS content, a.published_summary,
		a.published_cover_image_url, a.status, a.published_version,
		a.published_content_hash, a.author_id, a.department_id, a.reviewer_id, a.review_comment,
		a.view_count, a.featured_rank,
		a.is_deleted, a.allow_reference, a.review_overdue, a.review_overdue_at, a.published_at,
		a.source, a.published_applicable_population, a.published_valid_until, a.published_content_risk,
		a.published_content, a.published_content_hash, a.published_version,
		a.published_title, a.published_summary, a.published_content_risk,
		a.published_cover_image_url, a.published_valid_until,
		a.created_at, a.updated_at,
		COALESCE(d.name, ''), COALESCE(u.username, ''), false AS legacy_snapshot
	FROM articles a
	LEFT JOIN departments d ON d.id = a.department_id
	LEFT JOIN users u ON u.id = a.author_id
	WHERE %s
	ORDER BY %s
	LIMIT $%d OFFSET $%d`, where, orderBy, len(args)-1, len(args))
	rows, err := postgres.Q(ctx, r.pool).Query(ctx, listSQL, args...)
	if err != nil {
		return nil, 0, fmt.Errorf("list published articles: %w", err)
	}
	defer rows.Close()

	out := make([]*entity.Article, 0)
	for rows.Next() {
		a, err := scanArticleWithNames(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, a)
	}
	return out, total, rows.Err()
}

func (r *ArticleRepo) ListFeatured(ctx context.Context, departmentID *int64, limit int) ([]*entity.Article, error) {
	where := "a.status = $1 AND a.is_deleted = false AND " + readableSnapshotSQL
	args := []any{constants.ArticleStatusPublished}
	if departmentID != nil {
		args = append(args, *departmentID)
		where += fmt.Sprintf(" AND a.department_id = $%d", len(args))
	}
	args = append(args, limit)
	listSQL := fmt.Sprintf(`SELECT a.id, a.published_title, '' AS content, a.published_summary,
		a.published_cover_image_url, a.status, a.published_version,
		a.published_content_hash, a.author_id, a.department_id, a.reviewer_id, a.review_comment,
		a.view_count, a.featured_rank,
		a.is_deleted, a.allow_reference, a.review_overdue, a.review_overdue_at, a.published_at,
		a.source, a.published_applicable_population, a.published_valid_until, a.published_content_risk,
		a.published_content, a.published_content_hash, a.published_version,
		a.published_title, a.published_summary, a.published_content_risk,
		a.published_cover_image_url, a.published_valid_until,
		a.created_at, a.updated_at,
		COALESCE(d.name, ''), COALESCE(u.username, ''), false AS legacy_snapshot
	FROM articles a
	LEFT JOIN departments d ON d.id = a.department_id
	LEFT JOIN users u ON u.id = a.author_id
	WHERE %s
	ORDER BY CASE WHEN a.featured_rank > 0 THEN 0 ELSE 1 END,
			a.featured_rank ASC, a.view_count DESC, a.published_at DESC NULLS LAST
		LIMIT $%d`, where, len(args))
	rows, err := postgres.Q(ctx, r.pool).Query(ctx, listSQL, args...)
	if err != nil {
		return nil, fmt.Errorf("list featured articles: %w", err)
	}
	defer rows.Close()
	out := make([]*entity.Article, 0, limit)
	for rows.Next() {
		a, err := scanArticleWithNames(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// ListStaffFilter staff 端文章列表过滤参数。Status/DepartmentID 为空/nil 表示不限定。
type ListStaffFilter struct {
	AuthorID     int64
	Status       string
	DepartmentID *int64
	Search       string // 按标题/摘要模糊匹配（前后端共用搜索框）
}

// ListForStaff 列出 staff 可见的文章（含 department_name JOIN），分页。
// 调用方负责传入 DepartmentID 进行数据隔离（REQ-SEC-001）。
func (r *ArticleRepo) ListForStaff(
	ctx context.Context, f ListStaffFilter, limit, offset int,
) ([]*entity.Article, entity.StaffArticleCounts, error) {
	where := "a.is_deleted = false"
	args := []any{}
	// status=deleted 时改用 is_deleted=true 过滤：SoftDelete 同时写 is_deleted=true + status=deleted，
	// is_deleted 已隐含 status，无需叠加 a.status='deleted'（避免双重过滤冗余）。
	if f.Status == constants.ArticleStatusDeleted {
		where = "a.is_deleted = true"
	} else if f.Status != "" {
		args = append(args, f.Status)
		where += fmt.Sprintf(" AND a.status = $%d", len(args))
	}
	if f.AuthorID != 0 {
		args = append(args, f.AuthorID)
		where += fmt.Sprintf(" AND a.author_id = $%d", len(args))
	}
	if f.DepartmentID != nil {
		args = append(args, *f.DepartmentID)
		where += fmt.Sprintf(" AND a.department_id = $%d", len(args))
	}
	if s := strings.TrimSpace(f.Search); s != "" {
		args = append(args, "%"+s+"%")
		where += fmt.Sprintf(" AND (a.title ILIKE $%d OR a.summary ILIKE $%d)", len(args), len(args))
	}

	var counts entity.StaffArticleCounts
	// 首次送审也没有快照，只统计有过发布记录的待审文章。筛选和权限条件与列表一致。
	countSQL := `SELECT count(*), count(*) FILTER (
		WHERE a.status = 'pending' AND ` + legacySnapshotSQL("a") + `
	) FROM articles a WHERE ` + where
	row := postgres.Q(ctx, r.pool).QueryRow(ctx, countSQL, args...)
	if err := row.Scan(&counts.Total, &counts.LegacyReview); err != nil {
		return nil, entity.StaffArticleCounts{}, fmt.Errorf("count staff articles: %w", err)
	}

	args = append(args, limit, offset)
	listSQL := fmt.Sprintf(`SELECT a.id, a.title, '' AS content, a.summary, a.cover_image_url, a.status, a.version,
		a.content_hash, a.author_id, a.department_id, a.reviewer_id, a.review_comment,
		a.view_count, a.featured_rank,
		a.is_deleted, a.allow_reference, a.review_overdue, a.review_overdue_at, a.published_at,
		a.source, a.applicable_population, a.valid_until, a.content_risk,
		a.published_content, a.published_content_hash, a.published_version,
		a.published_title, a.published_summary, a.published_content_risk,
		a.published_cover_image_url, a.published_valid_until,
		a.created_at, a.updated_at,
		COALESCE(d.name, ''), COALESCE(u.username, ''), `+legacySnapshotSQL("a")+`
	FROM articles a
	LEFT JOIN departments d ON d.id = a.department_id
	LEFT JOIN users u ON u.id = a.author_id
	WHERE %s
	ORDER BY CASE WHEN a.featured_rank > 0 THEN 0 ELSE 1 END,
		CASE WHEN a.featured_rank > 0 THEN a.department_id ELSE 0 END,
		a.featured_rank,
		a.created_at DESC, a.id DESC
	LIMIT $%d OFFSET $%d`, where, len(args)-1, len(args))
	rows, err := postgres.Q(ctx, r.pool).Query(ctx, listSQL, args...)
	if err != nil {
		return nil, entity.StaffArticleCounts{}, fmt.Errorf("list staff articles: %w", err)
	}
	defer rows.Close()

	out := make([]*entity.Article, 0)
	for rows.Next() {
		a, err := scanArticleWithNames(rows)
		if err != nil {
			return nil, entity.StaffArticleCounts{}, err
		}
		out = append(out, a)
	}
	return out, counts, rows.Err()
}

// UpdateFields 更新文章可变字段（不含阅读量）。仅更新非 nil 字段。
// 内容变更（ContentHash 非 nil）时按行当前状态判定：published → pending 并递增版本（重新审核，P1）。
// 返回更新后的实体（含 department_name/author_name JOIN）；不存在返回 ErrNotFound。
func (r *ArticleRepo) UpdateFields(ctx context.Context, id int64, fields UpdateFields) (*entity.Article, error) {
	b := &updateBuilder{sets: []string{"updated_at = now()"}}
	b.applyUpdateFields(fields)

	// 乐观锁：传入 ExpectedVersion 时追加 version 守卫，防止并发编辑互相覆盖（丢失更新）。
	versionClause := ""
	if fields.ExpectedVersion != nil {
		b.args = append(b.args, *fields.ExpectedVersion)
		versionClause = fmt.Sprintf(" AND version = $%d", len(b.args))
	}

	b.args = append(b.args, id)
	sql := fmt.Sprintf(`WITH updated AS (
		UPDATE articles SET %s WHERE id = $%d AND is_deleted = false%s
		RETURNING `+articleColumns+`, published_applicable_population
	)
	SELECT `+articleScanCols+`, COALESCE(d.name, ''), COALESCE(u.username, ''), `+legacySnapshotSQL("i")+`
	FROM updated i
	LEFT JOIN departments d ON d.id = i.department_id
	LEFT JOIN users u ON u.id = i.author_id`, strings.Join(b.sets, ", "), len(b.args), versionClause)
	a, err := scanArticleWithNames(postgres.Q(ctx, r.pool).QueryRow(ctx, sql, b.args...))
	if errors.Is(err, pgx.ErrNoRows) {
		// 带版本守卫时 0 行可能是"文章不存在"或"版本已被他人改动"，同事务内二次读取区分。
		if fields.ExpectedVersion != nil {
			if _, gerr := r.GetByID(ctx, id); gerr == nil {
				return nil, ErrVersionConflict
			} else if !errors.Is(gerr, ErrNotFound) {
				return nil, gerr
			}
		}
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return a, nil
}

// updateBuilder 累积 UPDATE 的 SET 子句与参数（按序生成 $N 占位符）。
type updateBuilder struct {
	sets []string
	args []any
}

// add 追加 "col = $N" 子句（占位符序号即参数下标 + 1）。
func (b *updateBuilder) add(col string, v any) {
	b.args = append(b.args, v)
	b.sets = append(b.sets, fmt.Sprintf("%s = $%d", col, len(b.args)))
}

// applyUpdateFields 按非 nil 字段追加 SET 子句（顺序固定，便于测试与审阅）。
// ponytail: 逐字段 if 展开而非反射——字段少、类型各异，反射带来的收益不抵可读性损失。
func (b *updateBuilder) applyUpdateFields(f UpdateFields) {
	if f.Title != nil {
		b.add("title", *f.Title)
	}
	if f.Content != nil {
		b.add("content", *f.Content)
	}
	if f.Summary != nil {
		b.add("summary", *f.Summary)
	}
	if f.CoverImageURL != nil {
		b.add("cover_image_url", *f.CoverImageURL)
	}
	if f.AllowReference != nil {
		b.add("allow_reference", *f.AllowReference)
	}
	if f.ContentHash != nil {
		b.add("content_hash", *f.ContentHash)
	}
	if f.Source != nil {
		b.add("source", *f.Source)
	}
	if f.ApplicablePopulation != nil {
		b.add("applicable_population", *f.ApplicablePopulation)
	}
	if f.ValidUntil != nil {
		b.add("valid_until", *f.ValidUntil)
	}
	// ClearValidUntil 显式清空有效期（客户端提交空字符串），与"未提交该字段"区分。
	if f.ClearValidUntil {
		b.sets = append(b.sets, "valid_until = NULL")
	}
	if f.ContentRisk != nil {
		b.add("content_risk", contentRiskOrDefault(*f.ContentRisk))
	}
	// 内容变更时按行**当前**状态判定（P1）：
	//   - published → pending 并递增版本（重新审核）；
	//   - 其余状态（draft/pending/archived）：状态保持不变，但**同样递增版本**。
	//
	// 版本号是编辑修订号（乐观锁 + 审批绑定版本），必须在每次有效修改时递增——
	// 否则草稿的 version 恒定不变，"旧页面保存"总能通过 version 守卫而静默覆盖新内容，
	// 待审核期间改正文也无法被审批绑定的版本校验发现（P1 并发编辑绕过审核）。
	// 发布版本由 published_version 单独维护（发布快照），与本编辑修订号解耦。
	if f.ReReviewOnContentChange {
		b.sets = append(b.sets,
			fmt.Sprintf("status = CASE WHEN status = '%s' THEN '%s' ELSE status END",
				constants.ArticleStatusPublished, constants.ArticleStatusPending),
			"version = version + 1")
	} else if f.IncrementVersion {
		// 旧文没有审核时的适用人群，重新保存即送审，不能推断旧人群。
		status := fmt.Sprintf("status = CASE WHEN status = '%s' AND published_applicable_population IS NULL "+
			"THEN '%s' ELSE status END", constants.ArticleStatusPublished, constants.ArticleStatusPending)
		b.sets = append(b.sets, "version = version + 1", status)
	}
}

// UpdateFields 文章更新字段（指针为 nil 表示不更新）。
type UpdateFields struct {
	Title          *string
	Content        *string
	Summary        *string
	CoverImageURL  *string
	AllowReference *bool
	ContentHash    *string
	// ReReviewOnContentChange 本次更新包含内容变更（ContentHash 非 nil）：由 UPDATE 语句按行
	// 当前状态判定——published 则回退 pending 并递增版本（重新审核）。判定必须在 SQL 内完成，
	// 不能依赖服务端读取时的状态快照（P1 并发编辑绕过审核）。
	ReReviewOnContentChange bool
	// 知识条目元数据（P1）。
	Source               *string
	ApplicablePopulation *string
	ValidUntil           *time.Time
	// ClearValidUntil 显式把 valid_until 置空（与 ValidUntil 为 nil 的"不更新"区分）。
	ClearValidUntil  bool
	ContentRisk      *string
	IncrementVersion bool
	ExpectedVersion  *int // 非 nil 时启用乐观锁：仅当当前 version 与之相等才更新，否则 ErrVersionConflict
}

// publishSnapshotSets 审核通过时固化的"已发布快照"列。快照必须覆盖患者可见与检索/审核策略
// 所依赖的全部字段：正文、标题、摘要、风险等级。只固化正文会让作者改标题/摘要或降 risk
// 后绕过审核直接生效（P1）。
var publishSnapshotSets = []string{
	"published_content = content", "published_content_hash = content_hash",
	"published_version = version", "published_applicable_population = applicable_population",
	"published_title = title", "published_summary = summary",
	"published_content_risk = content_risk",
	"published_cover_image_url = cover_image_url", "published_valid_until = valid_until",
}

// UpdateStatus 状态机迁移：更新 status，可选设置 reviewer_id/review_comment/published_at。
// 仅当当前状态匹配 fromStatus 时才更新（乐观锁，防并发状态漂移）。
//
// 发布（toStatus=published）时建立已发布快照（见 publishSnapshotSets：正文 + 标题/摘要/风险等级），
// 使患者端/RAG 读到本轮审核通过的版本；后续编辑只改编辑稿列，不再影响已发布版本（P1）。
//
// 返回 ErrStatusConflict 表示状态不匹配（service 层区分 404/409）；
// 带 ExpectedVersion 时版本不匹配同样返回 ErrStatusConflict（审批者看到的是旧版本，需重新审阅，P1）。
func (r *ArticleRepo) UpdateStatus(
	ctx context.Context, id int64, fromStatus, toStatus string, opts StatusUpdateOpts,
) error {
	sets := []string{"status = $3", "updated_at = now()"}
	args := []any{id, fromStatus, toStatus}
	if opts.ReviewerID != nil {
		args = append(args, *opts.ReviewerID)
		sets = append(sets, fmt.Sprintf("reviewer_id = $%d", len(args)))
	}
	if opts.ReviewComment != nil {
		args = append(args, *opts.ReviewComment)
		sets = append(sets, fmt.Sprintf("review_comment = $%d", len(args)))
	}
	if opts.SetPublishedAt {
		sets = append(sets, "published_at = now()")
	}
	// 发布：把当前编辑稿固化为已发布快照（与 status 同一条 UPDATE，天然原子）。
	// published_version 记录快照所属版本，检索据此只命中与审核版本一致的切片（P1）。
	if fromStatus == constants.ArticleStatusPending && toStatus == constants.ArticleStatusPublished {
		sets = append(sets, publishSnapshotSets...)
	}
	// 重新审核通过即清除复审逾期标记：否则高风险逾期文章即使重新审核发布，
	// 仍因 review_overdue=true 被检索层排除（P2）。审核动作本身已代表"已重新复审"。
	if opts.ClearReviewOverdue {
		sets = append(sets, "review_overdue = false", "review_overdue_at = NULL")
	}
	// 审批版本守卫：审核者审阅的是 version=$N 的内容；若已被编辑覆盖（版本漂移），
	// 条件更新不命中 → 拒绝，要求重新审阅（P1：避免批准未审阅的版本）。
	versionClause := ""
	if opts.ExpectedVersion != nil {
		args = append(args, *opts.ExpectedVersion)
		versionClause = fmt.Sprintf(" AND version = $%d", len(args))
	}
	sql := fmt.Sprintf(`UPDATE articles SET %s WHERE id = $1 AND status = $2 AND is_deleted = false%s`,
		strings.Join(sets, ", "), versionClause)
	tag, err := postgres.Q(ctx, r.pool).Exec(ctx, sql, args...)
	if err != nil {
		return fmt.Errorf("update article status: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrStatusConflict
	}
	return nil
}

// StatusUpdateOpts 状态更新附加选项。
type StatusUpdateOpts struct {
	ReviewerID     *int64
	ReviewComment  *string
	SetPublishedAt bool // toStatus=published 时设 published_at=now()
	// ClearReviewOverdue 审核通过时清除复审逾期标记（review_overdue=false, review_overdue_at=NULL）。
	ClearReviewOverdue bool
	// ExpectedVersion 非 nil 时启用审批版本守卫：仅当当前 version 与之相等才更新，
	// 否则返回 ErrStatusConflict（审核者审阅的版本已被编辑覆盖，需重新审阅）。
	ExpectedVersion *int
}

// SetFeaturedRank 设置文章置顶位次（rank=0 取消置顶）。
// 同一科室 rank 上有部分唯一索引 uq_articles_featured_rank，单条 UPDATE 同时"腾位+占位"时
// 索引按行序逐行校验，命中顺序不定会触发 23505。因此拆成两步：先释放目标位次
// （原占用者置 0、目标置 0），再给目标赋值。
// 使用 postgres.Q 加入调用方事务（service 层 WithTx）：任一失败可整体回滚。
func (r *ArticleRepo) SetFeaturedRank(ctx context.Context, id int64, rank int) error {
	q := postgres.Q(ctx, r.pool)
	// 第一步：目标置 0，并释放同科室占用该位次的其他文章。
	tag, err := q.Exec(ctx, `UPDATE articles
		SET featured_rank = 0, updated_at = now()
		WHERE id = $1
		   OR ($2 > 0 AND department_id = (SELECT department_id FROM articles WHERE id = $1)
		       AND featured_rank = $2)`, id, rank)
	if err != nil {
		return fmt.Errorf("release featured rank: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	// 第二步：rank=0 时保持取消置顶；否则占用目标位次。
	if rank > 0 {
		if _, err := q.Exec(ctx, `UPDATE articles
			SET featured_rank = $2, updated_at = now() WHERE id = $1`, id, rank); err != nil {
			return fmt.Errorf("set featured rank: %w", err)
		}
	}
	return nil
}

// ListFeaturedRanksByDept 返回科室当前置顶文章及顺序（rank 升序）。
// 用于置顶重排时定位相邻文章；不含未置顶与已删除文章。
func (r *ArticleRepo) ListFeaturedRanksByDept(
	ctx context.Context, departmentID int64,
) ([]entity.FeaturedRankEntry, error) {
	rows, err := postgres.Q(ctx, r.pool).Query(ctx,
		`SELECT id, featured_rank FROM articles
		 WHERE department_id = $1 AND is_deleted = false AND featured_rank > 0
		 ORDER BY featured_rank ASC, id ASC`, departmentID)
	if err != nil {
		return nil, fmt.Errorf("list featured ranks: %w", err)
	}
	defer rows.Close()
	out := make([]entity.FeaturedRankEntry, 0)
	for rows.Next() {
		var e entity.FeaturedRankEntry
		if err := rows.Scan(&e.ArticleID, &e.Rank); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// SoftDelete 软删除（is_deleted=true，status=deleted）。仅对未删除文章生效。
func (r *ArticleRepo) SoftDelete(ctx context.Context, id int64) error {
	tag, err := postgres.Q(ctx, r.pool).Exec(ctx,
		`UPDATE articles SET is_deleted = true, status = $2, updated_at = now()
		 WHERE id = $1 AND is_deleted = false`, id, constants.ArticleStatusDeleted)
	if err != nil {
		return fmt.Errorf("soft delete article: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// MarkOverdue 批量标记复审逾期：按内容风险区分有效期（P1）。
//   - 高风险（用药/检查准备/高风险护理）：发布满 90 天即标记；
//   - 普通宣教：发布满 180 天标记；
//   - 显式设置 valid_until 且已过期：无论风险等级一律标记。
//
// 同事务内 review_overdue=true, review_overdue_at=now()。返回被标记的文章 ID 列表（供调用方入队通知）。
// REQ-WIKI-017/018：定期扫描由 asynq PeriodicTask 触发。
// 包括正在修改的已发布快照。
func (r *ArticleRepo) MarkOverdue(ctx context.Context) ([]int64, error) {
	const sql = `UPDATE articles
		SET review_overdue = true, review_overdue_at = now(), updated_at = now()
		WHERE (review_overdue = false OR review_overdue_at IS NULL)
		  AND is_deleted = false
		  AND status IN ($1,$3) AND published_at IS NOT NULL
		  AND (
		        (published_content_risk = $2 AND published_at <= now() - interval '90 days')
		     OR (published_content_risk <> $2 AND published_at <= now() - interval '180 days')
		     OR (published_valid_until IS NOT NULL AND published_valid_until <= now())
		  )
		RETURNING id`
	rows, err := postgres.Q(ctx, r.pool).Query(ctx, sql, constants.ArticleStatusPublished,
		entity.ContentRiskHigh, constants.ArticleStatusPending)
	if err != nil {
		return nil, fmt.Errorf("mark overdue articles: %w", err)
	}
	defer rows.Close()
	ids := make([]int64, 0)
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("scan overdue article id: %w", err)
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// RetryReviewNotice 仅重置通知时间，逾期标记须保持到审核通过。
func (r *ArticleRepo) RetryReviewNotice(ctx context.Context, id int64) error {
	_, err := postgres.Q(ctx, r.pool).Exec(ctx,
		`UPDATE articles SET review_overdue_at=NULL WHERE id=$1 AND review_overdue`, id)
	if err != nil {
		return fmt.Errorf("schedule overdue notice retry: %w", err)
	}
	return nil
}

func scanArticleWithNames(s postgres.Scanner) (*entity.Article, error) {
	a := &entity.Article{}
	err := s.Scan(
		&a.ID, &a.Title, &a.Content, &a.Summary, &a.CoverImageURL, &a.Status, &a.Version,
		&a.ContentHash, &a.AuthorID, &a.DepartmentID, &a.ReviewerID, &a.ReviewComment, &a.ViewCount, &a.FeaturedRank,
		&a.IsDeleted, &a.AllowReference, &a.ReviewOverdue, &a.ReviewOverdueAt, &a.PublishedAt,
		&a.Source, &a.ApplicablePopulation, &a.ValidUntil, &a.ContentRisk,
		&a.PublishedContent, &a.PublishedContentHash, &a.PublishedVersion,
		&a.PublishedTitle, &a.PublishedSummary, &a.PublishedContentRisk,
		&a.PublishedCoverImageURL, &a.PublishedValidUntil,
		&a.CreatedAt, &a.UpdatedAt,
		&a.DepartmentName, &a.AuthorName, &a.LegacySnapshot,
	)
	if err != nil {
		return nil, fmt.Errorf("scan article with names: %w", err)
	}
	return a, nil
}

// contentRiskOrDefault 内容风险等级空值时按普通处理（建库默认值与列默认值一致）。
func contentRiskOrDefault(v string) string {
	if v == "" {
		return entity.ContentRiskNormal
	}
	return v
}

// HomeTopics 只推荐本科室可阅读、已建立当前版本向量的普通风险文章。
// 仅取已审核标题，不将待审修改或其他科室的内容用作问题。
func (r *ArticleRepo) HomeTopics(ctx context.Context, dept *int64, limit int) ([]string, error) {
	q := `SELECT a.published_title FROM articles a
		JOIN departments d ON d.id=a.department_id AND d.is_public AND d.is_active
		WHERE a.status='published' AND NOT a.is_deleted AND a.published_content_risk='normal'
		AND ($1::bigint IS NULL OR a.department_id=$1) AND ` + readableSnapshotSQL + `
		AND char_length(trim(a.published_title)) BETWEEN 1 AND 20
		AND a.published_title !~ '[[:cntrl:]《》]'
		AND EXISTS (SELECT 1 FROM article_chunks c WHERE c.article_id=a.id
			AND c.is_active AND c.version=a.published_version AND c.embedding IS NOT NULL)
		GROUP BY a.published_title HAVING count(*)=1
		ORDER BY min(NULLIF(a.featured_rank,0)) NULLS LAST, char_length(a.published_title), a.published_title
		LIMIT $2`
	rows, err := postgres.Q(ctx, r.pool).Query(ctx, q, dept, limit)
	if err != nil {
		return nil, fmt.Errorf("read home topics: %w", err)
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}
