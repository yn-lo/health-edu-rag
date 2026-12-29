// SearchService 单元测试（REQ-WIKI-012/013/014 纯向量检索）。
// 覆盖 filterBySimilarity / applyRerank 纯函数，以及
// SearchSimilarChunks 端到端流程（mock ChunkSearcher / Embedder / Reranker / RAGConfigProvider）。
package service

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"health-edu-rag/internal/domain/wiki/entity"
	"health-edu-rag/internal/domain/wiki/repository"
	"health-edu-rag/internal/platform/llm"
	"health-edu-rag/internal/shared/rag"
)

// ============================================================================
// 测试辅助：mock 实现
// ============================================================================

// mockChunkSearcher 模拟 ChunkSearcher，按预设返回向量命中或错误。
type mockChunkSearcher struct {
	adjacent []repository.ChunkSearchHit
	vecHits  []repository.ChunkSearchHit
	vecErr   error
	// 记录调用参数用于断言
	lastVecTopK      int
	lastVecDepts     []int64
	lastVecThreshold float64
	lastVecModel     string
}

func (m *mockChunkSearcher) SummaryByTitle(context.Context, int64, string) ([]repository.ChunkSearchHit, error) {
	return nil, nil
}

func (m *mockChunkSearcher) CurrentVersions(context.Context, []string, int64) (map[string]int, error) {
	panic("unexpected source check")
}
func (m *mockChunkSearcher) SearchByVector(
	_ context.Context, _ []float32, topK int, deptIDs []int64,
	similarityThreshold float64, embeddingModel string,
) ([]repository.ChunkSearchHit, error) {
	m.lastVecTopK = topK
	m.lastVecDepts = deptsCopy(deptIDs)
	m.lastVecThreshold = similarityThreshold
	m.lastVecModel = embeddingModel
	if m.vecErr != nil {
		return nil, m.vecErr
	}
	return m.vecHits, nil
}

// deptsCopy 复制 dept 切片，避免断言受调用方后续改动影响。
func deptsCopy(in []int64) []int64 {
	if in == nil {
		return nil
	}
	out := make([]int64, len(in))
	copy(out, in)
	return out
}

// mockEmbedder 模拟 llm.Embedder。
type mockEmbedder struct {
	vectors [][]float32
	err     error
	called  bool
}

func (m *mockEmbedder) Embed(_ context.Context, _ []string) ([][]float32, error) {
	m.called = true
	if m.err != nil {
		return nil, m.err
	}
	return m.vectors, nil
}

// mockReranker 模拟 llm.Reranker。
type mockReranker struct {
	results  []llm.RerankResult
	err      error
	called   bool
	lastTopK int
}

func (m *mockReranker) Rerank(_ context.Context, _ string, _ []string, topK int) ([]llm.RerankResult, error) {
	m.called = true
	m.lastTopK = topK
	if m.err != nil {
		return nil, m.err
	}
	return m.results, nil
}

// mockConfigProvider 模拟 RAGConfigProvider。
type mockConfigProvider struct {
	cfg *RAGSearchConfig
	err error
}

func (m *mockConfigProvider) GetRAGConfig(_ context.Context) (*RAGSearchConfig, error) {
	if m.err != nil {
		return nil, m.err
	}
	return m.cfg, nil
}

// makeHit 构造一个 ChunkSearchHit（仅必要字段）。
// 每条命中默认来自不同文章（ArticleID=id），使既有用例不触发多样性筛选。
// ChunkSearchHit 嵌入了 entity.ArticleChunk，需通过具名初始化设置其嵌入字段。
func makeHit(id int64, score float64, content, title string) repository.ChunkSearchHit {
	return repository.ChunkSearchHit{
		ArticleChunk: entity.ArticleChunk{
			ID:        id,
			ArticleID: id,
			Content:   content,
		},
		ArticleTitle: title,
		Score:        score,
	}
}

// makeArticleHit 构造指定文章与切片序号的命中（用于多样性筛选测试）。
func makeArticleHit(id, articleID int64, chunkIndex int, score float64) repository.ChunkSearchHit {
	return repository.ChunkSearchHit{
		ArticleChunk: entity.ArticleChunk{
			ID:         id,
			ArticleID:  articleID,
			ChunkIndex: chunkIndex,
			Content:    fmt.Sprintf("article-%d-chunk-%d", articleID, chunkIndex),
		},
		ArticleTitle: fmt.Sprintf("t%d", articleID),
		Score:        score,
	}
}

// ============================================================================
// filterBySimilarity：阈值过滤
// ============================================================================

