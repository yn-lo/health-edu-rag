// Package entity 定义 wiki 域的聚合根与值对象。
package entity

import "time"

// Article 文章聚合根，对应 articles 表。
// 状态机：draft → pending → published → archived → deleted（软删除 is_deleted=true，REQ-WIKI-001）。
// View 字段（DepartmentName/AuthorName）由 JOIN 查询填充，仅用于读模型，不写入表。
type Article struct {
	ID            int64
	Title         string
	Content       string // 编辑稿：作者最新提交的正文，可能是未审核内容（仅医护端可读）
	Summary       string
	CoverImageURL string
	Status        string
	Version       int
	ContentHash   string
	// PublishedContent 最近一次审核通过的正文快照；患者端详情与 RAG 检索一律读它，
	// 使"已发布文章正在重新审核"期间不会把未审核的新正文展示给患者（P1）。
	// 从未发布的文章为空串。
	PublishedContent     string
	PublishedContentHash string
	// PublishedVersion 快照对应的文章版本号（published_content 写入时的 version）。
	// 检索据此只命中与该版本一致的切片，避免并发重建产生的超前版本切片被命中。0 表示无快照。
	PublishedVersion int
	// PublishedTitle/PublishedSummary/PublishedContentRisk 与 PublishedContent 同属已发布快照：
	// 患者在详情页看到的是标题/摘要，检索与答案审核策略读的是 content_risk。若这三者读当前编辑稿，
	// 作者改标题/摘要即可绕过审核直接对患者生效，降 risk 还会提前放宽审核策略（P1）。
	PublishedTitle       string
	PublishedSummary     string
	PublishedContentRisk string
	// PublishedCoverImageURL/PublishedValidUntil 同属已发布快照：
	// 患者详情读封面、检索读有效期，若读编辑稿则改封面/延长有效期可绕过审核生效（P1）。
	PublishedCoverImageURL string
	PublishedValidUntil    *time.Time
	AuthorID               int64
	DepartmentID           *int64
	ReviewerID             *int64
	ReviewComment          string
	ViewCount              int64
	FeaturedRank           int
	IsDeleted              bool
	AllowReference         bool
	ReviewOverdue          bool
	ReviewOverdueAt        *time.Time
	PublishedAt            *time.Time
	CreatedAt              time.Time
	UpdatedAt              time.Time

	// 知识条目元数据（P1）：来源 / 适用人群 / 有效期 / 内容风险等级。
	// ContentRisk 决定逾期策略与检索可见性：high 的资料有效期更短，
	// 且"高风险 + 已逾期"不再参与检索（见 search_service / chunk_repo）。
	Source               string
	ApplicablePopulation string
	ValidUntil           *time.Time
	ContentRisk          string

	// View 字段（JOIN 填充，写操作忽略）
	DepartmentName string
	AuthorName     string
	LegacySnapshot bool // 已发布过但未留存经审核的适用人群。
}

// StaffArticleCounts 为相同权限和筛选范围下的文章数及其中待补审的历史文章数。
type StaffArticleCounts struct {
	Total        int64
	LegacyReview int64
}

// FeaturedRankEntry 科室内置顶序列表项：重排时用于定位相邻置顶文章。
type FeaturedRankEntry struct {
	ArticleID int64
	Rank      int
}

// 内容风险等级（articles.content_risk）。
const (
	// ContentRiskNormal 普通宣教内容：逾期 180 天后标记待复审。
	ContentRiskNormal = "normal"
	// ContentRiskHigh 用药/检查准备/高风险护理内容：逾期 90 天即标记，且逾期后退出检索。
	ContentRiskHigh = "high"
)

// IsContentRiskValid 校验内容风险等级取值。
func IsContentRiskValid(v string) bool {
	return v == ContentRiskNormal || v == ContentRiskHigh
}

// 审计动作常量（article_audit_logs.action），避免魔法值。
// article_audit_logs.action 列无 CHECK 约束（见 schema.sql），新增动作无需迁移。
const (
	AuditActionCreate    = "create"
	AuditActionUpdate    = "update"
	AuditActionSubmit    = "submit"
	AuditActionPublish   = "publish"
	AuditActionReject    = "reject"
	AuditActionDelete    = "delete"
	AuditActionArchive   = "archive"
	AuditActionUnarchive = "unarchive"
	AuditActionFeature   = "feature"
	// 引用授权操作（REQ-WIKI-002，D-HIGH-05）。
	AuditActionReferenceApply   = "reference_apply"
	AuditActionReferenceApprove = "reference_approve"
	AuditActionReferenceReject  = "reference_reject"
	AuditActionReferenceRevoke  = "reference_revoke"
)
