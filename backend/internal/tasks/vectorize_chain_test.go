package tasks

import (
	"context"
	"strconv"
	"strings"
	"testing"

	"health-edu-rag/internal/domain/wiki/entity"
	"health-edu-rag/internal/domain/wiki/repository"
	wikiservice "health-edu-rag/internal/domain/wiki/service"
	"health-edu-rag/internal/shared/constants"
	"health-edu-rag/internal/shared/contenthash"
)

// ============================================================================
// 链条测试：ArticleService.Update → Enqueue → VectorizeHandler → 写新切片
// 验证已发布文章内容变更后的完整链路（跨 service/adapter 两层）：
//
//	Phase 1: Update 检测 content_hash 变化 → 事务内 DeactivateByArticle → 事务后 Enqueue
//	Phase 2: VectorizeHandler 消费任务 → 读 RAG 配置 → 切片 → embedding → 写新切片
//
// ============================================================================

// chainArticleRepo 实现 wikiservice.ArticleRepoPort；UpdateFields 模拟 DB 更新（应用 content 变更并递增版本）。
type chainArticleRepo struct {
	article *entity.Article
}

func (m *chainArticleRepo) Create(_ context.Context, _ *entity.Article) error { return nil }
func (m *chainArticleRepo) GetByID(_ context.Context, _ int64) (*entity.Article, error) {
	return m.article, nil
}
func (m *chainArticleRepo) GetPublishedByID(_ context.Context, _ int64) (*entity.Article, error) {
	return m.article, nil
}
func (m *chainArticleRepo) ListPublished(_ context.Context, _ repository.ListPublishedFilter, _, _ int) ([]*entity.Article, int64, error) {
	return nil, 0, nil
}
func (m *chainArticleRepo) ListFeatured(_ context.Context, _ *int64, _ int) ([]*entity.Article, error) {
	return nil, nil
}
func (m *chainArticleRepo) SetFeaturedRank(_ context.Context, _ int64, _ int) error { return nil }
func (m *chainArticleRepo) ListFeaturedRanksByDept(_ context.Context, _ int64) ([]entity.FeaturedRankEntry, error) {
	return nil, nil
}
func (m *chainArticleRepo) ListForStaff(_ context.Context, _ repository.ListStaffFilter, _, _ int) ([]*entity.Article, entity.StaffArticleCounts, error) {
	return nil, entity.StaffArticleCounts{}, nil
}
func (m *chainArticleRepo) UpdateFields(_ context.Context, _ int64, fields repository.UpdateFields) (*entity.Article, error) {
	updated := *m.article
	if fields.Content != nil {
		updated.Content = *fields.Content
	}
	if fields.ContentHash != nil {
		updated.ContentHash = *fields.ContentHash
	}
	// 与真实 SQL 一致：内容变更时按行当前状态判定（published → pending + 版本递增，P1）。
	if fields.ReReviewOnContentChange && updated.Status == constants.ArticleStatusPublished {
		updated.Status = constants.ArticleStatusPending
		updated.Version++
	} else if fields.IncrementVersion {
		updated.Version++
	}
	return &updated, nil
}
func (m *chainArticleRepo) UpdateStatus(_ context.Context, _ int64, _, _ string, _ repository.StatusUpdateOpts) error {
	return nil
}
func (m *chainArticleRepo) SoftDelete(_ context.Context, _ int64) error { return nil }

// chainAuditRepo 实现 wikiservice.AuditRepoPort。
type chainAuditRepo struct{ cnt int }

func (m *chainAuditRepo) Create(_ context.Context, _ *entity.ArticleAuditLog) error {
	m.cnt++
	return nil
}

// chainChunkRepo 实现 wikiservice.ChunkRepoPort，记录 DeactivateByArticle 调用。
type chainChunkRepo struct {
	deactivateCall int
	deactivateID   int64
}

func (m *chainChunkRepo) DeactivateByArticle(_ context.Context, articleID int64) (int64, error) {
	m.deactivateCall++
	m.deactivateID = articleID
	return 0, nil
}
func (m *chainChunkRepo) ListActiveByArticle(_ context.Context, _ int64) ([]*entity.ArticleChunk, error) {
	return nil, nil
}

// chainTxRunner 实现 wikiservice.TxRunner，直接同步执行 fn（不开真实事务）。
type chainTxRunner struct{ called bool }

func (m *chainTxRunner) WithTx(_ context.Context, fn func(ctx context.Context) error) error {
	m.called = true
	return fn(context.Background())
}

// chainEnqueuer 实现 wikiservice.VectorizeEnqueuer，捕获入队的 articleID。
type chainEnqueuer struct {
	enqueuedIDs []int64
}

func (m *chainEnqueuer) Enqueue(_ context.Context, articleID int64) error {
	m.enqueuedIDs = append(m.enqueuedIDs, articleID)
	return nil
}

