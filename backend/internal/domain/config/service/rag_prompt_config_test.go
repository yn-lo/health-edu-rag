package service

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"health-edu-rag/internal/domain/config/entity"
	"health-edu-rag/internal/domain/config/repository"
	"health-edu-rag/internal/shared/constants"
	"health-edu-rag/internal/shared/pagination"
)

// ============================================================================
// Mock: RAGConfigPort
// ============================================================================

type mockRAGConfigRepo struct {
	mu        sync.Mutex
	config    *entity.RAGConfig
	getErr    error
	upsertErr error
}

func newMockRAGConfigRepo() *mockRAGConfigRepo {
	return &mockRAGConfigRepo{}
}

func (m *mockRAGConfigRepo) Get(ctx context.Context) (*entity.RAGConfig, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.getErr != nil {
		return nil, m.getErr
	}
	if m.config == nil {
		return nil, repository.ErrNotFound
	}
	return m.config, nil
}

func (m *mockRAGConfigRepo) Upsert(ctx context.Context, c *entity.RAGConfig) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.upsertErr != nil {
		return m.upsertErr
	}
	c.UpdatedAt = time.Now()
	m.config = c
	return nil
}

// ============================================================================
// Mock: PromptTemplatePort
// ============================================================================

type mockPromptTemplateRepo struct {
	mu        sync.Mutex
	items     map[int64]*entity.PromptTemplate
	nextID    int64
	listErr   error
	createErr error
	deleteErr error
	// updateResult is returned by UpdateContentAndActive; if nil, ErrNotFound is returned.
	updateResult *entity.PromptTemplate
	updateErr    error
}

func newMockPromptTemplateRepo() *mockPromptTemplateRepo {
	return &mockPromptTemplateRepo{
		items:  make(map[int64]*entity.PromptTemplate),
		nextID: 1,
	}
}

func (m *mockPromptTemplateRepo) List(ctx context.Context, promptType string, isActive *bool, p pagination.Params) ([]*entity.PromptTemplate, int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.listErr != nil {
		return nil, 0, m.listErr
	}
	result := make([]*entity.PromptTemplate, 0, len(m.items))
	for _, t := range m.items {
		if promptType != "" && t.Type != promptType {
			continue
		}
		if isActive != nil && t.IsActive != *isActive {
			continue
		}
		result = append(result, t)
	}
	return result, int64(len(result)), nil
}

func (m *mockPromptTemplateRepo) GetActive(ctx context.Context, promptType string) (*entity.PromptTemplate, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.listErr != nil {
		return nil, m.listErr
	}
	var hit *entity.PromptTemplate
	for _, t := range m.items {
		if t.Type != promptType || !t.IsActive {
			continue
		}
		if hit == nil || t.Version > hit.Version {
			hit = t
		}
	}
	return hit, nil
}

func (m *mockPromptTemplateRepo) Create(ctx context.Context, t *entity.PromptTemplate) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.createErr != nil {
		return m.createErr
	}
	t.ID = m.nextID
	m.nextID++
	t.CreatedAt = time.Now()
	t.UpdatedAt = time.Now()
	m.items[t.ID] = t
	return nil
}

func (m *mockPromptTemplateRepo) UpdateContentAndActive(ctx context.Context, id int64, content *string, isActive *bool) (*entity.PromptTemplate, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.updateErr != nil {
		return nil, m.updateErr
	}
	if m.updateResult != nil {
		return m.updateResult, nil
	}
	t, ok := m.items[id]
	if !ok {
		return nil, repository.ErrNotFound
	}
	if content != nil {
		t.Content = *content
	}
	if isActive != nil {
		t.IsActive = *isActive
	}
	t.UpdatedAt = time.Now()
	return t, nil
}

func (m *mockPromptTemplateRepo) Delete(ctx context.Context, id int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.deleteErr != nil {
		return m.deleteErr
	}
	if _, ok := m.items[id]; !ok {
		return repository.ErrNotFound
	}
	delete(m.items, id)
	return nil
}

// ============================================================================
// RAGConfig Tests
// ============================================================================

