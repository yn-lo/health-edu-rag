package service

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"health-edu-rag/internal/domain/config/entity"
	"health-edu-rag/internal/domain/config/repository"
	"health-edu-rag/internal/shared/constants"
)

// ============================================================================
// Mock: AIProviderPort
// ============================================================================

type mockAIProviderRepo struct {
	mu         sync.Mutex
	items      map[int64]*entity.AIProvider
	nextID     int64
	getErr     error
	createErr  error
	updateErr  error
	deleteErr  error
	listErr    error
	currentDim int
	hasVectors bool
	alignErr   error
}

func newMockAIProviderRepo() *mockAIProviderRepo {
	return &mockAIProviderRepo{
		items:  make(map[int64]*entity.AIProvider),
		nextID: 1,
	}
}

func (m *mockAIProviderRepo) List(ctx context.Context, providerType string, isActive *bool) ([]*entity.AIProvider, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.listErr != nil {
		return nil, m.listErr
	}
	result := make([]*entity.AIProvider, 0, len(m.items))
	for _, p := range m.items {
		if providerType != "" && p.ProviderType != providerType {
			continue
		}
		if isActive != nil && p.IsActive != *isActive {
			continue
		}
		result = append(result, p)
	}
	return result, nil
}

func (m *mockAIProviderRepo) Get(ctx context.Context, id int64) (*entity.AIProvider, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.getErr != nil {
		return nil, m.getErr
	}
	p, ok := m.items[id]
	if !ok {
		return nil, repository.ErrNotFound
	}
	return p, nil
}

func (m *mockAIProviderRepo) Create(ctx context.Context, p *entity.AIProvider) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.createErr != nil {
		return m.createErr
	}
	p.ID = m.nextID
	m.nextID++
	p.CreatedAt = time.Now()
	p.UpdatedAt = time.Now()
	m.items[p.ID] = p
	return nil
}

func (m *mockAIProviderRepo) Update(ctx context.Context, p *entity.AIProvider) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.updateErr != nil {
		return m.updateErr
	}
	if _, ok := m.items[p.ID]; !ok {
		return repository.ErrNotFound
	}
	p.UpdatedAt = time.Now()
	m.items[p.ID] = p
	return nil
}

