package service

import (
	"context"
	"fmt"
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
// Mock: SensitiveWordPort
// ============================================================================

type mockSensitiveWordRepo struct {
	mu        sync.Mutex
	items     map[int64]*entity.SensitiveWord
	nextID    int64
	listErr   error
	getErr    error
	createErr error
	updateErr error
	deleteErr error
}

func newMockSensitiveWordRepo() *mockSensitiveWordRepo {
	return &mockSensitiveWordRepo{
		items:  make(map[int64]*entity.SensitiveWord),
		nextID: 1,
	}
}

func (m *mockSensitiveWordRepo) List(ctx context.Context, category string, p pagination.Params) ([]*entity.SensitiveWord, int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.listErr != nil {
		return nil, 0, m.listErr
	}
	result := make([]*entity.SensitiveWord, 0, len(m.items))
	for _, w := range m.items {
		if category != "" && w.Category != category {
			continue
		}
		result = append(result, w)
	}
	return result, int64(len(result)), nil
}

func (m *mockSensitiveWordRepo) Get(ctx context.Context, id int64) (*entity.SensitiveWord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.getErr != nil {
		return nil, m.getErr
	}
	w, ok := m.items[id]
	if !ok {
		return nil, repository.ErrNotFound
	}
	return w, nil
}

func (m *mockSensitiveWordRepo) Create(ctx context.Context, w *entity.SensitiveWord) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.createErr != nil {
		return m.createErr
	}
	w.ID = m.nextID
	m.nextID++
	w.CreatedAt = time.Now()
	m.items[w.ID] = w
	return nil
}

func (m *mockSensitiveWordRepo) Update(ctx context.Context, w *entity.SensitiveWord) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.updateErr != nil {
		return m.updateErr
	}
	if _, ok := m.items[w.ID]; !ok {
		return repository.ErrNotFound
	}
	m.items[w.ID] = w
	return nil
}

func (m *mockSensitiveWordRepo) Delete(ctx context.Context, id int64) error {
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
// Mock: SafetyRulePort
// ============================================================================

type mockSafetyRuleRepo struct {
	mu        sync.Mutex
	items     map[int64]*entity.SafetyRule
	nextID    int64
	listErr   error
	getErr    error
	createErr error
	updateErr error
	deleteErr error
}

func newMockSafetyRuleRepo() *mockSafetyRuleRepo {
	return &mockSafetyRuleRepo{
		items:  make(map[int64]*entity.SafetyRule),
		nextID: 1,
	}
}

func (m *mockSafetyRuleRepo) List(ctx context.Context, category string, p pagination.Params) ([]*entity.SafetyRule, int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.listErr != nil {
		return nil, 0, m.listErr
	}
	result := make([]*entity.SafetyRule, 0, len(m.items))
	for _, r := range m.items {
		if category != "" && r.Category != category {
			continue
		}
		result = append(result, r)
	}
	return result, int64(len(result)), nil
}

func (m *mockSafetyRuleRepo) Get(ctx context.Context, id int64) (*entity.SafetyRule, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.getErr != nil {
		return nil, m.getErr
	}
	r, ok := m.items[id]
	if !ok {
		return nil, repository.ErrNotFound
	}
	return r, nil
}

func (m *mockSafetyRuleRepo) Create(ctx context.Context, r *entity.SafetyRule) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.createErr != nil {
		return m.createErr
	}
	r.ID = m.nextID
	m.nextID++
	r.CreatedAt = time.Now()
	r.UpdatedAt = time.Now()
	m.items[r.ID] = r
	return nil
}

func (m *mockSafetyRuleRepo) Update(ctx context.Context, r *entity.SafetyRule) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.updateErr != nil {
		return m.updateErr
	}
	if _, ok := m.items[r.ID]; !ok {
		return repository.ErrNotFound
	}
	r.UpdatedAt = time.Now()
	m.items[r.ID] = r
	return nil
}

