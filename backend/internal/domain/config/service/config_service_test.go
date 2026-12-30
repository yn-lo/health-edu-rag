package service

import (
	"bytes"
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"health-edu-rag/internal/config"
	"health-edu-rag/internal/domain/config/entity"
	"health-edu-rag/internal/shared/constants"
	"health-edu-rag/internal/shared/contextkeys"
	apperrors "health-edu-rag/internal/shared/errors"
	"health-edu-rag/internal/shared/pagination"
)

// ============================================================================
// Test helpers
// ============================================================================

var testAESKey = bytes.Repeat([]byte{0x01}, 32)

func stringPtr(v string) *string { return &v }
func int64Ptr(v int64) *int64    { return &v }

// assertAppErrCodeConflict asserts err is *AppError with given code and HTTP status.
func assertAppErrCodeWithHTTP(t *testing.T, err error, wantCode string, wantHTTP int) {
	t.Helper()
	if err == nil {
		t.Fatalf("期望 error，实际 nil")
	}
	appErr, ok := err.(*apperrors.AppError)
	if !ok {
		t.Fatalf("期望 *AppError，实际 %T: %v", err, err)
	}
	if appErr.Code != wantCode {
		t.Errorf("期望 Code=%s，实际 %s", wantCode, appErr.Code)
	}
	if appErr.HTTP != wantHTTP {
		t.Errorf("期望 HTTP=%d，实际 %d", wantHTTP, appErr.HTTP)
	}
}

// assertAppErrCodeConflict is a shorthand for 409 Conflict assertions.
func assertAppErrCodeConflict(t *testing.T, err error, wantCode string) {
	t.Helper()
	assertAppErrCodeWithHTTP(t, err, wantCode, 409)
}

// assertAppErrCodeNotFound is a shorthand for 404 Not Found assertions.
func assertAppErrCodeNotFound(t *testing.T, err error, wantCode string) {
	t.Helper()
	assertAppErrCodeWithHTTP(t, err, wantCode, 404)
}

// ctxWithOperator returns a context with user_id and user_role set (simulating JWT middleware).
func ctxWithOperator() context.Context {
	ctx := context.Background()
	ctx = context.WithValue(ctx, contextkeys.UserID, int64(1))
	ctx = context.WithValue(ctx, contextkeys.UserRole, "admin")
	return ctx
}

// newTestService creates a ConfigService with all mock repos, nil tx/redis, and test AES key.
func newTestService(
	aiRepo AIProviderPort,
	swRepo SensitiveWordPort,
	srRepo SafetyRulePort,
	ragRepo RAGConfigPort,
	ptRepo PromptTemplatePort,
	smRepo SafetyMessagePort,
	auditRepo AuditLogPort,
) *ConfigService {
	return NewConfigService(aiRepo, swRepo, srRepo, ragRepo, ptRepo, smRepo, nil, nil, auditRepo, nil, testAESKey, nil)
}

// newTestServiceWithLLM creates a ConfigService with LLMConfig for GetConfigStatus tests.
func newTestServiceWithLLM(aiRepo AIProviderPort, llmCfg config.LLMConfig) *ConfigService {
	return NewConfigServiceWithLLM(aiRepo, nil, nil, nil, nil, nil, nil, nil, nil, nil, testAESKey, nil, llmCfg, nil)
}

// ============================================================================
// Mock: AuditLogPort
// ============================================================================

type mockAuditLogRepo struct {
	mu      sync.Mutex
	logs    []*entity.ConfigAuditLog
	listErr error
}

func newMockAuditLogRepo() *mockAuditLogRepo {
	return &mockAuditLogRepo{}
}

func (m *mockAuditLogRepo) Create(ctx context.Context, l *entity.ConfigAuditLog) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	l.ID = int64(len(m.logs) + 1)
	l.CreatedAt = time.Now()
	m.logs = append(m.logs, l)
	return nil
}

func (m *mockAuditLogRepo) ListByEntity(ctx context.Context, entityType string, entityID *int64, page, pageSize int) ([]*entity.ConfigAuditLog, int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.listErr != nil {
		return nil, 0, m.listErr
	}
	result := make([]*entity.ConfigAuditLog, 0, len(m.logs))
	for _, l := range m.logs {
		if entityType != "" && l.EntityType != entityType {
			continue
		}
		// 与真实仓储语义对齐：nil=不按实体过滤；0=仅单例（entity_id IS NULL）；>0=按 ID。
		if entityID != nil {
			if *entityID > 0 {
				if l.EntityID == nil || *l.EntityID != *entityID {
					continue
				}
			} else if l.EntityID != nil {
				continue
			}
		}
		result = append(result, l)
	}
	return result, len(result), nil
}