func TestFilterBySimilarity(t *testing.T) {
	t.Run("Score大于等于threshold_保留", func(t *testing.T) {
		hits := []repository.ChunkSearchHit{
			makeHit(1, 0.75, "c1", "t1"), // 等于阈值
			makeHit(2, 0.9, "c2", "t2"),  // 大于阈值
		}
		got := filterBySimilarity(hits, 0.75)
		if len(got) != 2 {
			t.Errorf("期望 2 条（≥阈值 保留），实际 %d", len(got))
		}
	})

	t.Run("Score小于threshold_过滤", func(t *testing.T) {
		hits := []repository.ChunkSearchHit{
			makeHit(1, 0.74, "c1", "t1"), // <0.75 -> 过滤
			makeHit(2, 0.5, "c2", "t2"),  // <0.75 -> 过滤
			makeHit(3, 0.75, "c3", "t3"), // 等于阈值 -> 保留
		}
		got := filterBySimilarity(hits, 0.75)
		if len(got) != 1 {
			t.Errorf("期望 1 条（仅 >=0.75），实际 %d", len(got))
		}
		if got[0].ID != 3 {
			t.Errorf("期望保留 id=3，实际 %d", got[0].ID)
		}
	})

	t.Run("空输入_空输出", func(t *testing.T) {
		got := filterBySimilarity(nil, 0.75)
		if len(got) != 0 {
			t.Errorf("期望空切片，实际 %d", len(got))
		}
	})
}

// ============================================================================
// dedupHits：重复切片去重
// ============================================================================

func TestDedupHits(t *testing.T) {
	t.Run("相同正文_仅保留分数最高（首次出现）", func(t *testing.T) {
		// 调用方已按相似度降序排序，去重后应保留首位（分数最高）的一条。
		hits := []repository.ChunkSearchHit{
			makeHit(1, 0.9, "重复正文", "t1"),
			makeHit(2, 0.8, "重复正文", "t2"),
			makeHit(3, 0.7, "另一段", "t3"),
		}
		hits[1].ArticleID = hits[0].ArticleID
		got := dedupHits(hits)
		if len(got) != 2 {
			t.Fatalf("期望去重后 2 条，实际 %d", len(got))
		}
		if got[0].ID != 1 {
			t.Errorf("期望保留首次（分数最高）的 id=1，实际 %d", got[0].ID)
		}
	})

	t.Run("相同content_hash_去重", func(t *testing.T) {
		a := makeHit(1, 0.9, "正文A", "t1")
		a.ContentHash = "hash-x"
		b := makeHit(2, 0.8, "正文B", "t2") // 正文不同但 hash 相同
		b.ContentHash = "hash-x"
		b.ArticleID = a.ArticleID
		got := dedupHits([]repository.ChunkSearchHit{a, b})
		if len(got) != 1 {
			t.Fatalf("期望按 content_hash 去重为 1 条，实际 %d", len(got))
		}
	})

	t.Run("空正文_不去重", func(t *testing.T) {
		got := dedupHits([]repository.ChunkSearchHit{
			makeHit(1, 0.9, "", "t1"),
			makeHit(2, 0.8, "  ", "t2"),
		})
		if len(got) != 2 {
			t.Errorf("空正文不应被当作重复，期望 2 条，实际 %d", len(got))
		}
	})
}

// ============================================================================
// diversifyHits：多样性筛选（同文章限流 + 相邻切片二选一 + 不足补齐）
// ============================================================================

func TestDiversifyHits(t *testing.T) {
	ids := func(hits []repository.ChunkSearchHit) []int64 {
		out := make([]int64, len(hits))
		for i, h := range hits {
			out[i] = h.ID
		}
		return out
	}

	t.Run("同文章3条只保留2条", func(t *testing.T) {
		hits := []repository.ChunkSearchHit{
			makeArticleHit(1, 10, 0, 0.95),
			makeArticleHit(2, 10, 1, 0.90),
			makeArticleHit(3, 10, 2, 0.85),
			makeArticleHit(4, 20, 0, 0.80),
			makeArticleHit(5, 30, 0, 0.75),
		}
		got, skipped := diversifyHits(hits, 4)
		if len(got) != 4 {
			t.Fatalf("期望 4 条（topK 已满，不补齐），实际 %d 条 %v", len(got), ids(got))
		}
		if skipped != 1 {
			t.Errorf("期望跳过 1 条，实际 %d", skipped)
		}
		perArticle := map[int64]int{}
		for _, h := range got {
			perArticle[h.ArticleID]++
		}
		if perArticle[10] != maxHitsPerArticle {
			t.Errorf("文章 10 应保留 %d 条，实际 %d", maxHitsPerArticle, perArticle[10])
		}
	})

	t.Run("相邻切片只保留分数更高的一条", func(t *testing.T) {
		// 输入已按分数降序：A0(0.9) 保留，A1(0.8) 相邻被跳过；B0、B1 同理。
		hits := []repository.ChunkSearchHit{
			makeArticleHit(1, 10, 0, 0.9),
			makeArticleHit(2, 10, 1, 0.8),
			makeArticleHit(3, 20, 0, 0.7),
			makeArticleHit(4, 20, 1, 0.6),
		}
		got, skipped := diversifyHits(hits, 2)
		if skipped != 2 {
			t.Errorf("期望跳过 2 条相邻切片，实际 %d", skipped)
		}
		if len(got) != 2 || got[0].ID != 1 || got[1].ID != 3 {
			t.Errorf("期望保留 id=1,3（各文章分数更高者），实际 %v", ids(got))
		}
	})

	t.Run("候选不足topK时从被跳过候选补齐", func(t *testing.T) {
		hits := []repository.ChunkSearchHit{
			makeArticleHit(1, 10, 0, 0.9),
			makeArticleHit(2, 10, 1, 0.8),
			makeArticleHit(3, 10, 2, 0.7),
		}
		got, skipped := diversifyHits(hits, 5)
		if len(got) != 3 {
			t.Fatalf("期望 3 条（保留 2 + 补齐 1），实际 %d 条 %v", len(got), ids(got))
		}
		if skipped != 1 {
			t.Errorf("期望跳过 1 条，实际 %d", skipped)
		}
		if got[2].ID != 2 {
			t.Errorf("补齐应按原排序追加被跳过的 id=2，实际 %d", got[2].ID)
		}
	})

	t.Run("空输入_空输出", func(t *testing.T) {
		got, skipped := diversifyHits(nil, 5)
		if len(got) != 0 || skipped != 0 {
			t.Errorf("期望空结果，实际 %d 条 skipped=%d", len(got), skipped)
		}
	})
}