func (m *mockSafetyRuleRepo) Delete(ctx context.Context, id int64) error {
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
// Mock: SafetyMessagePort
// ============================================================================

type mockSafetyMessageRepo struct {
	mu        sync.Mutex
	items     []*entity.SafetyMessage
	listErr   error
	upsertErr error
}

func newMockSafetyMessageRepo() *mockSafetyMessageRepo {
	return &mockSafetyMessageRepo{}
}

func (m *mockSafetyMessageRepo) ListAll(ctx context.Context) ([]*entity.SafetyMessage, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.listErr != nil {
		return nil, m.listErr
	}
	return m.items, nil
}

func (m *mockSafetyMessageRepo) Upsert(ctx context.Context, msgType, content string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.upsertErr != nil {
		return m.upsertErr
	}
	for i, msg := range m.items {
		if msg.Type == msgType {
			m.items[i].Content = content
			m.items[i].UpdatedAt = time.Now()
			return nil
		}
	}
	m.items = append(m.items, &entity.SafetyMessage{
		ID:        int64(len(m.items) + 1),
		Type:      msgType,
		Content:   content,
		UpdatedAt: time.Now(),
	})
	return nil
}

// ============================================================================
// SensitiveWord Tests
// ============================================================================

func TestCreateSensitiveWord(t *testing.T) {
	t.Run("happy_path", func(t *testing.T) {
		repo := newMockSensitiveWordRepo()
		svc := newTestService(nil, repo, nil, nil, nil, nil, nil)

		resp, err := svc.CreateSensitiveWord(ctxWithOperator(), CreateSensitiveWordRequest{
			Word:     "自杀",
			Category: constants.SensitiveCategorySuicide,
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if resp.ID == 0 {
			t.Error("expected non-zero ID")
		}
		if resp.Word != "自杀" {
			t.Errorf("expected Word=自杀, got %s", resp.Word)
		}
		if !resp.IsActive {
			t.Error("expected IsActive=true (default)")
		}
	})

	t.Run("happy_path_with_is_active_false", func(t *testing.T) {
		repo := newMockSensitiveWordRepo()
		svc := newTestService(nil, repo, nil, nil, nil, nil, nil)

		resp, err := svc.CreateSensitiveWord(ctxWithOperator(), CreateSensitiveWordRequest{
			Word:     "自杀",
			Category: constants.SensitiveCategorySuicide,
			IsActive: boolPtr(false),
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if resp.IsActive {
			t.Error("expected IsActive=false")
		}
	})

	t.Run("empty_word", func(t *testing.T) {
		repo := newMockSensitiveWordRepo()
		svc := newTestService(nil, repo, nil, nil, nil, nil, nil)

		_, err := svc.CreateSensitiveWord(ctxWithOperator(), CreateSensitiveWordRequest{
			Word:     "",
			Category: constants.SensitiveCategorySuicide,
		})
		assertAppErrCode(t, err, "CONFIG_WORD_REQUIRED")
	})

	t.Run("invalid_category", func(t *testing.T) {
		repo := newMockSensitiveWordRepo()
		svc := newTestService(nil, repo, nil, nil, nil, nil, nil)

		_, err := svc.CreateSensitiveWord(ctxWithOperator(), CreateSensitiveWordRequest{
			Word:     "test",
			Category: "invalid",
		})
		assertAppErrCode(t, err, "CONFIG_INVALID_CATEGORY")
	})

	t.Run("duplicate_word", func(t *testing.T) {
		repo := newMockSensitiveWordRepo()
		repo.createErr = &pgconn.PgError{Code: "23505"}
		svc := newTestService(nil, repo, nil, nil, nil, nil, nil)

		_, err := svc.CreateSensitiveWord(ctxWithOperator(), CreateSensitiveWordRequest{
			Word:     "自杀",
			Category: constants.SensitiveCategorySuicide,
		})
		assertAppErrCodeConflict(t, err, "CONFIG_SENSITIVE_WORD_DUPLICATE")
	})
}

func TestUpdateSensitiveWord(t *testing.T) {
	t.Run("happy_path", func(t *testing.T) {
		repo := newMockSensitiveWordRepo()
		repo.items[1] = &entity.SensitiveWord{ID: 1, Word: "自杀", Category: constants.SensitiveCategorySuicide, IsActive: true}
		svc := newTestService(nil, repo, nil, nil, nil, nil, nil)

		resp, err := svc.UpdateSensitiveWord(ctxWithOperator(), 1, UpdateSensitiveWordRequest{
			Word: stringPtr("自伤"),
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if resp.Word != "自伤" {
			t.Errorf("expected Word=自伤, got %s", resp.Word)
		}
	})

	t.Run("not_found", func(t *testing.T) {
		repo := newMockSensitiveWordRepo()
		svc := newTestService(nil, repo, nil, nil, nil, nil, nil)

		_, err := svc.UpdateSensitiveWord(ctxWithOperator(), 999, UpdateSensitiveWordRequest{
			Word: stringPtr("test"),
		})
		assertAppErrCodeNotFound(t, err, "CONFIG_SENSITIVE_WORD_NOT_FOUND")
	})

	t.Run("invalid_category", func(t *testing.T) {
		repo := newMockSensitiveWordRepo()
		repo.items[1] = &entity.SensitiveWord{ID: 1, Word: "自杀", Category: constants.SensitiveCategorySuicide, IsActive: true}
		svc := newTestService(nil, repo, nil, nil, nil, nil, nil)

		_, err := svc.UpdateSensitiveWord(ctxWithOperator(), 1, UpdateSensitiveWordRequest{
			Category: stringPtr("invalid"),
		})
		assertAppErrCode(t, err, "CONFIG_INVALID_CATEGORY")
	})

	t.Run("duplicate_on_update", func(t *testing.T) {
		repo := newMockSensitiveWordRepo()
		repo.items[1] = &entity.SensitiveWord{ID: 1, Word: "自杀", Category: constants.SensitiveCategorySuicide, IsActive: true}
		repo.updateErr = &pgconn.PgError{Code: "23505"}
		svc := newTestService(nil, repo, nil, nil, nil, nil, nil)

		_, err := svc.UpdateSensitiveWord(ctxWithOperator(), 1, UpdateSensitiveWordRequest{
			Word: stringPtr("duplicate"),
		})
		assertAppErrCodeConflict(t, err, "CONFIG_SENSITIVE_WORD_DUPLICATE")
	})
}

func TestDeleteSensitiveWord(t *testing.T) {
	t.Run("happy_path", func(t *testing.T) {
		repo := newMockSensitiveWordRepo()
		repo.items[1] = &entity.SensitiveWord{ID: 1, Word: "自杀", Category: constants.SensitiveCategorySuicide}
		svc := newTestService(nil, repo, nil, nil, nil, nil, nil)

		err := svc.DeleteSensitiveWord(ctxWithOperator(), 1)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if _, ok := repo.items[1]; ok {
			t.Error("expected item to be deleted")
		}
	})

	t.Run("not_found", func(t *testing.T) {
		repo := newMockSensitiveWordRepo()
		svc := newTestService(nil, repo, nil, nil, nil, nil, nil)

		err := svc.DeleteSensitiveWord(ctxWithOperator(), 999)
		assertAppErrCodeNotFound(t, err, "CONFIG_SENSITIVE_WORD_NOT_FOUND")
	})
}

// ============================================================================
// SafetyRule Tests
// ============================================================================

func TestCreateSafetyRule(t *testing.T) {
	t.Run("happy_path_replace", func(t *testing.T) {
		repo := newMockSafetyRuleRepo()
		svc := newTestService(nil, nil, repo, nil, nil, nil, nil)

		resp, err := svc.CreateSafetyRule(ctxWithOperator(), CreateSafetyRuleRequest{
			Name:        "诊断替换",
			Category:    constants.SafetyCategoryDiagnosis,
			Pattern:     `诊断\s*为`,
			Action:      entity.SafetyActionReplace,
			Replacement: "建议进一步检查",
			Description: "替换诊断表述",
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if resp.ID == 0 {
			t.Error("expected non-zero ID")
		}
		if resp.Action != entity.SafetyActionReplace {
			t.Errorf("expected action=replace, got %s", resp.Action)
		}
		if !resp.IsActive {
			t.Error("expected IsActive=true (default)")
		}
	})

	t.Run("happy_path_block", func(t *testing.T) {
		repo := newMockSafetyRuleRepo()
		svc := newTestService(nil, nil, repo, nil, nil, nil, nil)

		resp, err := svc.CreateSafetyRule(ctxWithOperator(), CreateSafetyRuleRequest{
			Name:     "处方拦截",
			Category: constants.SafetyCategoryPrescription,
			Pattern:  `开.*处方`,
			Action:   entity.SafetyActionBlock,
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if resp.Action != entity.SafetyActionBlock {
			t.Errorf("expected action=block, got %s", resp.Action)
		}
	})

	t.Run("invalid_pattern", func(t *testing.T) {
		repo := newMockSafetyRuleRepo()
		svc := newTestService(nil, nil, repo, nil, nil, nil, nil)

		_, err := svc.CreateSafetyRule(ctxWithOperator(), CreateSafetyRuleRequest{
			Name:     "bad pattern",
			Category: constants.SafetyCategoryDiagnosis,
			Pattern:  `[invalid regex`,
			Action:   entity.SafetyActionBlock,
		})
		assertAppErrCode(t, err, "CONFIG_INVALID_PATTERN")
	})

	t.Run("replace_without_replacement", func(t *testing.T) {
		repo := newMockSafetyRuleRepo()
		svc := newTestService(nil, nil, repo, nil, nil, nil, nil)

		_, err := svc.CreateSafetyRule(ctxWithOperator(), CreateSafetyRuleRequest{
			Name:     "诊断替换",
			Category: constants.SafetyCategoryDiagnosis,
			Pattern:  `诊断\s*为`,
			Action:   entity.SafetyActionReplace,
		})
		assertAppErrCode(t, err, "CONFIG_REPLACEMENT_REQUIRED")
	})

	t.Run("invalid_action", func(t *testing.T) {
		repo := newMockSafetyRuleRepo()
		svc := newTestService(nil, nil, repo, nil, nil, nil, nil)

		_, err := svc.CreateSafetyRule(ctxWithOperator(), CreateSafetyRuleRequest{
			Name:     "test",
			Category: constants.SafetyCategoryDiagnosis,
			Pattern:  `test`,
			Action:   "invalid",
		})
		assertAppErrCode(t, err, "CONFIG_INVALID_ACTION")
	})

	t.Run("empty_name", func(t *testing.T) {
		repo := newMockSafetyRuleRepo()
		svc := newTestService(nil, nil, repo, nil, nil, nil, nil)

		_, err := svc.CreateSafetyRule(ctxWithOperator(), CreateSafetyRuleRequest{
			Name:     "",
			Category: constants.SafetyCategoryDiagnosis,
			Pattern:  `test`,
			Action:   entity.SafetyActionBlock,
		})
		assertAppErrCode(t, err, "CONFIG_NAME_REQUIRED")
	})

	t.Run("empty_pattern", func(t *testing.T) {
		repo := newMockSafetyRuleRepo()
		svc := newTestService(nil, nil, repo, nil, nil, nil, nil)

		_, err := svc.CreateSafetyRule(ctxWithOperator(), CreateSafetyRuleRequest{
			Name:     "test",
			Category: constants.SafetyCategoryDiagnosis,
			Pattern:  "",
			Action:   entity.SafetyActionBlock,
		})
		assertAppErrCode(t, err, "CONFIG_PATTERN_REQUIRED")
	})

	t.Run("invalid_category", func(t *testing.T) {
		repo := newMockSafetyRuleRepo()
		svc := newTestService(nil, nil, repo, nil, nil, nil, nil)

		_, err := svc.CreateSafetyRule(ctxWithOperator(), CreateSafetyRuleRequest{
			Name:     "test",
			Category: "invalid",
			Pattern:  `test`,
			Action:   entity.SafetyActionBlock,
		})
		assertAppErrCode(t, err, "CONFIG_INVALID_CATEGORY")
	})

	t.Run("duplicate_name", func(t *testing.T) {
		repo := newMockSafetyRuleRepo()
		repo.createErr = &pgconn.PgError{Code: "23505"}
		svc := newTestService(nil, nil, repo, nil, nil, nil, nil)

		_, err := svc.CreateSafetyRule(ctxWithOperator(), CreateSafetyRuleRequest{
			Name:     "duplicate",
			Category: constants.SafetyCategoryDiagnosis,
			Pattern:  `test`,
			Action:   entity.SafetyActionBlock,
		})
		assertAppErrCodeConflict(t, err, "CONFIG_SAFETY_RULE_DUPLICATE")
	})
}

func TestUpdateSafetyRule(t *testing.T) {
	t.Run("happy_path", func(t *testing.T) {
		repo := newMockSafetyRuleRepo()
		repo.items[1] = &entity.SafetyRule{
			ID: 1, Name: "诊断替换", Category: constants.SafetyCategoryDiagnosis,
			Pattern: `诊断\s*为`, Action: entity.SafetyActionReplace,
			Replacement: "建议进一步检查", IsActive: true,
		}
		svc := newTestService(nil, nil, repo, nil, nil, nil, nil)

		resp, err := svc.UpdateSafetyRule(ctxWithOperator(), 1, UpdateSafetyRuleRequest{
			Name: stringPtr("诊断替换v2"),
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if resp.Name != "诊断替换v2" {
			t.Errorf("expected Name=诊断替换v2, got %s", resp.Name)
		}
	})

	t.Run("not_found", func(t *testing.T) {
		repo := newMockSafetyRuleRepo()
		svc := newTestService(nil, nil, repo, nil, nil, nil, nil)

		_, err := svc.UpdateSafetyRule(ctxWithOperator(), 999, UpdateSafetyRuleRequest{
			Name: stringPtr("test"),
		})
		assertAppErrCodeNotFound(t, err, "CONFIG_SAFETY_RULE_NOT_FOUND")
	})

	t.Run("invalid_merged_category", func(t *testing.T) {
		repo := newMockSafetyRuleRepo()
		repo.items[1] = &entity.SafetyRule{
			ID: 1, Name: "诊断替换", Category: constants.SafetyCategoryDiagnosis,
			Pattern: `诊断\s*为`, Action: entity.SafetyActionReplace,
			Replacement: "建议进一步检查", IsActive: true,
		}
		svc := newTestService(nil, nil, repo, nil, nil, nil, nil)

		_, err := svc.UpdateSafetyRule(ctxWithOperator(), 1, UpdateSafetyRuleRequest{
			Category: stringPtr("invalid"),
		})
		assertAppErrCode(t, err, "CONFIG_INVALID_CATEGORY")
	})

	t.Run("invalid_merged_pattern", func(t *testing.T) {
		repo := newMockSafetyRuleRepo()
		repo.items[1] = &entity.SafetyRule{
			ID: 1, Name: "诊断替换", Category: constants.SafetyCategoryDiagnosis,
			Pattern: `诊断\s*为`, Action: entity.SafetyActionReplace,
			Replacement: "建议进一步检查", IsActive: true,
		}
		svc := newTestService(nil, nil, repo, nil, nil, nil, nil)

		_, err := svc.UpdateSafetyRule(ctxWithOperator(), 1, UpdateSafetyRuleRequest{
			Pattern: stringPtr(`[invalid regex`),
		})
		assertAppErrCode(t, err, "CONFIG_INVALID_PATTERN")
	})

	t.Run("change_action_to_replace_without_replacement", func(t *testing.T) {
		repo := newMockSafetyRuleRepo()
		repo.items[1] = &entity.SafetyRule{
			ID: 1, Name: "拦截规则", Category: constants.SafetyCategoryDiagnosis,
			Pattern: `test`, Action: entity.SafetyActionBlock,
			Replacement: "", IsActive: true,
		}
		svc := newTestService(nil, nil, repo, nil, nil, nil, nil)

		// Change action from block to replace, but replacement is still empty
		_, err := svc.UpdateSafetyRule(ctxWithOperator(), 1, UpdateSafetyRuleRequest{
			Action: stringPtr(entity.SafetyActionReplace),
		})
		assertAppErrCode(t, err, "CONFIG_REPLACEMENT_REQUIRED")
	})

	t.Run("duplicate_on_update", func(t *testing.T) {
		repo := newMockSafetyRuleRepo()
		repo.items[1] = &entity.SafetyRule{
			ID: 1, Name: "诊断替换", Category: constants.SafetyCategoryDiagnosis,
			Pattern: `诊断\s*为`, Action: entity.SafetyActionReplace,
			Replacement: "建议进一步检查", IsActive: true,
		}
		repo.updateErr = &pgconn.PgError{Code: "23505"}
		svc := newTestService(nil, nil, repo, nil, nil, nil, nil)

		_, err := svc.UpdateSafetyRule(ctxWithOperator(), 1, UpdateSafetyRuleRequest{
			Name: stringPtr("duplicate"),
		})
		assertAppErrCodeConflict(t, err, "CONFIG_SAFETY_RULE_DUPLICATE")
	})
}

func TestDeleteSafetyRule(t *testing.T) {
	t.Run("happy_path", func(t *testing.T) {
		repo := newMockSafetyRuleRepo()
		repo.items[1] = &entity.SafetyRule{ID: 1, Name: "诊断替换", Category: constants.SafetyCategoryDiagnosis}
		svc := newTestService(nil, nil, repo, nil, nil, nil, nil)

		err := svc.DeleteSafetyRule(ctxWithOperator(), 1)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if _, ok := repo.items[1]; ok {
			t.Error("expected item to be deleted")
		}
	})

	t.Run("not_found", func(t *testing.T) {
		repo := newMockSafetyRuleRepo()
		svc := newTestService(nil, nil, repo, nil, nil, nil, nil)

		err := svc.DeleteSafetyRule(ctxWithOperator(), 999)
		assertAppErrCodeNotFound(t, err, "CONFIG_SAFETY_RULE_NOT_FOUND")
	})
}

// ============================================================================
// SafetyMessage Tests
// ============================================================================

func TestGetSafetyMessages(t *testing.T) {
	t.Run("happy_path_with_db_data", func(t *testing.T) {
		repo := newMockSafetyMessageRepo()
		repo.items = []*entity.SafetyMessage{
			{ID: 1, Type: entity.SafetyMessageTypeRejection, Content: "自定义拒绝话术", UpdatedAt: time.Now()},
			{ID: 2, Type: entity.SafetyMessageTypeEmergency, Content: "自定义紧急话术", UpdatedAt: time.Now()},
		}
		svc := newTestService(nil, nil, nil, nil, nil, repo, nil)

		resp, err := svc.GetSafetyMessages(ctxWithOperator())
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if resp.RejectionMessage != "自定义拒绝话术" {
			t.Errorf("expected custom rejection message, got %s", resp.RejectionMessage)
		}
		if resp.EmergencyMessage != "自定义紧急话术" {
			t.Errorf("expected custom emergency message, got %s", resp.EmergencyMessage)
		}
		// Unset types should use defaults
		if resp.SafetyWarningMessage != DefaultSafetyMessages.SafetyWarningMessage {
			t.Errorf("expected default safety warning, got %s", resp.SafetyWarningMessage)
		}
	})

	t.Run("empty_db_uses_defaults", func(t *testing.T) {
		repo := newMockSafetyMessageRepo()
		svc := newTestService(nil, nil, nil, nil, nil, repo, nil)

		resp, err := svc.GetSafetyMessages(ctxWithOperator())
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if resp.RejectionMessage != DefaultSafetyMessages.RejectionMessage {
			t.Errorf("expected default rejection message, got %s", resp.RejectionMessage)
		}
		if resp.SafetyWarningMessage != DefaultSafetyMessages.SafetyWarningMessage {
			t.Errorf("expected default safety warning, got %s", resp.SafetyWarningMessage)
		}
	})

	t.Run("repo_error", func(t *testing.T) {
		repo := newMockSafetyMessageRepo()
		repo.listErr = fmt.Errorf("db error")
		svc := newTestService(nil, nil, nil, nil, nil, repo, nil)

		_, err := svc.GetSafetyMessages(ctxWithOperator())
		if err == nil {
			t.Error("expected error, got nil")
		}
	})
}

func TestListSensitiveWords(t *testing.T) {
	t.Run("invalid_category", func(t *testing.T) {
		repo := newMockSensitiveWordRepo()
		svc := newTestService(nil, repo, nil, nil, nil, nil, nil)

		_, _, err := svc.ListSensitiveWords(
			ctxWithOperator(), "invalid", pagination.Params{Page: 1, PageSize: 10},
		)
		assertAppErrCode(t, err, "CONFIG_INVALID_CATEGORY")
	})
}

func TestListSafetyRules(t *testing.T) {
	t.Run("invalid_category", func(t *testing.T) {
		repo := newMockSafetyRuleRepo()
		svc := newTestService(nil, nil, repo, nil, nil, nil, nil)

		_, _, err := svc.ListSafetyRules(
			ctxWithOperator(), "invalid", pagination.Params{Page: 1, PageSize: 10},
		)
		assertAppErrCode(t, err, "CONFIG_INVALID_CATEGORY")
	})
}