// ============================================================================
// AuditLog Tests
// ============================================================================

func TestListAuditLogs(t *testing.T) {
	t.Run("happy_path", func(t *testing.T) {
		auditRepo := newMockAuditLogRepo()
		auditRepo.logs = []*entity.ConfigAuditLog{
			{
				ID: 1, Action: entity.AuditActionCreate, EntityType: entity.AuditEntityAIProvider,
				EntityID: int64Ptr(1), OperatorID: 1, OperatorRole: "admin",
				CreatedAt: time.Now(),
			},
			{
				ID: 2, Action: entity.AuditActionUpdate, EntityType: entity.AuditEntityRAGConfig,
				EntityID: nil, OperatorID: 1, OperatorRole: "admin",
				CreatedAt: time.Now(),
			},
		}
		svc := newTestService(nil, nil, nil, nil, nil, nil, auditRepo)

		result, total, err := svc.ListAuditLogs(
			ctxWithOperator(), "", nil, pagination.Params{Page: 1, PageSize: 10},
		)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if total != 2 {
			t.Errorf("expected total=2, got %d", total)
		}
		if len(result) != 2 {
			t.Errorf("expected 2 items, got %d", len(result))
		}
	})

	t.Run("filter_by_entity_type", func(t *testing.T) {
		auditRepo := newMockAuditLogRepo()
		auditRepo.logs = []*entity.ConfigAuditLog{
			{ID: 1, Action: entity.AuditActionCreate, EntityType: entity.AuditEntityAIProvider, CreatedAt: time.Now()},
			{ID: 2, Action: entity.AuditActionUpdate, EntityType: entity.AuditEntityRAGConfig, CreatedAt: time.Now()},
		}
		svc := newTestService(nil, nil, nil, nil, nil, nil, auditRepo)

		result, total, err := svc.ListAuditLogs(
			ctxWithOperator(), entity.AuditEntityAIProvider, nil, pagination.Params{Page: 1, PageSize: 10},
		)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if total != 1 {
			t.Errorf("expected total=1, got %d", total)
		}
		if len(result) != 1 {
			t.Errorf("expected 1 item, got %d", len(result))
		}
		if result[0].EntityType != entity.AuditEntityAIProvider {
			t.Errorf("expected entity_type=ai_provider, got %s", result[0].EntityType)
		}
	})

	t.Run("invalid_entity_type", func(t *testing.T) {
		auditRepo := newMockAuditLogRepo()
		svc := newTestService(nil, nil, nil, nil, nil, nil, auditRepo)

		_, _, err := svc.ListAuditLogs(
			ctxWithOperator(), "invalid_type", nil, pagination.Params{Page: 1, PageSize: 10},
		)
		assertAppErrCode(t, err, "CONFIG_INVALID_ENTITY_TYPE")
	})

	t.Run("empty_result", func(t *testing.T) {
		auditRepo := newMockAuditLogRepo()
		svc := newTestService(nil, nil, nil, nil, nil, nil, auditRepo)

		result, total, err := svc.ListAuditLogs(
			ctxWithOperator(), "", nil, pagination.Params{Page: 1, PageSize: 10},
		)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if total != 0 {
			t.Errorf("expected total=0, got %d", total)
		}
		if len(result) != 0 {
			t.Errorf("expected 0 items, got %d", len(result))
		}
	})

	// 回归：entity_id 未传（nil）时不得被当作"仅单例"，否则带实体 ID 的审计记录
	// （ai_provider / sensitive_word / prompt_template / safety_rule）在"全部类型"下恒为空。
	t.Run("entity_id_nil_returns_both_singleton_and_entity_records", func(t *testing.T) {
		auditRepo := newMockAuditLogRepo()
		auditRepo.logs = []*entity.ConfigAuditLog{
			{ID: 1, EntityType: entity.AuditEntityAIProvider, EntityID: int64Ptr(7), CreatedAt: time.Now()},
			{ID: 2, EntityType: entity.AuditEntityRAGConfig, EntityID: nil, CreatedAt: time.Now()},
		}
		svc := newTestService(nil, nil, nil, nil, nil, nil, auditRepo)

		result, total, err := svc.ListAuditLogs(
			ctxWithOperator(), "", nil, pagination.Params{Page: 1, PageSize: 10},
		)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if total != 2 || len(result) != 2 {
			t.Errorf("expected 2 records (含带实体 ID 的记录)，got total=%d items=%d", total, len(result))
		}

		// 显式传 0 才收敛为"仅单例配置审计记录"。
		result, total, err = svc.ListAuditLogs(
			ctxWithOperator(), "", int64Ptr(0), pagination.Params{Page: 1, PageSize: 10},
		)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if total != 1 || len(result) != 1 {
			t.Errorf("expected 1 singleton record，got total=%d items=%d", total, len(result))
		}
	})
}