func TestChain_UpdateFlow(t *testing.T) {
	deptID := int64(10)
	oldContent := "旧内容"
	newContent := strings.Repeat("新", 700) // 700 rune，chunk_size=300/overlap=30 → 3 chunks

	article := &entity.Article{
		ID:           42,
		Status:       constants.ArticleStatusPublished,
		Content:      oldContent,
		ContentHash:  contenthash.SHA256(oldContent),
		Version:      1,
		AuthorID:     1,
		DepartmentID: &deptID,
	}

	// ---- Phase 1: ArticleService.Update ----
	repo := &chainArticleRepo{article: article}
	audit := &chainAuditRepo{}
	svcChunks := &chainChunkRepo{}
	tx := &chainTxRunner{}
	enqueuer := &chainEnqueuer{}

	svc := wikiservice.NewArticleService(repo, audit, svcChunks, tx, enqueuer, nil, nil)

	_, err := svc.Update(context.Background(), wikiservice.UpdateInput{
		ArticleID: 42,
		Content:   &newContent,
		Actor:     wikiservice.Actor{UserID: 1, Role: constants.RoleDoctor, DeptID: 10},
	})
	if err != nil {
		t.Fatalf("Phase1 Update 失败: %v", err)
	}

	if !tx.called {
		t.Error("期望 WithTx 被调用")
	}
	// P1：已发布文章内容变更 → 回到待审核。审核通过前继续服务上一次审核通过的切片：
	// 不得失效旧切片、不得重新向量化（否则未审核内容会进入患者可见的知识库）。
	if svcChunks.deactivateCall != 0 {
		t.Errorf("重新审核期间不得失效原切片，实际调用 %d 次", svcChunks.deactivateCall)
	}
	if len(enqueuer.enqueuedIDs) != 0 {
		t.Errorf("重新审核期间不得入队向量化，实际 %v", enqueuer.enqueuedIDs)
	}
	if audit.cnt != 1 {
		t.Errorf("期望审计写入 1 条，实际 %d", audit.cnt)
	}

	// ---- Phase 2: VectorizeHandler 消费任务 ----
	updatedArticle := &entity.Article{
		ID:      42,
		Status:  constants.ArticleStatusPublished,
		Content: newContent,
		Version: 2,
	}

	const chunkSize, chunkOverlap = 300, 30
	wantChunks := chunkContent(newContent, chunkSize, chunkOverlap)
	if len(wantChunks) != 3 {
		t.Fatalf("前置校验：期望 3 chunks（700rune/size=300/overlap=30），实际 %d", len(wantChunks))
	}

	vecs := make([][]float32, len(wantChunks))
	for i := range vecs {
		vecs[i] = []float32{float32(i) * 0.1}
	}

	fetcher := &mockArticleFetcher{article: updatedArticle}
	embed := &mockEmbedder{vectors: vecs}
	handlerChunks := &mockChunkWriter{}
	cfgProv := &mockConfigProvider{cfg: &wikiservice.RAGSearchConfig{
		ChunkSize:    chunkSize,
		ChunkOverlap: chunkOverlap,
	}}

	h := &VectorizeHandler{articles: fetcher, chunks: handlerChunks, embed: embed, cfg: cfgProv}

	// Phase 1 不入队（内容变更回到待审核）。此处手动入队以单独验证 Worker 消费链路
	// （真实路径下由管理员审核通过 Approve 入队）。
	if err := enqueuer.Enqueue(context.Background(), 42); err != nil {
		t.Fatalf("Phase2 入队失败: %v", err)
	}
	task := makeTask(strconv.FormatInt(enqueuer.enqueuedIDs[0], 10))
	if err := h.HandleVectorize(context.Background(), task); err != nil {
		t.Fatalf("Phase2 HandleVectorize 失败: %v", err)
	}

	if handlerChunks.deactivateCall != 1 {
		t.Errorf("期望 VectorizeHandler DeactivateByArticle 调用 1 次（幂等失效），实际 %d", handlerChunks.deactivateCall)
	}
	if len(handlerChunks.createdChunks) != len(wantChunks) {
		t.Fatalf("期望写入 %d 个新切片，实际 %d", len(wantChunks), len(handlerChunks.createdChunks))
	}
	for i, c := range handlerChunks.createdChunks {
		if c.ArticleID != 42 {
			t.Errorf("chunk[%d].ArticleID = %d，期望 42", i, c.ArticleID)
		}
		if c.Content != wantChunks[i] {
			t.Errorf("chunk[%d].Content 不匹配（长度 %d vs %d）", i, len([]rune(c.Content)), len([]rune(wantChunks[i])))
		}
		if c.Version != 2 {
			t.Errorf("chunk[%d].Version = %d，期望 2（版本递增）", i, c.Version)
		}
		if !c.IsActive {
			t.Errorf("chunk[%d].IsActive = false，期望 true", i)
		}
	}
}