// ============================================================================
// applyRerank：调用 LLM Rerank 重排
// ============================================================================

// makeHits 构造测试用 3 条命中。
func makeHits() []repository.ChunkSearchHit {
	return []repository.ChunkSearchHit{
		makeHit(1, 0.9, "doc1", "t1"),
		makeHit(2, 0.8, "doc2", "t2"),
		makeHit(3, 0.7, "doc3", "t3"),
	}
}

func TestApplyRerank(t *testing.T) {
	t.Run("Rerank返回正常结果_按其顺序重排", func(t *testing.T) {
		svc := &SearchService{rerank: &mockReranker{results: []llm.RerankResult{
			{Index: 2, Score: 0.95},
			{Index: 0, Score: 0.85},
			{Index: 1, Score: 0.75},
		}}}
		hits := makeHits()
		got, err := svc.applyRerank(context.Background(), "query", hits, 3, 0.0)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 3 {
			t.Fatalf("期望 3 条，实际 %d", len(got))
		}
		// 期望顺序：hits[2], hits[0], hits[1]
		if got[0].ID != 3 || got[1].ID != 1 || got[2].ID != 2 {
			t.Errorf("重排顺序错误: got IDs %d,%d,%d; want 3,1,2",
				got[0].ID, got[1].ID, got[2].ID)
		}
	})

	t.Run("Rerank返回error_停止", func(t *testing.T) {
		svc := &SearchService{rerank: &mockReranker{err: errors.New("llm unavailable")}}
		hits := makeHits()
		got, err := svc.applyRerank(context.Background(), "query", hits, 3, 0.0)
		if err == nil || len(got) > 0 {
			t.Fatalf("expected failure, got %v, %v", got, err)
		}
	})

	t.Run("Rerank返回空结果_停止", func(t *testing.T) {
		svc := &SearchService{rerank: &mockReranker{results: []llm.RerankResult{}}}
		hits := makeHits()
		got, err := svc.applyRerank(context.Background(), "query", hits, 3, 0.0)
		if err == nil || len(got) > 0 {
			t.Fatalf("expected failure, got %v, %v", got, err)
		}
	})

	t.Run("Index越界_停止", func(t *testing.T) {
		// 输入 results 含 Index=-1, 100, 0 → 仅 0 有效
		svc := &SearchService{rerank: &mockReranker{results: []llm.RerankResult{
			{Index: -1, Score: 0.9},
			{Index: 100, Score: 0.8},
			{Index: 0, Score: 0.7},
		}}}
		hits := makeHits()
		got, err := svc.applyRerank(context.Background(), "query", hits, 3, 0.0)
		if err == nil || len(got) > 0 {
			t.Fatalf("expected failure, got %v, %v", got, err)
		}
	})

	t.Run("空输入_空输出", func(t *testing.T) {
		svc := &SearchService{rerank: &mockReranker{results: []llm.RerankResult{{Index: 0, Score: 0.9}}}}
		got, err := svc.applyRerank(context.Background(), "query", nil, 3, 0.0)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 0 {
			t.Errorf("期望空切片，实际 %d", len(got))
		}
	})

	t.Run("RerankThreshold过滤低分结果", func(t *testing.T) {
		// threshold=0.6，应过滤掉 Score<0.6 的结果
		svc := &SearchService{rerank: &mockReranker{results: []llm.RerankResult{
			{Index: 0, Score: 0.9}, // 保留
			{Index: 1, Score: 0.5}, // 过滤（<0.6）
			{Index: 2, Score: 0.7}, // 保留
		}}}
		hits := makeHits()
		got, err := svc.applyRerank(context.Background(), "query", hits, 3, 0.6)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 2 {
			t.Fatalf("期望 2 条（过滤 Score<0.6），实际 %d", len(got))
		}
		// 期望顺序：hits[0] (Score=0.9), hits[2] (Score=0.7)
		if got[0].ID != 1 || got[1].ID != 3 {
			t.Errorf("期望 IDs 1,3，实际 %d,%d", got[0].ID, got[1].ID)
		}
	})

	t.Run("全部低于重排阈值_返回空而不保留第一条", func(t *testing.T) {
		// 重排器认为全部候选证据不足时，必须真正退出生成（返回空），
		// 不得回退保留向量排序第一条——那等于"证据不足仍继续作答"。
		svc := &SearchService{rerank: &mockReranker{results: []llm.RerankResult{
			{Index: 0, Score: 0.3},
			{Index: 1, Score: 0.2},
		}}}
		got, err := svc.applyRerank(context.Background(), "query", makeHits()[:2], 3, 0.6)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 0 {
			t.Fatalf("期望空结果（证据不足应退出生成），实际 %d 条", len(got))
		}
	})
}