// ============================================================================
// Audit integration: verify audit logs are created on CRUD operations
// ============================================================================

func TestAuditLogCreatedOnCRUD(t *testing.T) {
	t.Run("create_ai_provider_writes_audit", func(t *testing.T) {
		aiRepo := newMockAIProviderRepo()
		auditRepo := newMockAuditLogRepo()
		svc := newTestService(aiRepo, nil, nil, nil, nil, nil, auditRepo)

		_, err := svc.CreateAIProvider(ctxWithOperator(), CreateAIProviderRequest{
			ProviderType: constants.ProviderTypeLLM,
			Name:         "gpt4",
			APIBase:      "https://api.openai.com",
			APIKey:       "sk-test1234567890",
			ModelName:    "gpt-4",
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		if len(auditRepo.logs) != 1 {
			t.Fatalf("expected 1 audit log, got %d", len(auditRepo.logs))
		}
		log := auditRepo.logs[0]
		if log.Action != entity.AuditActionCreate {
			t.Errorf("expected action=create, got %s", log.Action)
		}
		if log.EntityType != entity.AuditEntityAIProvider {
			t.Errorf("expected entity_type=ai_provider, got %s", log.EntityType)
		}
		if log.OperatorID != 1 {
			t.Errorf("expected operator_id=1, got %d", log.OperatorID)
		}
	})

	t.Run("delete_sensitive_word_writes_audit", func(t *testing.T) {
		swRepo := newMockSensitiveWordRepo()
		swRepo.items[1] = &entity.SensitiveWord{ID: 1, Word: "自杀", Category: constants.SensitiveCategorySuicide}
		auditRepo := newMockAuditLogRepo()
		svc := newTestService(nil, swRepo, nil, nil, nil, nil, auditRepo)

		err := svc.DeleteSensitiveWord(ctxWithOperator(), 1)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		if len(auditRepo.logs) != 1 {
			t.Fatalf("expected 1 audit log, got %d", len(auditRepo.logs))
		}
		if auditRepo.logs[0].Action != entity.AuditActionDelete {
			t.Errorf("expected action=delete, got %s", auditRepo.logs[0].Action)
		}
		if auditRepo.logs[0].EntityType != entity.AuditEntitySensitiveWord {
			t.Errorf("expected entity_type=sensitive_word, got %s", auditRepo.logs[0].EntityType)
		}
	})

	t.Run("update_rag_config_writes_audit_with_nil_entity_id", func(t *testing.T) {
		ragRepo := newMockRAGConfigRepo()
		ragRepo.config = &entity.RAGConfig{
			ID: 1, ChunkSize: 500, ChunkOverlap: 50, MaxChunks: 10,
			TopK: 5, SimilarityThreshold: 0.75, RerankEnabled: false,
			RerankThreshold: 0.5,
		}
		auditRepo := newMockAuditLogRepo()
		svc := newTestService(nil, nil, nil, ragRepo, nil, nil, auditRepo)

		_, err := svc.UpdateRAGConfig(ctxWithOperator(), UpdateRAGConfigRequest{
			TopK: intPtr(10),
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		if len(auditRepo.logs) != 1 {
			t.Fatalf("expected 1 audit log, got %d", len(auditRepo.logs))
		}
		log := auditRepo.logs[0]
		if log.EntityID != nil {
			t.Errorf("expected nil EntityID for singleton config, got %v", log.EntityID)
		}
		if log.EntityType != entity.AuditEntityRAGConfig {
			t.Errorf("expected entity_type=rag_config, got %s", log.EntityType)
		}
	})
}

// ============================================================================
// ListSensitiveWords / ListSafetyRules / ListPromptTemplates: filter validation
// ============================================================================

// ============================================================================
// GetConfigStatus Tests
// ============================================================================

func TestGetConfigStatus(t *testing.T) {
	t.Run("all_configured_from_db", func(t *testing.T) {
		repo := newMockAIProviderRepo()
		repo.items[1] = &entity.AIProvider{ID: 1, ProviderType: constants.ProviderTypeLLM, IsActive: true}
		repo.items[2] = &entity.AIProvider{ID: 2, ProviderType: constants.ProviderTypeEmbedding, IsActive: true}
		repo.items[3] = &entity.AIProvider{ID: 3, ProviderType: constants.ProviderTypeRerank, IsActive: true}
		svc := newTestServiceWithLLM(repo, config.LLMConfig{})

		status, err := svc.GetConfigStatus(ctxWithOperator())
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !status.LLM.Configured {
			t.Error("expected LLM configured=true")
		}
		if !status.Embedding.Configured {
			t.Error("expected Embedding configured=true")
		}
		if !status.Rerank.Configured {
			t.Error("expected Rerank configured=true")
		}
	})

	t.Run("none_configured_no_db_no_yaml", func(t *testing.T) {
		repo := newMockAIProviderRepo()
		svc := newTestServiceWithLLM(repo, config.LLMConfig{}) // 空 LLMConfig

		status, err := svc.GetConfigStatus(ctxWithOperator())
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if status.LLM.Configured {
			t.Error("expected LLM configured=false")
		}
		if status.LLM.Message == "" {
			t.Error("expected LLM message to be non-empty when not configured")
		}
		if status.Embedding.Configured {
			t.Error("expected Embedding configured=false")
		}
		if status.Rerank.Configured {
			t.Error("expected Rerank configured=false")
		}
	})

	t.Run("yaml_fallback_when_no_db_provider", func(t *testing.T) {
		repo := newMockAIProviderRepo()
		// DB 中没有 active provider，但 config.yaml 有 api_key
		svc := newTestServiceWithLLM(repo, config.LLMConfig{
			APIKey:         "sk-yaml-key",
			EmbeddingModel: "text-embedding-3-small",
		})

		status, err := svc.GetConfigStatus(ctxWithOperator())
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !status.LLM.Configured {
			t.Error("expected LLM configured=true (from yaml fallback)")
		}
		// Embedding: yaml 中主 api_key 非空但 embedding 子配置无独立 api_key，
		// resolveProvider 会回退到主 api_key，所以也应该是 configured
		if !status.Embedding.Configured {
			t.Error("expected Embedding configured=true (from yaml fallback)")
		}
	})

	t.Run("db_overrides_yaml", func(t *testing.T) {
		repo := newMockAIProviderRepo()
		repo.items[1] = &entity.AIProvider{ID: 1, ProviderType: constants.ProviderTypeLLM, IsActive: true}
		// yaml 也有 api_key，但 DB 有 active provider，应优先 DB
		svc := newTestServiceWithLLM(repo, config.LLMConfig{APIKey: "sk-yaml-key"})

		status, err := svc.GetConfigStatus(ctxWithOperator())
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !status.LLM.Configured {
			t.Error("expected LLM configured=true (from DB)")
		}
	})

	t.Run("partial_configured", func(t *testing.T) {
		repo := newMockAIProviderRepo()
		repo.items[1] = &entity.AIProvider{ID: 1, ProviderType: constants.ProviderTypeLLM, IsActive: true}
		// 只有 LLM 在 DB 中，其他都没有
		svc := newTestServiceWithLLM(repo, config.LLMConfig{})

		status, err := svc.GetConfigStatus(ctxWithOperator())
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !status.LLM.Configured {
			t.Error("expected LLM configured=true")
		}
		if status.Embedding.Configured {
			t.Error("expected Embedding configured=false")
		}
		if status.Rerank.Configured {
			t.Error("expected Rerank configured=false")
		}
	})

	t.Run("inactive_db_provider_not_counted", func(t *testing.T) {
		repo := newMockAIProviderRepo()
		repo.items[1] = &entity.AIProvider{ID: 1, ProviderType: constants.ProviderTypeLLM, IsActive: false}
		svc := newTestServiceWithLLM(repo, config.LLMConfig{})

		status, err := svc.GetConfigStatus(ctxWithOperator())
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if status.LLM.Configured {
			t.Error("expected LLM configured=false (inactive provider should not count)")
		}
	})

	t.Run("repo_error", func(t *testing.T) {
		repo := newMockAIProviderRepo()
		repo.listErr = fmt.Errorf("db connection lost")
		svc := newTestServiceWithLLM(repo, config.LLMConfig{})

		_, err := svc.GetConfigStatus(ctxWithOperator())
		if err == nil {
			t.Error("expected error, got nil")
		}
	})
}