func TestGetRAGConfig(t *testing.T) {
	t.Run("happy_path_from_repo", func(t *testing.T) {
		repo := newMockRAGConfigRepo()
		repo.config = &entity.RAGConfig{
			ID:                  1,
			ChunkSize:           500,
			ChunkOverlap:        50,
			MaxChunks:           10,
			TopK:                5,
			SimilarityThreshold: 0.75,
			RerankEnabled:       false,
			RerankThreshold:     0.5,
			UpdatedAt:           time.Now(),
		}
		svc := newTestService(nil, nil, nil, repo, nil, nil, nil)

		resp, err := svc.GetRAGConfig(ctxWithOperator())
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if resp.ChunkSize != 500 {
			t.Errorf("expected ChunkSize=500, got %d", resp.ChunkSize)
		}
		if resp.TopK != 5 {
			t.Errorf("expected TopK=5, got %d", resp.TopK)
		}
	})

	t.Run("self_heal_on_not_found", func(t *testing.T) {
		repo := newMockRAGConfigRepo()
		// config is nil → repo.Get returns ErrNotFound → service self-heals
		svc := newTestService(nil, nil, nil, repo, nil, nil, nil)

		resp, err := svc.GetRAGConfig(ctxWithOperator())
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		// Should return default values
		if resp.ChunkSize != entity.DefaultChunkSize {
			t.Errorf("expected default ChunkSize=%d, got %d", entity.DefaultChunkSize, resp.ChunkSize)
		}
		if resp.ChunkOverlap != entity.DefaultChunkOverlap {
			t.Errorf("expected default ChunkOverlap=%d, got %d", entity.DefaultChunkOverlap, resp.ChunkOverlap)
		}
	})

	t.Run("repo_unexpected_error", func(t *testing.T) {
		repo := newMockRAGConfigRepo()
		repo.getErr = fmt.Errorf("db connection lost")
		svc := newTestService(nil, nil, nil, repo, nil, nil, nil)

		_, err := svc.GetRAGConfig(ctxWithOperator())
		if err == nil {
			t.Error("expected error, got nil")
		}
	})
}