// ============================================================================
// SearchSimilarChunks：Rerank 必须在截断之前（先重排全部候选，再取最终 topK）
// ============================================================================

// TestSearchSimilarChunks_RerankBeforeTruncation 多召回的候选必须有机会被 Rerank 选中。
// 修复前先按相似度截断到 topK 再重排，使 topK 之外的候选永远无法进入最终结果。
func TestSearchSimilarChunks_RerankBeforeTruncation(t *testing.T) {
	chunks := &mockChunkSearcher{
		vecHits: []repository.ChunkSearchHit{
			makeHit(1, 0.95, "doc1", "t1"),
			makeHit(2, 0.90, "doc2", "t2"),
			makeHit(3, 0.85, "doc3", "t3"),
			makeHit(4, 0.80, "doc4", "t4"),
		},
	}
	// Rerank 判定最后一名（Index=3，相似度最低）最相关
	rerank := &mockReranker{results: []llm.RerankResult{
		{Index: 3, Score: 0.99},
		{Index: 0, Score: 0.90},
	}}
	cfgProv := &mockConfigProvider{cfg: &RAGSearchConfig{
		TopK:                2,
		SimilarityThreshold: 0.6,
		RerankEnabled:       true,
	}}
	svc := NewSearchService(chunks, &mockEmbedder{vectors: [][]float32{{0.1, 0.2}}}, rerank, cfgProv)

	got, err := svc.SearchSimilarChunks(context.Background(), rag.SearchQuery{Query: "q"})
	if err != nil {
		t.Fatalf("期望 nil error，实际 %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("期望最终 2 条（topK 截断），实际 %d", len(got))
	}
	if got[0].ChunkID != "4" {
		t.Errorf("topK 之外的候选应有机会被 Rerank 选中：got[0]=%s, want 4", got[0].ChunkID)
	}
	if !rerank.called {
		t.Fatal("前置条件：Rerank 应被调用")
	}
	if rerank.lastTopK != 2 {
		t.Errorf("Rerank topK = %d, want 2", rerank.lastTopK)
	}
}

// ============================================================================
// toRAGChunks：ChunkSearchHit -> rag.Chunk，验证 Score/VecScore 填充
// ============================================================================

func TestToRAGChunks(t *testing.T) {
	t.Run("Score与VecScore均为向量相似度", func(t *testing.T) {
		hits := []repository.ChunkSearchHit{
			makeHit(1, 0.9, "c1", "t1"),
			makeHit(2, 0.8, "c2", "t2"),
		}
		got := toRAGChunks(hits)
		if len(got) != 2 {
			t.Fatalf("期望 2 条，实际 %d", len(got))
		}
		if got[0].Score != 0.9 || got[0].VecScore != 0.9 {
			t.Errorf("got[0].Score=%v VecScore=%v, want 0.9 / 0.9", got[0].Score, got[0].VecScore)
		}
		if got[1].Score != 0.8 || got[1].VecScore != 0.8 {
			t.Errorf("got[1].Score=%v VecScore=%v, want 0.8 / 0.8", got[1].Score, got[1].VecScore)
		}
	})

	t.Run("空输入_空输出", func(t *testing.T) {
		got := toRAGChunks(nil)
		if len(got) != 0 {
			t.Errorf("期望空切片，实际 %d", len(got))
		}
	})

	t.Run("Content为命中切片内容_非全文", func(t *testing.T) {
		// P1：返回内容必须是命中切片本身（与向量一一对应），不能是全文；
		// 否则全文重复占用上下文，长文章尾部的有效证据会被挤掉。
		chunkContent := "高血压患者应低盐饮食，每日食盐不超过5克。"
		hits := []repository.ChunkSearchHit{
			{
				ArticleChunk: entity.ArticleChunk{ID: 7, ArticleID: 42, Content: chunkContent},
				ArticleTitle: "高血压宣教",
				ContentRisk:  "normal",
				Score:        0.9,
			},
		}
		got := toRAGChunks(hits)
		if len(got) != 1 {
			t.Fatalf("期望 1 条，实际 %d", len(got))
		}
		if got[0].Content != chunkContent {
			t.Errorf("Content = %q, want 命中切片内容 %q", got[0].Content, chunkContent)
		}
	})
}

// ============================================================================
// SearchSimilarChunks：端到端流程（纯向量）
// ============================================================================

func TestSearchSimilarChunks(t *testing.T) {
	t.Run("chunks为nil_返回空切片不报错", func(t *testing.T) {
		svc := NewSearchService(nil,
			&mockEmbedder{vectors: [][]float32{{0.1}}},
			&mockReranker{},
			&mockConfigProvider{cfg: &RAGSearchConfig{TopK: 5}})
		got, err := svc.SearchSimilarChunks(context.Background(), rag.SearchQuery{Query: "q"})
		if err != nil {
			t.Errorf("期望 nil error，实际 %v", err)
		}
		if got == nil {
			t.Fatal("期望非 nil 切片")
		}
		if len(got) != 0 {
			t.Errorf("期望空切片，实际 %d", len(got))
		}
	})

	t.Run("embed为nil_返回空切片不报错", func(t *testing.T) {
		svc := NewSearchService(&mockChunkSearcher{}, nil, nil,
			&mockConfigProvider{cfg: &RAGSearchConfig{TopK: 5}})
		got, _ := svc.SearchSimilarChunks(context.Background(), rag.SearchQuery{Query: "q"})
		if len(got) != 0 {
			t.Errorf("期望空切片，实际 %d", len(got))
		}
	})

	t.Run("cfgProv为nil_返回空切片不报错", func(t *testing.T) {
		svc := NewSearchService(&mockChunkSearcher{},
			&mockEmbedder{vectors: [][]float32{{0.1}}},
			nil, nil)
		got, _ := svc.SearchSimilarChunks(context.Background(), rag.SearchQuery{Query: "q"})
		if len(got) != 0 {
			t.Errorf("期望空切片，实际 %d", len(got))
		}
	})

	t.Run("正常路径_阈值过滤与topK截断", func(t *testing.T) {
		// vec 提供 4 条命中（score 递减混杂），topK=3 → 过滤后截断为 3 且按相似度降序
		chunks := &mockChunkSearcher{
			vecHits: []repository.ChunkSearchHit{
				makeHit(1, 0.95, "c1", "t1"),
				makeHit(2, 0.80, "c2", "t2"),
				makeHit(3, 0.85, "c3", "t3"),
				makeHit(4, 0.76, "c4", "t4"),
			},
		}
		embed := &mockEmbedder{vectors: [][]float32{{0.1, 0.2, 0.3}}}
		cfgProv := &mockConfigProvider{cfg: &RAGSearchConfig{
			TopK:                3,
			SimilarityThreshold: 0.75,
			RerankEnabled:       false,
		}}
		svc := NewSearchService(chunks, embed, nil, cfgProv)

		got, err := svc.SearchSimilarChunks(context.Background(), rag.SearchQuery{Query: "q"})
		if err != nil {
			t.Fatalf("期望 nil error，实际 %v", err)
		}
		if len(got) != 3 {
			t.Fatalf("期望 3 条（topK 截断），实际 %d", len(got))
		}
		// 期望顺序按相似度降序：id=1(0.95), id=3(0.85), id=2(0.80)
		if got[0].ChunkID != "1" || got[1].ChunkID != "3" || got[2].ChunkID != "2" {
			t.Errorf("排序顺序错误: IDs %s,%s,%s; want 1,3,2",
				got[0].ChunkID, got[1].ChunkID, got[2].ChunkID)
		}
		if !embed.called {
			t.Error("期望 embed 被调用")
		}
		if chunks.lastVecTopK != 6 {
			t.Errorf("期望 vec candidateK=6（topK*2），实际 %d", chunks.lastVecTopK)
		}
	})

	t.Run("同文章相邻切片_多样性筛选生效", func(t *testing.T) {
		// 候选 4 条：文章 10 的 chunk0/1/2 与文章 20 的 chunk0。
		// 期望剔除文章 10 的相邻 chunk1，最终 3 条由其他候选填满 topK，不触发补齐。
		chunks := &mockChunkSearcher{
			vecHits: []repository.ChunkSearchHit{
				makeArticleHit(1, 10, 0, 0.95),
				makeArticleHit(2, 10, 1, 0.90),
				makeArticleHit(3, 10, 2, 0.85),
				makeArticleHit(4, 20, 0, 0.80),
			},
		}
		embed := &mockEmbedder{vectors: [][]float32{{0.1}}}
		cfgProv := &mockConfigProvider{cfg: &RAGSearchConfig{
			TopK:                3,
			SimilarityThreshold: 0.75,
			RerankEnabled:       false,
		}}
		svc := NewSearchService(chunks, embed, nil, cfgProv)

		got, err := svc.SearchSimilarChunks(context.Background(), rag.SearchQuery{Query: "q"})
		if err != nil {
			t.Fatalf("期望 nil error，实际 %v", err)
		}
		if len(got) != 3 {
			t.Fatalf("期望 3 条（topK），实际 %d 条", len(got))
		}
		if got[0].ChunkID != "1" || got[1].ChunkID != "3" || got[2].ChunkID != "4" {
			t.Errorf("期望剔除相邻切片后保留 1,3,4，实际 %s,%s,%s",
				got[0].ChunkID, got[1].ChunkID, got[2].ChunkID)
		}
	})

	t.Run("embed失败_返回error不降级", func(t *testing.T) {
		// embedding 失败时严禁静默降级，必须向上返回 error（宁报 503 也不给虚假否定）。
		chunks := &mockChunkSearcher{vecHits: []repository.ChunkSearchHit{makeHit(1, 0.9, "c1", "t1")}}
		embed := &mockEmbedder{err: errors.New("embed service unavailable")}
		cfgProv := &mockConfigProvider{cfg: &RAGSearchConfig{TopK: 5, RerankEnabled: false}}
		svc := NewSearchService(chunks, embed, nil, cfgProv)

		_, err := svc.SearchSimilarChunks(context.Background(), rag.SearchQuery{Query: "q"})
		if err == nil {
			t.Fatal("期望 non-nil error（embedding 失败严禁降级），实际 nil")
		}
	})

	t.Run("similarity_threshold过滤生效", func(t *testing.T) {
		// vec 提供 3 条命中：0.9（保留）、0.6（<0.75 过滤）、0.74（<0.75 过滤）
		chunks := &mockChunkSearcher{
			vecHits: []repository.ChunkSearchHit{
				makeHit(1, 0.9, "v1", "t1"),
				makeHit(2, 0.6, "v2", "t2"),
				makeHit(3, 0.74, "v3", "t3"),
			},
		}
		embed := &mockEmbedder{vectors: [][]float32{{0.1}}}
		cfgProv := &mockConfigProvider{cfg: &RAGSearchConfig{
			TopK:                5,
			SimilarityThreshold: 0.75,
			RerankEnabled:       false,
		}}
		svc := NewSearchService(chunks, embed, nil, cfgProv)

		got, _ := svc.SearchSimilarChunks(context.Background(), rag.SearchQuery{Query: "q"})
		if len(got) != 1 {
			t.Fatalf("期望 1 条（仅 VecScore=0.9 >= 0.75），实际 %d", len(got))
		}
		if got[0].ChunkID != "1" {
			t.Errorf("期望保留 id=1（VecScore=0.9 >= 0.75），实际 %s", got[0].ChunkID)
		}
	})

	t.Run("配置阈值为0_回退默认阈值仍过滤", func(t *testing.T) {
		// 纯向量单闸：SimilarityThreshold=0（关闭过滤）时回退默认 0.5，低分命中仍被裁剪。
		chunks := &mockChunkSearcher{
			vecHits: []repository.ChunkSearchHit{
				makeHit(1, 0.9, "v1", "t1"),  // >= 0.5 -> 保留
				makeHit(2, 0.4, "v2", "t2"),  // < 0.5 -> 过滤
				makeHit(3, 0.49, "v3", "t3"), // < 0.5 -> 过滤
			},
		}
		embed := &mockEmbedder{vectors: [][]float32{{0.1}}}
		cfgProv := &mockConfigProvider{cfg: &RAGSearchConfig{
			TopK:                5,
			SimilarityThreshold: 0.0, // 关闭过滤
			RerankEnabled:       false,
		}}
		svc := NewSearchService(chunks, embed, nil, cfgProv)

		got, _ := svc.SearchSimilarChunks(context.Background(), rag.SearchQuery{Query: "q"})
		if len(got) != 1 {
			t.Fatalf("期望 1 条（阈值 0 回退默认 0.5），实际 %d", len(got))
		}
		if got[0].ChunkID != "1" {
			t.Errorf("期望保留 id=1，实际 %s", got[0].ChunkID)
		}
		if chunks.lastVecThreshold != 0.5 {
			t.Errorf("期望 SearchByVector 收到回退阈值 0.5，实际 %v", chunks.lastVecThreshold)
		}
	})

	t.Run("RerankEnabled=true_调用reranker", func(t *testing.T) {
		chunks := &mockChunkSearcher{
			vecHits: []repository.ChunkSearchHit{
				makeHit(1, 0.9, "v1", "t1"),
				makeHit(2, 0.8, "v2", "t2"),
			},
		}
		embed := &mockEmbedder{vectors: [][]float32{{0.1}}}
		rerank := &mockReranker{results: []llm.RerankResult{
			{Index: 1, Score: 0.9},
			{Index: 0, Score: 0.8},
		}}
		cfgProv := &mockConfigProvider{cfg: &RAGSearchConfig{
			TopK:                5,
			SimilarityThreshold: 0.75,
			RerankEnabled:       true,
		}}
		svc := NewSearchService(chunks, embed, rerank, cfgProv)

		got, _ := svc.SearchSimilarChunks(context.Background(), rag.SearchQuery{Query: "q"})
		if !rerank.called {
			t.Fatal("期望 rerank 被调用")
		}
		if len(got) != 2 {
			t.Fatalf("期望 2 条，实际 %d", len(got))
		}
	})

	t.Run("无任何命中_返回空切片", func(t *testing.T) {
		chunks := &mockChunkSearcher{}
		embed := &mockEmbedder{vectors: [][]float32{{0.1}}}
		cfgProv := &mockConfigProvider{cfg: &RAGSearchConfig{TopK: 5, RerankEnabled: false}}
		svc := NewSearchService(chunks, embed, nil, cfgProv)

		got, err := svc.SearchSimilarChunks(context.Background(), rag.SearchQuery{Query: "q"})
		if err != nil {
			t.Errorf("期望 nil error，实际 %v", err)
		}
		if got == nil {
			t.Fatal("期望非 nil 切片")
		}
		if len(got) != 0 {
			t.Errorf("期望空切片，实际 %d", len(got))
		}
	})

	t.Run("向量检索失败_向上返回error不伪装成无命中", func(t *testing.T) {
		// 检索故障 ≠ "知识库没有内容"：必须向上返回 error，由 chat 域用系统异常话术提示；
		// 静默降级为空会让患者看到误导性的"暂无相关内容"，真实故障也查不出来。
		chunks := &mockChunkSearcher{vecErr: errors.New("vector search down")}
		embed := &mockEmbedder{vectors: [][]float32{{0.1}}}
		cfgProv := &mockConfigProvider{cfg: &RAGSearchConfig{TopK: 5, RerankEnabled: false}}
		svc := NewSearchService(chunks, embed, nil, cfgProv)

		got, err := svc.SearchSimilarChunks(context.Background(), rag.SearchQuery{Query: "q"})
		if err == nil {
			t.Fatal("期望 non-nil error（检索失败严禁伪装成无命中），实际 nil")
		}
		if len(got) != 0 {
			t.Errorf("期望空结果，实际 %d 条", len(got))
		}
	})

	t.Run("DeptID传入_传递给SearchByVector", func(t *testing.T) {
		chunks := &mockChunkSearcher{}
		embed := &mockEmbedder{vectors: [][]float32{{0.1}}}
		cfgProv := &mockConfigProvider{cfg: &RAGSearchConfig{TopK: 5, RerankEnabled: false}}
		svc := NewSearchService(chunks, embed, nil, cfgProv)

		deptID := int64(42)
		_, _ = svc.SearchSimilarChunks(context.Background(), rag.SearchQuery{Query: "q", DeptID: &deptID})
		if len(chunks.lastVecDepts) != 1 || chunks.lastVecDepts[0] != 42 {
			t.Errorf("期望 depts=[42]，实际 %v", chunks.lastVecDepts)
		}
	})

	t.Run("cfgProv返回error_停止", func(t *testing.T) {

		chunks := &mockChunkSearcher{
			vecHits: []repository.ChunkSearchHit{
				makeHit(1, 0.9, "v1", "t1"), // 0.9 >= 0.5 → 保留
				makeHit(2, 0.3, "v2", "t2"), // 0.3 < 0.5 → 过滤
			},
		}
		embed := &mockEmbedder{vectors: [][]float32{{0.1}}}
		cfgProv := &mockConfigProvider{err: errors.New("config unavailable")}
		svc := NewSearchService(chunks, embed, nil, cfgProv)

		got, err := svc.SearchSimilarChunks(context.Background(), rag.SearchQuery{Query: "q"})
		if err == nil || len(got) > 0 {
			t.Fatalf("expected failure, got %v, %v", got, err)
		}
	})

	t.Run("MaxChunks限制候选上限", func(t *testing.T) {
		// MaxChunks=3 应限制 candidateK，即使 topK*2=10 也只用 3
		chunks := &mockChunkSearcher{
			vecHits: []repository.ChunkSearchHit{
				makeHit(1, 0.9, "v1", "t1"),
				makeHit(2, 0.8, "v2", "t2"),
				makeHit(3, 0.7, "v3", "t3"),
			},
		}
		embed := &mockEmbedder{vectors: [][]float32{{0.1}}}
		cfgProv := &mockConfigProvider{cfg: &RAGSearchConfig{
			TopK:                5,
			SimilarityThreshold: 0.75,
			MaxChunks:           3, // 候选上限
		}}
		svc := NewSearchService(chunks, embed, nil, cfgProv)

		_, _ = svc.SearchSimilarChunks(context.Background(), rag.SearchQuery{Query: "q"})
		// candidateK 应被 MaxChunks 限制为 3，而非 topK*2=10
		if chunks.lastVecTopK != 3 {
			t.Errorf("期望 vec candidateK=3（MaxChunks 限制），实际 %d", chunks.lastVecTopK)
		}
	})

	t.Run("MaxChunks为0_使用topK*2默认", func(t *testing.T) {
		chunks := &mockChunkSearcher{}
		embed := &mockEmbedder{vectors: [][]float32{{0.1}}}
		cfgProv := &mockConfigProvider{cfg: &RAGSearchConfig{
			TopK:                5,
			SimilarityThreshold: 0.75,
			MaxChunks:           0, // 未设置
		}}
		svc := NewSearchService(chunks, embed, nil, cfgProv)

		_, _ = svc.SearchSimilarChunks(context.Background(), rag.SearchQuery{Query: "q"})
		// candidateK 应为 topK*2=10
		if chunks.lastVecTopK != 10 {
			t.Errorf("期望 vec candidateK=10（topK*2），实际 %d", chunks.lastVecTopK)
		}
	})

	t.Run("SimilarityThreshold传递给SearchByVector", func(t *testing.T) {
		// 配置中的 SimilarityThreshold 应原样传递给 SearchByVector 的 SQL 层阈值过滤
		chunks := &mockChunkSearcher{
			vecHits: []repository.ChunkSearchHit{makeHit(1, 0.9, "v1", "t1")},
		}
		embed := &mockEmbedder{vectors: [][]float32{{0.1}}}
		cfgProv := &mockConfigProvider{cfg: &RAGSearchConfig{
			TopK:                5,
			SimilarityThreshold: 0.80,
		}}
		svc := NewSearchService(chunks, embed, nil, cfgProv)

		_, _ = svc.SearchSimilarChunks(context.Background(), rag.SearchQuery{Query: "q"})
		if chunks.lastVecThreshold != 0.80 {
			t.Errorf("期望 SearchByVector 收到 threshold=0.80，实际 %v", chunks.lastVecThreshold)
		}
	})
}

func TestSingleCandidateRequiresRerank(t *testing.T) {
	hit := makeHit(1, 0.95, "测试", "资料")
	svc := SearchService{rerank: &mockReranker{results: []llm.RerankResult{{Index: 0, Score: 0.1}}}}
	got, err := svc.applyFiltersAndRerank(context.Background(), "q", []repository.ChunkSearchHit{hit}, &RAGSearchConfig{RerankEnabled: true, RerankThreshold: 0.5}, 1)
	if err != nil || len(got) > 0 {
		t.Fatalf("low score admitted: %v %v", got, err)
	}
	if len(dedupHits([]repository.ChunkSearchHit{hit, makeHit(2, 0.9, "测试", "其他人群")})) != 2 {
		t.Fatal("lost different article with identical content")
	}
}

func TestSummaryMustNotFallBackToSimilarArticles(t *testing.T) {
	chunks := &mockChunkSearcher{vecErr: errors.New("unexpected vector search")}
	svc := NewSearchService(chunks, &mockEmbedder{}, nil, &mockConfigProvider{})
	dept := int64(1)
	hits, err := svc.SearchSimilarChunks(t.Context(), rag.SearchQuery{
		Query: "相似问题", DeptID: &dept, SummaryTitle: "不存在的文章",
	})
	if err != nil || len(hits) != 0 || chunks.lastVecTopK != 0 {
		t.Fatalf("unexpected summary fallback: %v, %v", hits, err)
	}
}

func (m *mockChunkSearcher) Adjacent(_ context.Context, _ int64, _ []int64) ([]repository.ChunkSearchHit, error) {
	return m.adjacent, m.vecErr
}

func TestExpansionRequiresLiveSeeds(t *testing.T) {
	repo := &mockChunkSearcher{adjacent: []repository.ChunkSearchHit{
		makeArticleHit(3, 1, 2, 0), makeArticleHit(1, 1, 0, 0), makeArticleHit(2, 1, 1, 0),
	}}
	svc := &SearchService{chunks: repo}
	seeds := []rag.Chunk{{ArticleID: "1", SourceIDs: []int64{2}, Score: 0.91}}
	hits, err := svc.adjacent(t.Context(), 1, seeds)
	if err != nil || len(hits) != 3 || hits[0].Index != 2 || hits[0].Score != seeds[0].Score {
		t.Fatalf("invalid expansion %+v %v", hits, err)
	}
	repo.adjacent = repo.adjacent[:2]
	if _, err := svc.adjacent(t.Context(), 1, seeds); err == nil {
		t.Fatal("stale anchor accepted")
	}
}
