package entity

import (
	"time"

	"health-edu-rag/internal/shared/constants"
)

// RAGConfig 对应 rag_configs 表（单例，id 固定为 1）。
type RAGConfig struct {
	ID                    int64
	ChunkSize             int
	ChunkOverlap          int
	GenerationTokenBudget int
	MaxChunks             int
	TopK                  int
	SimilarityThreshold   float64
	RerankEnabled         bool
	RerankThreshold       float64
	UpdatedAt             time.Time
}

// RAG 参数范围（REQ-CONFIG-007）。chunk_size/top_k 范围与 SQL CHECK 一致或更严。
const (
	ChunkSizeMin           = 200
	ChunkSizeMax           = 2000
	ChunkOverlapMin        = 0
	ChunkOverlapMax        = 500
	MaxChunksMin           = 1
	MaxChunksMax           = 50
	TopKMin                = 1
	TopKMax                = 50
	SimilarityThresholdMin = 0.0
	SimilarityThresholdMax = 1.0
	RerankThresholdMin     = 0.0
	RerankThresholdMax     = 1.0
)

// RAG 配置默认值（与 SQL DEFAULT 对齐）。
const (
	DefaultChunkSize    = 500
	DefaultChunkOverlap = 50
	DefaultMaxChunks    = 10
	DefaultTopK         = 5
	// 0.5：bge-m3 下「短问句 ↔ 长文章切片」的相关命中实测约 0.68，0.75 会把相关切片全部裁掉
	// 导致「有知识也答不出」（e2e 实测），故默认下调至 0.5 留出余量。
	DefaultSimilarityThreshold = 0.5
	DefaultRerankThreshold     = 0.5
	// RecommendedSimilarityThresholdMax 推荐阈值上限：bge-m3 相关命中实测约 0.68，
	// 超过此值极易把相关切片裁掉（"有知识也答不出"）。仅用于启动/加载告警，不阻断配置。
	RecommendedSimilarityThresholdMax = 0.6
)

// DefaultRAGConfig 是 RAG 配置缺失时的默认值（与 SQL DEFAULT 对齐）。
var DefaultRAGConfig = RAGConfig{
	ID:                    1,
	ChunkSize:             DefaultChunkSize,
	ChunkOverlap:          DefaultChunkOverlap,
	GenerationTokenBudget: constants.DefaultGenerationTokenBudget,
	MaxChunks:             DefaultMaxChunks,
	TopK:                  DefaultTopK,
	SimilarityThreshold:   DefaultSimilarityThreshold,
	RerankEnabled:         false,
	RerankThreshold:       DefaultRerankThreshold,
}