func (m *mockAIProviderRepo) Delete(ctx context.Context, id int64) error {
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

func (m *mockAIProviderRepo) CurrentEmbeddingDimension(ctx context.Context) (int, error) {
	return m.currentDim, nil
}

func (m *mockAIProviderRepo) HasVectorizedChunks(ctx context.Context) (bool, error) {
	return m.hasVectors, nil
}

func (m *mockAIProviderRepo) AlignEmbeddingDimension(ctx context.Context, dim int) error {
	return m.alignErr
}

// ============================================================================
// AIProvider Tests
// ============================================================================

func TestListAIProviders(t *testing.T) {
	t.Run("happy_path", func(t *testing.T) {
		repo := newMockAIProviderRepo()
		repo.items[1] = &entity.AIProvider{ID: 1, Name: "gpt4", ProviderType: constants.ProviderTypeLLM, IsActive: true}
		repo.items[2] = &entity.AIProvider{ID: 2, Name: "bge", ProviderType: constants.ProviderTypeEmbedding, IsActive: true}
		svc := newTestService(repo, nil, nil, nil, nil, nil, nil)

		result, err := svc.ListAIProviders(ctxWithOperator(), "", nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(result) != 2 {
			t.Errorf("expected 2 providers, got %d", len(result))
		}
	})

	t.Run("filter_by_provider_type", func(t *testing.T) {
		repo := newMockAIProviderRepo()
		repo.items[1] = &entity.AIProvider{ID: 1, Name: "gpt4", ProviderType: constants.ProviderTypeLLM, IsActive: true}
		repo.items[2] = &entity.AIProvider{ID: 2, Name: "bge", ProviderType: constants.ProviderTypeEmbedding, IsActive: true}
		svc := newTestService(repo, nil, nil, nil, nil, nil, nil)

		result, err := svc.ListAIProviders(ctxWithOperator(), constants.ProviderTypeLLM, nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(result) != 1 {
			t.Errorf("expected 1 provider, got %d", len(result))
		}
		if result[0].ProviderType != constants.ProviderTypeLLM {
			t.Errorf("expected provider_type=llm, got %s", result[0].ProviderType)
		}
	})

	t.Run("invalid_provider_type", func(t *testing.T) {
		repo := newMockAIProviderRepo()
		svc := newTestService(repo, nil, nil, nil, nil, nil, nil)

		_, err := svc.ListAIProviders(ctxWithOperator(), "invalid_type", nil)
		assertAppErrCode(t, err, "CONFIG_INVALID_PROVIDER_TYPE")
	})

	t.Run("empty_result", func(t *testing.T) {
		repo := newMockAIProviderRepo()
		svc := newTestService(repo, nil, nil, nil, nil, nil, nil)

		result, err := svc.ListAIProviders(ctxWithOperator(), "", nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(result) != 0 {
			t.Errorf("expected 0 providers, got %d", len(result))
		}
	})
}

func TestGetAIProvider(t *testing.T) {
	t.Run("happy_path", func(t *testing.T) {
		repo := newMockAIProviderRepo()
		repo.items[1] = &entity.AIProvider{
			ID: 1, Name: "gpt4", ProviderType: constants.ProviderTypeLLM,
			APIURL: "https://api.openai.com", APIKeyMasked: "sk-****abcd",
			ModelName: "gpt-4", IsActive: true,
		}
		svc := newTestService(repo, nil, nil, nil, nil, nil, nil)

		resp, err := svc.GetAIProvider(ctxWithOperator(), 1)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if resp.ID != 1 {
			t.Errorf("expected ID=1, got %d", resp.ID)
		}
		if resp.Name != "gpt4" {
			t.Errorf("expected Name=gpt4, got %s", resp.Name)
		}
	})

	t.Run("not_found", func(t *testing.T) {
		repo := newMockAIProviderRepo()
		svc := newTestService(repo, nil, nil, nil, nil, nil, nil)

		_, err := svc.GetAIProvider(ctxWithOperator(), 999)
		if err == nil {
			t.Fatal("expected error, got nil")
		}
		// GetAIProvider returns raw repo error (no translateRepoErr)
		if err.Error() != repository.ErrNotFound.Error() {
			t.Errorf("expected ErrNotFound, got %v", err)
		}
	})
}

func TestCreateAIProvider(t *testing.T) {
	t.Run("happy_path_llm", func(t *testing.T) {
		repo := newMockAIProviderRepo()
		svc := newTestService(repo, nil, nil, nil, nil, nil, nil)

		resp, err := svc.CreateAIProvider(ctxWithOperator(), CreateAIProviderRequest{
			ProviderType: constants.ProviderTypeLLM,
			Name:         "gpt4",
			APIBase:      "https://api.openai.com",
			APIKey:       "sk-1234567890abcdef",
			ModelName:    "gpt-4",
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if resp.ID == 0 {
			t.Error("expected non-zero ID after create")
		}
		if resp.Name != "gpt4" {
			t.Errorf("expected Name=gpt4, got %s", resp.Name)
		}
		if resp.ProviderType != constants.ProviderTypeLLM {
			t.Errorf("expected provider_type=llm, got %s", resp.ProviderType)
		}
		if !resp.IsActive {
			t.Error("expected IsActive=true (default)")
		}
		// API key should be masked in response
		if resp.APIKey == "sk-1234567890abcdef" {
			t.Error("API key should be masked in response")
		}
	})

	t.Run("happy_path_with_is_active_false", func(t *testing.T) {
		repo := newMockAIProviderRepo()
		svc := newTestService(repo, nil, nil, nil, nil, nil, nil)

		resp, err := svc.CreateAIProvider(ctxWithOperator(), CreateAIProviderRequest{
			ProviderType: constants.ProviderTypeLLM,
			Name:         "gpt4",
			APIBase:      "https://api.openai.com",
			APIKey:       "sk-1234567890abcdef",
			ModelName:    "gpt-4",
			IsActive:     boolPtr(false),
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if resp.IsActive {
			t.Error("expected IsActive=false")
		}
	})

	t.Run("missing_name", func(t *testing.T) {
		repo := newMockAIProviderRepo()
		svc := newTestService(repo, nil, nil, nil, nil, nil, nil)

		_, err := svc.CreateAIProvider(ctxWithOperator(), CreateAIProviderRequest{
			ProviderType: constants.ProviderTypeLLM,
			APIBase:      "https://api.openai.com",
			APIKey:       "sk-1234567890abcdef",
			ModelName:    "gpt-4",
		})
		assertAppErrCode(t, err, "CONFIG_NAME_REQUIRED")
	})

	t.Run("missing_api_base", func(t *testing.T) {
		repo := newMockAIProviderRepo()
		svc := newTestService(repo, nil, nil, nil, nil, nil, nil)

		_, err := svc.CreateAIProvider(ctxWithOperator(), CreateAIProviderRequest{
			ProviderType: constants.ProviderTypeLLM,
			Name:         "gpt4",
			APIKey:       "sk-1234567890abcdef",
			ModelName:    "gpt-4",
		})
		assertAppErrCode(t, err, "CONFIG_API_URL_REQUIRED")
	})

	t.Run("missing_api_key", func(t *testing.T) {
		repo := newMockAIProviderRepo()
		svc := newTestService(repo, nil, nil, nil, nil, nil, nil)

		_, err := svc.CreateAIProvider(ctxWithOperator(), CreateAIProviderRequest{
			ProviderType: constants.ProviderTypeLLM,
			Name:         "gpt4",
			APIBase:      "https://api.openai.com",
			ModelName:    "gpt-4",
		})
		assertAppErrCode(t, err, "CONFIG_API_KEY_REQUIRED")
	})

	t.Run("missing_model_name", func(t *testing.T) {
		repo := newMockAIProviderRepo()
		svc := newTestService(repo, nil, nil, nil, nil, nil, nil)

		_, err := svc.CreateAIProvider(ctxWithOperator(), CreateAIProviderRequest{
			ProviderType: constants.ProviderTypeLLM,
			Name:         "gpt4",
			APIBase:      "https://api.openai.com",
			APIKey:       "sk-1234567890abcdef",
		})
		assertAppErrCode(t, err, "CONFIG_MODEL_NAME_REQUIRED")
	})

	t.Run("invalid_provider_type", func(t *testing.T) {
		repo := newMockAIProviderRepo()
		svc := newTestService(repo, nil, nil, nil, nil, nil, nil)

		_, err := svc.CreateAIProvider(ctxWithOperator(), CreateAIProviderRequest{
			ProviderType: "invalid",
			Name:         "test",
			APIBase:      "https://api.example.com",
			APIKey:       "sk-test",
			ModelName:    "model",
		})
		assertAppErrCode(t, err, "CONFIG_INVALID_PROVIDER_TYPE")
	})

	t.Run("embedding_without_dimension", func(t *testing.T) {
		repo := newMockAIProviderRepo()
		svc := newTestService(repo, nil, nil, nil, nil, nil, nil)

		_, err := svc.CreateAIProvider(ctxWithOperator(), CreateAIProviderRequest{
			ProviderType: constants.ProviderTypeEmbedding,
			Name:         "bge",
			APIBase:      "https://api.example.com",
			APIKey:       "sk-test",
			ModelName:    "bge-m3",
		})
		assertAppErrCode(t, err, "CONFIG_EMBEDDING_DIM_REQUIRED")
	})

	t.Run("embedding_with_zero_dimension", func(t *testing.T) {
		repo := newMockAIProviderRepo()
		svc := newTestService(repo, nil, nil, nil, nil, nil, nil)

		_, err := svc.CreateAIProvider(ctxWithOperator(), CreateAIProviderRequest{
			ProviderType: constants.ProviderTypeEmbedding,
			Name:         "bge",
			APIBase:      "https://api.example.com",
			APIKey:       "sk-test",
			ModelName:    "bge-m3",
			Dimension:    intPtr(0),
		})
		assertAppErrCode(t, err, "CONFIG_EMBEDDING_DIM_REQUIRED")
	})

	t.Run("embedding_with_dimension_alignment", func(t *testing.T) {
		repo := newMockAIProviderRepo()
		repo.currentDim = 0 // no existing embedding dimension
		svc := newTestService(repo, nil, nil, nil, nil, nil, nil)

		resp, err := svc.CreateAIProvider(ctxWithOperator(), CreateAIProviderRequest{
			ProviderType: constants.ProviderTypeEmbedding,
			Name:         "bge",
			APIBase:      "https://api.example.com",
			APIKey:       "sk-test",
			ModelName:    "bge-m3",
			Dimension:    intPtr(1024),
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if resp.Dimension == nil || *resp.Dimension != 1024 {
			t.Errorf("expected dimension=1024, got %v", resp.Dimension)
		}
	})

	t.Run("embedding_dimension_same_as_current_noop", func(t *testing.T) {
		repo := newMockAIProviderRepo()
		repo.currentDim = 1024
		svc := newTestService(repo, nil, nil, nil, nil, nil, nil)

		resp, err := svc.CreateAIProvider(ctxWithOperator(), CreateAIProviderRequest{
			ProviderType: constants.ProviderTypeEmbedding,
			Name:         "bge",
			APIBase:      "https://api.example.com",
			APIKey:       "sk-test",
			ModelName:    "bge-m3",
			Dimension:    intPtr(1024),
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if resp.Dimension == nil || *resp.Dimension != 1024 {
			t.Errorf("expected dimension=1024, got %v", resp.Dimension)
		}
	})

	t.Run("embedding_dimension_change_blocked_by_vectors", func(t *testing.T) {
		repo := newMockAIProviderRepo()
		repo.currentDim = 768
		repo.hasVectors = true
		svc := newTestService(repo, nil, nil, nil, nil, nil, nil)

		_, err := svc.CreateAIProvider(ctxWithOperator(), CreateAIProviderRequest{
			ProviderType: constants.ProviderTypeEmbedding,
			Name:         "bge",
			APIBase:      "https://api.example.com",
			APIKey:       "sk-test",
			ModelName:    "bge-m3",
			Dimension:    intPtr(1024),
		})
		assertAppErrCodeConflict(t, err, "CONFIG_EMBEDDING_DIM_CHANGE_BLOCKED")
	})

	t.Run("duplicate_name", func(t *testing.T) {
		repo := newMockAIProviderRepo()
		repo.createErr = &pgconn.PgError{Code: "23505"}
		svc := newTestService(repo, nil, nil, nil, nil, nil, nil)

		_, err := svc.CreateAIProvider(ctxWithOperator(), CreateAIProviderRequest{
			ProviderType: constants.ProviderTypeLLM,
			Name:         "gpt4",
			APIBase:      "https://api.openai.com",
			APIKey:       "sk-test",
			ModelName:    "gpt-4",
		})
		assertAppErrCodeConflict(t, err, "CONFIG_AI_PROVIDER_DUPLICATE")
	})
}

func TestUpdateAIProvider(t *testing.T) {
	t.Run("happy_path", func(t *testing.T) {
		repo := newMockAIProviderRepo()
		repo.items[1] = &entity.AIProvider{
			ID: 1, Name: "gpt4", ProviderType: constants.ProviderTypeLLM,
			APIURL: "https://api.openai.com", APIKeyEncrypted: []byte("enc"),
			APIKeyMasked: "sk-****abcd", ModelName: "gpt-4", IsActive: true,
		}
		svc := newTestService(repo, nil, nil, nil, nil, nil, nil)

		newName := "gpt4-turbo"
		resp, err := svc.UpdateAIProvider(ctxWithOperator(), 1, UpdateAIProviderRequest{
			Name: &newName,
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if resp.Name != "gpt4-turbo" {
			t.Errorf("expected Name=gpt4-turbo, got %s", resp.Name)
		}
	})

	t.Run("not_found", func(t *testing.T) {
		repo := newMockAIProviderRepo()
		svc := newTestService(repo, nil, nil, nil, nil, nil, nil)

		_, err := svc.UpdateAIProvider(ctxWithOperator(), 999, UpdateAIProviderRequest{
			Name: stringPtr("test"),
		})
		assertAppErrCodeNotFound(t, err, "CONFIG_AI_PROVIDER_NOT_FOUND")
	})

	t.Run("masked_api_key_preserved", func(t *testing.T) {
		repo := newMockAIProviderRepo()
		repo.items[1] = &entity.AIProvider{
			ID: 1, Name: "gpt4", ProviderType: constants.ProviderTypeLLM,
			APIURL: "https://api.openai.com", APIKeyEncrypted: []byte("old-encrypted"),
			APIKeyMasked: "sk-****abcd", ModelName: "gpt-4", IsActive: true,
		}
		svc := newTestService(repo, nil, nil, nil, nil, nil, nil)

		// Pass the masked key back — should NOT re-encrypt
		maskedKey := "sk-****abcd"
		resp, err := svc.UpdateAIProvider(ctxWithOperator(), 1, UpdateAIProviderRequest{
			APIKey: &maskedKey,
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		// The masked key should remain unchanged
		if resp.APIKey != "sk-****abcd" {
			t.Errorf("masked API key should be preserved, got %s", resp.APIKey)
		}
		// The encrypted value should NOT have changed
		stored := repo.items[1]
		if string(stored.APIKeyEncrypted) != "old-encrypted" {
			t.Error("APIKeyEncrypted should not change when masked key is passed back")
		}
	})

	t.Run("new_api_key_encrypted", func(t *testing.T) {
		repo := newMockAIProviderRepo()
		repo.items[1] = &entity.AIProvider{
			ID: 1, Name: "gpt4", ProviderType: constants.ProviderTypeLLM,
			APIURL: "https://api.openai.com", APIKeyEncrypted: []byte("old-encrypted"),
			APIKeyMasked: "sk-****abcd", ModelName: "gpt-4", IsActive: true,
		}
		svc := newTestService(repo, nil, nil, nil, nil, nil, nil)

		newKey := "sk-newkey1234567890"
		resp, err := svc.UpdateAIProvider(ctxWithOperator(), 1, UpdateAIProviderRequest{
			APIKey: &newKey,
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		// The response should show the new masked key
		if resp.APIKey == "sk-****abcd" {
			t.Error("API key mask should have changed after update with new key")
		}
		// The encrypted value should have changed
		stored := repo.items[1]
		if string(stored.APIKeyEncrypted) == "old-encrypted" {
			t.Error("APIKeyEncrypted should have changed after update with new key")
		}
	})

	t.Run("dimension_change_with_vectorized_chunks_blocked", func(t *testing.T) {
		repo := newMockAIProviderRepo()
		dim := 768
		repo.items[1] = &entity.AIProvider{
			ID: 1, Name: "bge", ProviderType: constants.ProviderTypeEmbedding,
			APIURL: "https://api.example.com", APIKeyEncrypted: []byte("enc"),
			APIKeyMasked: "sk-****test", ModelName: "bge-m3", Dimension: &dim, IsActive: true,
		}
		repo.currentDim = 768
		repo.hasVectors = true
		svc := newTestService(repo, nil, nil, nil, nil, nil, nil)

		_, err := svc.UpdateAIProvider(ctxWithOperator(), 1, UpdateAIProviderRequest{
			Dimension: intPtr(1024),
		})
		assertAppErrCodeConflict(t, err, "CONFIG_EMBEDDING_DIM_CHANGE_BLOCKED")
	})

	t.Run("dimension_change_no_vectors_allowed", func(t *testing.T) {
		repo := newMockAIProviderRepo()
		dim := 768
		repo.items[1] = &entity.AIProvider{
			ID: 1, Name: "bge", ProviderType: constants.ProviderTypeEmbedding,
			APIURL: "https://api.example.com", APIKeyEncrypted: []byte("enc"),
			APIKeyMasked: "sk-****test", ModelName: "bge-m3", Dimension: &dim, IsActive: true,
		}
		repo.currentDim = 768
		repo.hasVectors = false
		svc := newTestService(repo, nil, nil, nil, nil, nil, nil)

		resp, err := svc.UpdateAIProvider(ctxWithOperator(), 1, UpdateAIProviderRequest{
			Dimension: intPtr(1024),
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if resp.Dimension == nil || *resp.Dimension != 1024 {
			t.Errorf("expected dimension=1024, got %v", resp.Dimension)
		}
	})

	t.Run("dimension_same_no_change", func(t *testing.T) {
		repo := newMockAIProviderRepo()
		dim := 1024
		repo.items[1] = &entity.AIProvider{
			ID: 1, Name: "bge", ProviderType: constants.ProviderTypeEmbedding,
			APIURL: "https://api.example.com", APIKeyEncrypted: []byte("enc"),
			APIKeyMasked: "sk-****test", ModelName: "bge-m3", Dimension: &dim, IsActive: true,
		}
		repo.currentDim = 1024
		svc := newTestService(repo, nil, nil, nil, nil, nil, nil)

		resp, err := svc.UpdateAIProvider(ctxWithOperator(), 1, UpdateAIProviderRequest{
			Dimension: intPtr(1024),
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if resp.Dimension == nil || *resp.Dimension != 1024 {
			t.Errorf("expected dimension=1024, got %v", resp.Dimension)
		}
	})

	t.Run("embedding_dimension_zero_rejected", func(t *testing.T) {
		repo := newMockAIProviderRepo()
		dim := 768
		repo.items[1] = &entity.AIProvider{
			ID: 1, Name: "bge", ProviderType: constants.ProviderTypeEmbedding,
			APIURL: "https://api.example.com", APIKeyEncrypted: []byte("enc"),
			APIKeyMasked: "sk-****test", ModelName: "bge-m3", Dimension: &dim, IsActive: true,
		}
		svc := newTestService(repo, nil, nil, nil, nil, nil, nil)

		_, err := svc.UpdateAIProvider(ctxWithOperator(), 1, UpdateAIProviderRequest{
			Dimension: intPtr(0),
		})
		assertAppErrCode(t, err, "CONFIG_EMBEDDING_DIM_REQUIRED")
	})

	t.Run("duplicate_name_on_update", func(t *testing.T) {
		repo := newMockAIProviderRepo()
		repo.items[1] = &entity.AIProvider{
			ID: 1, Name: "gpt4", ProviderType: constants.ProviderTypeLLM,
			APIURL: "https://api.openai.com", APIKeyEncrypted: []byte("enc"),
			APIKeyMasked: "sk-****abcd", ModelName: "gpt-4", IsActive: true,
		}
		repo.updateErr = &pgconn.PgError{Code: "23505"}
		svc := newTestService(repo, nil, nil, nil, nil, nil, nil)

		_, err := svc.UpdateAIProvider(ctxWithOperator(), 1, UpdateAIProviderRequest{
			Name: stringPtr("duplicate-name"),
		})
		assertAppErrCodeConflict(t, err, "CONFIG_AI_PROVIDER_DUPLICATE")
	})
}

func TestDeleteAIProvider(t *testing.T) {
	t.Run("happy_path", func(t *testing.T) {
		repo := newMockAIProviderRepo()
		repo.items[1] = &entity.AIProvider{ID: 1, Name: "gpt4", ProviderType: constants.ProviderTypeLLM}
		svc := newTestService(repo, nil, nil, nil, nil, nil, nil)

		err := svc.DeleteAIProvider(ctxWithOperator(), 1)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if _, ok := repo.items[1]; ok {
			t.Error("expected item to be deleted")
		}
	})

	t.Run("not_found", func(t *testing.T) {
		repo := newMockAIProviderRepo()
		svc := newTestService(repo, nil, nil, nil, nil, nil, nil)

		err := svc.DeleteAIProvider(ctxWithOperator(), 999)
		assertAppErrCodeNotFound(t, err, "CONFIG_AI_PROVIDER_NOT_FOUND")
	})
}