func TestUpdateRAGConfig(t *testing.T) {
	t.Run("happy_path", func(t *testing.T) {
		repo := newMockRAGConfigRepo()
		repo.config = &entity.RAGConfig{
			ID:                  1,
			ChunkSize:           500,
			ChunkOverlap:        50,
			MaxChunks:           10,
			TopK:                5,
			SimilarityThreshold: 0.75,
			RerankEnabled:       false,
			RerankThreshold:     0.5,
		}
		svc := newTestService(nil, nil, nil, repo, nil, nil, nil)

		resp, err := svc.UpdateRAGConfig(ctxWithOperator(), UpdateRAGConfigRequest{
			ChunkSize: intPtr(1000),
			TopK:      intPtr(10),
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if resp.ChunkSize != 1000 {
			t.Errorf("expected ChunkSize=1000, got %d", resp.ChunkSize)
		}
		if resp.TopK != 10 {
			t.Errorf("expected TopK=10, got %d", resp.TopK)
		}
		// Unchanged fields
		if resp.ChunkOverlap != 50 {
			t.Errorf("expected ChunkOverlap=50 (unchanged), got %d", resp.ChunkOverlap)
		}
	})

	t.Run("validation_error_chunk_size_out_of_range", func(t *testing.T) {
		repo := newMockRAGConfigRepo()
		svc := newTestService(nil, nil, nil, repo, nil, nil, nil)

		_, err := svc.UpdateRAGConfig(ctxWithOperator(), UpdateRAGConfigRequest{
			ChunkSize: intPtr(50), // below min 200
		})
		assertAppErrCode(t, err, "CONFIG_RAG_CHUNK_SIZE_RANGE")
	})

	t.Run("overlap_gte_size_rejected", func(t *testing.T) {
		repo := newMockRAGConfigRepo()
		repo.config = &entity.RAGConfig{
			ID:                  1,
			ChunkSize:           500,
			ChunkOverlap:        50,
			MaxChunks:           10,
			TopK:                5,
			SimilarityThreshold: 0.75,
			RerankEnabled:       false,
			RerankThreshold:     0.5,
		}
		svc := newTestService(nil, nil, nil, repo, nil, nil, nil)

		// Set overlap = 500 which equals chunk_size
		_, err := svc.UpdateRAGConfig(ctxWithOperator(), UpdateRAGConfigRequest{
			ChunkOverlap: intPtr(500),
		})
		assertAppErrCode(t, err, "CONFIG_RAG_OVERLAP_TOO_LARGE")
	})

	t.Run("overlap_greater_than_size_rejected", func(t *testing.T) {
		repo := newMockRAGConfigRepo()
		repo.config = &entity.RAGConfig{
			ID:                  1,
			ChunkSize:           200, // minimum chunk_size
			ChunkOverlap:        50,
			MaxChunks:           10,
			TopK:                5,
			SimilarityThreshold: 0.75,
			RerankEnabled:       false,
			RerankThreshold:     0.5,
		}
		svc := newTestService(nil, nil, nil, repo, nil, nil, nil)

		// Set overlap=200 which is within range but equals chunk_size
		_, err := svc.UpdateRAGConfig(ctxWithOperator(), UpdateRAGConfigRequest{
			ChunkOverlap: intPtr(200),
		})
		assertAppErrCode(t, err, "CONFIG_RAG_OVERLAP_TOO_LARGE")
	})

	t.Run("self_heal_on_not_found_then_update", func(t *testing.T) {
		repo := newMockRAGConfigRepo()
		// config is nil → repo.Get returns ErrNotFound → service uses defaults
		svc := newTestService(nil, nil, nil, repo, nil, nil, nil)

		resp, err := svc.UpdateRAGConfig(ctxWithOperator(), UpdateRAGConfigRequest{
			TopK: intPtr(20),
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if resp.TopK != 20 {
			t.Errorf("expected TopK=20, got %d", resp.TopK)
		}
		// Other fields should be defaults
		if resp.ChunkSize != entity.DefaultChunkSize {
			t.Errorf("expected default ChunkSize=%d, got %d", entity.DefaultChunkSize, resp.ChunkSize)
		}
	})
}

// ============================================================================
// PromptTemplate Tests
// ============================================================================

func TestCreatePromptTemplate(t *testing.T) {
	t.Run("happy_path", func(t *testing.T) {
		repo := newMockPromptTemplateRepo()
		svc := newTestService(nil, nil, nil, nil, repo, nil, nil)

		resp, err := svc.CreatePromptTemplate(ctxWithOperator(), CreatePromptTemplateRequest{
			Type:        constants.PromptTypeSystem,
			Content:     "你是一个医疗助手",
			IsActive:    boolPtr(true),
			Description: "系统提示词",
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if resp.ID == 0 {
			t.Error("expected non-zero ID")
		}
		if resp.Type != constants.PromptTypeSystem {
			t.Errorf("expected type=system, got %s", resp.Type)
		}
		if resp.Content != "你是一个医疗助手" {
			t.Errorf("expected content match, got %s", resp.Content)
		}
	})

	t.Run("default_is_active_false", func(t *testing.T) {
		repo := newMockPromptTemplateRepo()
		svc := newTestService(nil, nil, nil, nil, repo, nil, nil)

		resp, err := svc.CreatePromptTemplate(ctxWithOperator(), CreatePromptTemplateRequest{
			Type:    constants.PromptTypeSystem,
			Content: "你是一个医疗助手",
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if resp.IsActive {
			t.Error("expected IsActive=false (default for prompt template)")
		}
	})

	t.Run("invalid_type", func(t *testing.T) {
		repo := newMockPromptTemplateRepo()
		svc := newTestService(nil, nil, nil, nil, repo, nil, nil)

		_, err := svc.CreatePromptTemplate(ctxWithOperator(), CreatePromptTemplateRequest{
			Type:    "invalid",
			Content: "test",
		})
		assertAppErrCode(t, err, "CONFIG_INVALID_PROMPT_TYPE")
	})

	t.Run("empty_content", func(t *testing.T) {
		repo := newMockPromptTemplateRepo()
		svc := newTestService(nil, nil, nil, nil, repo, nil, nil)

		_, err := svc.CreatePromptTemplate(ctxWithOperator(), CreatePromptTemplateRequest{
			Type:    constants.PromptTypeSystem,
			Content: "",
		})
		assertAppErrCode(t, err, "CONFIG_CONTENT_REQUIRED")
	})

	t.Run("version_conflict", func(t *testing.T) {
		repo := newMockPromptTemplateRepo()
		repo.createErr = &pgconn.PgError{Code: "23505"}
		svc := newTestService(nil, nil, nil, nil, repo, nil, nil)

		_, err := svc.CreatePromptTemplate(ctxWithOperator(), CreatePromptTemplateRequest{
			Type:    constants.PromptTypeSystem,
			Content: "test",
		})
		assertAppErrCodeConflict(t, err, "CONFIG_PROMPT_VERSION_CONFLICT")
	})
}

func TestUpdatePromptTemplate(t *testing.T) {
	t.Run("happy_path", func(t *testing.T) {
		repo := newMockPromptTemplateRepo()
		repo.items[1] = &entity.PromptTemplate{
			ID: 1, Type: constants.PromptTypeSystem, Version: 1,
			Content: "old content", IsActive: false,
		}
		svc := newTestService(nil, nil, nil, nil, repo, nil, nil)

		resp, err := svc.UpdatePromptTemplate(ctxWithOperator(), 1, UpdatePromptTemplateRequest{
			Content:  stringPtr("new content"),
			IsActive: boolPtr(true),
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if resp.Content != "new content" {
			t.Errorf("expected content=new content, got %s", resp.Content)
		}
	})

	t.Run("empty_update", func(t *testing.T) {
		repo := newMockPromptTemplateRepo()
		svc := newTestService(nil, nil, nil, nil, repo, nil, nil)

		_, err := svc.UpdatePromptTemplate(ctxWithOperator(), 1, UpdatePromptTemplateRequest{})
		assertAppErrCode(t, err, "CONFIG_EMPTY_UPDATE")
	})

	t.Run("empty_content", func(t *testing.T) {
		repo := newMockPromptTemplateRepo()
		svc := newTestService(nil, nil, nil, nil, repo, nil, nil)

		_, err := svc.UpdatePromptTemplate(ctxWithOperator(), 1, UpdatePromptTemplateRequest{
			Content: stringPtr(""),
		})
		assertAppErrCode(t, err, "CONFIG_CONTENT_REQUIRED")
	})

	t.Run("not_found", func(t *testing.T) {
		repo := newMockPromptTemplateRepo()
		svc := newTestService(nil, nil, nil, nil, repo, nil, nil)

		_, err := svc.UpdatePromptTemplate(ctxWithOperator(), 999, UpdatePromptTemplateRequest{
			Content: stringPtr("new content"),
		})
		assertAppErrCodeNotFound(t, err, "CONFIG_PROMPT_NOT_FOUND")
	})
}

func TestDeletePromptTemplate(t *testing.T) {
	t.Run("happy_path", func(t *testing.T) {
		repo := newMockPromptTemplateRepo()
		repo.items[1] = &entity.PromptTemplate{ID: 1, Type: constants.PromptTypeSystem, IsActive: false}
		svc := newTestService(nil, nil, nil, nil, repo, nil, nil)

		err := svc.DeletePromptTemplate(ctxWithOperator(), 1)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if _, ok := repo.items[1]; ok {
			t.Error("expected item to be deleted")
		}
	})

	t.Run("not_found", func(t *testing.T) {
		repo := newMockPromptTemplateRepo()
		svc := newTestService(nil, nil, nil, nil, repo, nil, nil)

		err := svc.DeletePromptTemplate(ctxWithOperator(), 999)
		assertAppErrCodeNotFound(t, err, "CONFIG_PROMPT_NOT_FOUND")
	})
}

// TestEffectiveSystemPrompt 生效提示词选择：管理端展示与运行时共用同一方法，
// 因此这里既验证「无配置回落默认人格」，也验证「有配置时护栏必须同时存在」与「写入后缓存立即失效」。
func TestEffectiveSystemPrompt(t *testing.T) {
	t.Run("no_active_falls_back_to_default_persona", func(t *testing.T) {
		repo := newMockPromptTemplateRepo()
		svc := newTestService(nil, nil, nil, nil, repo, nil, nil)

		resp, err := svc.EffectiveSystemPrompt(context.Background())
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if resp.Source != PromptSourceDefault {
			t.Errorf("expected source=default, got %s", resp.Source)
		}
		if resp.TemplateID != nil || resp.Version != nil {
			t.Error("无 DB 模板时 template_id/version 必须为 nil")
		}
		if resp.Persona != constants.SystemPromptPersona {
			t.Errorf("expected default persona, got %s", resp.Persona)
		}
		if !strings.Contains(resp.Content, constants.SystemPromptGuardrails) {
			t.Error("生效内容必须包含代码护栏")
		}
	})

	t.Run("active_template_overrides_persona_but_keeps_guardrails", func(t *testing.T) {
		repo := newMockPromptTemplateRepo()
		repo.items[7] = &entity.PromptTemplate{
			ID: 7, Type: constants.PromptTypeSystem, Version: 3, Content: "你是心内科宣教助手。", IsActive: true,
		}
		svc := newTestService(nil, nil, nil, nil, repo, nil, nil)

		resp, err := svc.EffectiveSystemPrompt(context.Background())
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if resp.Source != PromptSourceDatabase {
			t.Errorf("expected source=database, got %s", resp.Source)
		}
		if resp.TemplateID == nil || *resp.TemplateID != 7 {
			t.Errorf("expected template_id=7, got %v", resp.TemplateID)
		}
		if resp.Version == nil || *resp.Version != 3 {
			t.Errorf("expected version=3, got %v", resp.Version)
		}
		if resp.Persona != "你是心内科宣教助手。" {
			t.Errorf("expected DB persona, got %s", resp.Persona)
		}
		if !strings.Contains(resp.Content, constants.SystemPromptGuardrails) {
			t.Error("DB 内容不得覆盖代码护栏——生效内容必须包含护栏")
		}
	})

	t.Run("cache_invalidated_on_write", func(t *testing.T) {
		repo := newMockPromptTemplateRepo()
		svc := newTestService(nil, nil, nil, nil, repo, nil, nil)

		// 首次读：无配置（缓存命中路径为 loaded 状态即使内容为空）。
		first, err := svc.EffectiveSystemPrompt(context.Background())
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if first.Source != PromptSourceDefault {
			t.Fatalf("expected default, got %s", first.Source)
		}

		// 写入并激活：缓存应失效，下一次读立即可见。
		if _, err := svc.CreatePromptTemplate(ctxWithOperator(), CreatePromptTemplateRequest{
			Type: constants.PromptTypeSystem, Content: "你是新人格。", IsActive: boolPtr(true),
		}); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		second, err := svc.EffectiveSystemPrompt(context.Background())
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if second.Source != PromptSourceDatabase || second.Persona != "你是新人格。" {
			t.Errorf("expected 写入后立即可见，got source=%s persona=%s", second.Source, second.Persona)
		}
	})
}

// TestPromptContentTooLong 可配置人格长度上限：超限拒收，避免挤占生成侧上下文预算。
func TestPromptContentTooLong(t *testing.T) {
	repo := newMockPromptTemplateRepo()
	svc := newTestService(nil, nil, nil, nil, repo, nil, nil)

	_, err := svc.CreatePromptTemplate(ctxWithOperator(), CreatePromptTemplateRequest{
		Type:    constants.PromptTypeSystem,
		Content: strings.Repeat("护", constants.MaxSystemPromptPersonaRunes+1),
	})
	assertAppErrCode(t, err, "CONFIG_CONTENT_TOO_LONG")
}

func TestListPromptTemplates(t *testing.T) {
	t.Run("invalid_type", func(t *testing.T) {
		repo := newMockPromptTemplateRepo()
		svc := newTestService(nil, nil, nil, nil, repo, nil, nil)

		_, _, err := svc.ListPromptTemplates(
			ctxWithOperator(), "invalid", nil, pagination.Params{Page: 1, PageSize: 10},
		)
		assertAppErrCode(t, err, "CONFIG_INVALID_PROMPT_TYPE")
	})
}
