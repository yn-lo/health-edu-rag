// Package rag 定义 RAG 流程中的跨域接口与安全审查逻辑。
// 作为 shared 层的跨域契约包，由消费者（chat 域）定义接口，
// wiki / base / config 域实现并注入（ISP）。
// 安全审查逻辑（InputSafetyFilter / OutputSafetyFilter）也在此包，
// 因为它仅依赖 shared/constants，不耦合任何业务域。
package rag

import "context"

// Department 跨域科室 DTO。仅包含 chat 域需要的字段。
// IsActive=false 表示科室已禁用——该科室整体知识库下线，不得再作为检索范围。
type Department struct {
	ID       int64
	Name     string
	IsActive bool
}

// DepartmentResolver 跨域：base 域实现。
// 解析患者可访问的科室，用于会话锁定（REQ-CHAT-019）。
type DepartmentResolver interface {
	// ResolveForPatient 校验患者可访问 selectedDeptID 并返回其对应的 Department：
	// nil 或 0 表示"全部科室"（不限检索范围，返回零值 Department）；>0 为具体科室，
	// 须在患者可见列表（所属科室 ∪ 公共科室）内，否则返回 403。
	// 返回的 Department 仅用于校验/语境提示，检索范围由调用方按零值判定为全库。
	ResolveForPatient(ctx context.Context, patientID int64, selectedDeptID *int64) (Department, error)
	// ResolveForAnonymous 校验匿名用户可选 selectedDeptID：仅允许公共且启用的科室；
	// nil 或 0 表示"全部科室"（不限定）；具体 id 不在公共科室列表中返回 403。
	// 匿名用户不得访问非公共科室（与患者端"公共科室"可见性一致）。
	ResolveForAnonymous(ctx context.Context, selectedDeptID *int64) (Department, error)
	// ResolveByID 按科室 id 精确取名并返回启用状态，用于会话已锁定、续聊未携带
	// selected_dept_id 时回填科室名（供统一理解与审查作为语境提示），以及复核该科室是否仍在线。
	// 不做可访问性校验；未找到返回零值 Department（ID=0），不返回错误。
	ResolveByID(ctx context.Context, deptID int64) (Department, error)
	// ResolveDefault 返回问答默认责任科室：优先配置的 chat.default_dept_id，
	// 未配置（<=0）时取第一个 is_public 且启用的科室。
	// 用于匿名用户与未指定科室（0/nil，含历史无锁定科室）的会话落到具体责任科室，
	// 避免 chat 域在无科室语境下对常规宣教问题机械追问。
	// 无可用科室时返回零值 Department（ID=0），不返回错误。
	ResolveDefault(ctx context.Context) (Department, error)
}

// Chunk 检索命中的知识切片。对应 wiki 域 article_chunks。
// 字段对齐 GET /api/chat/conversations/{id}/messages 响应中的 references。
type Chunk struct {
	Index                int     `json:"-"`
	ApplicablePopulation string  `json:"-"`
	ChunkID              string  `json:"chunk_id"`
	ArticleVersion       int     `json:"article_version"`
	ArticleID            string  `json:"article_id"`
	ArticleTitle         string  `json:"article_title"`
	Content              string  `json:"content"`
	Score                float64 `json:"score"`
	VecScore             float64 `json:"vec_score,omitempty"` // 向量相似度分数（1 - cosine_distance），用于 OOD 检测
	// ContentRisk 文章来源的内容风险等级（high=用药/检查准备/高风险护理）。
	// 命中高风险资料时本轮答案必须完整生成后经语义审核再展示（REQ-CHAT-012~014）。
	ContentRisk string `json:"content_risk,omitempty"`
}

// SearchQuery 检索请求。
type SearchQuery struct {
	SummaryTitle string // 仅从患者原话中的完整首页摘要问句提取，不接受模型填充
	Query        string // 改写后的 Standalone Question
	DeptID       *int64 // 限定科室范围；nil 表示不限定
	TopK         int    // 检索数量
}

// Citation 只来自服务端历史记录，合并引文可能对应同一文章的多个片段。
type Citation struct {
	ArticleID string
	Version   int
	Content   string
}

// KnowledgeSearcher 跨域：wiki 域实现。
// 向量检索 + 可选 Rerank（REQ-WIKI-014）。
type KnowledgeSearcher interface {
	SourceChecker
	ReadArticles(ctx context.Context, deptID int64, hits []Chunk) ([]Chunk, error)
	ReadCitations(context.Context, int64, []Citation) ([]Chunk, error)
	SearchSimilarChunks(ctx context.Context, q SearchQuery) ([]Chunk, error)
}

// SourceChecker 批量核对已发布版本及科室可见性。
type SourceChecker interface {
	CurrentVersions(ctx context.Context, ids []string, deptID int64) (map[string]int, error)
}
