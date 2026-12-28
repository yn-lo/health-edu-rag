package service

import (
	"context"
	"errors"
	"strings"
	"testing"

	"health-edu-rag/internal/domain/config/entity"
	"health-edu-rag/internal/domain/config/repository"
	"health-edu-rag/internal/shared/constants"
	"health-edu-rag/internal/shared/contextkeys"
)

type questionStore struct {
	config entity.HomeQuestionConfig
	err    error
}

func (r *questionStore) Get(context.Context, *int64) (*entity.HomeQuestionConfig, error) {
	return &r.config, r.err
}

func (r *questionStore) Save(_ context.Context, dept *int64, items []entity.HomeQuestion) error {
	r.config = entity.HomeQuestionConfig{DepartmentID: dept, Items: items}
	return r.err
}

func TestHomeQuestionValidation(t *testing.T) {
	enabled := true
	valid := HomeQuestionInput{Text: "示例", Icon: "heart", Enabled: &enabled}
	tooMany := make([]HomeQuestionInput, 0, maxHomeQuestions+1)
	for _, text := range []string{"甲", "乙", "丙", "丁"} {
		tooMany = append(tooMany, HomeQuestionInput{Text: text, Icon: valid.Icon, Enabled: &enabled})
	}
	for name, req := range map[string]UpdateHomeQuestionsRequest{
		"missing":   {},
		"conflict":  {Inherit: true, Items: []HomeQuestionInput{}},
		"limit":     {Items: tooMany},
		"repeat":    {Items: []HomeQuestionInput{valid, {Text: " 示例 ", Icon: "pill", Enabled: &enabled}}},
		"empty":     {Items: []HomeQuestionInput{{Text: "  ", Icon: "pill", Enabled: &enabled}}},
		"length":    {Items: []HomeQuestionInput{{Text: strings.Repeat("问", maxQuestionLength+1), Icon: "pill", Enabled: &enabled}}},
		"multiline": {Items: []HomeQuestionInput{{Text: "问题\n二", Icon: "pill", Enabled: &enabled}}},
		"icon":      {Items: []HomeQuestionInput{{Text: "问题", Icon: "script", Enabled: &enabled}}},
		"enabled":   {Items: []HomeQuestionInput{{Text: "问题", Icon: "message"}}},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := req.questions(int64Ptr(1)); err == nil {
				t.Fatal("invalid update accepted")
			}
		})
	}
}

func TestHomeQuestionAdminScopeAndAudit(t *testing.T) {
	store := &questionStore{}
	audit := newMockAuditLogRepo()
	s := &ConfigService{homeQuestionRepo: store, auditLogRepo: audit}
	ctx := context.WithValue(ctxWithOperator(), contextkeys.UserRole, constants.RoleDeptAdmin)
	own := int64Ptr(1)
	update := UpdateHomeQuestionsRequest{Items: []HomeQuestionInput{}}
	_, err := s.UpdateHomeQuestions(ctx, own, update)
	assertAppErrCodeWithHTTP(t, err, "FORBIDDEN", 403)
	ctx = context.WithValue(ctx, contextkeys.DeptID, *own)
	for _, id := range []*int64{nil, int64Ptr(2)} {
		_, err = s.GetHomeQuestions(ctx, id)
		assertAppErrCodeWithHTTP(t, err, "FORBIDDEN", 403)
		_, err = s.UpdateHomeQuestions(ctx, id, update)
		assertAppErrCodeWithHTTP(t, err, "FORBIDDEN", 403)
	}
	if _, err = s.UpdateHomeQuestions(ctx, own, update); err != nil {
		t.Fatal(err)
	}
	if len(audit.logs) != 1 || *audit.logs[0].EntityID != *own || audit.logs[0].EntityType != entity.AuditEntityHomeQuestions {
		t.Fatalf("unexpected audit entries: %+v", audit.logs)
	}
	store.err = repository.ErrNotFound
	_, err = s.PublicHomeQuestions(ctx, own)
	assertAppErrCodeNotFound(t, err, "CONFIG_SCOPE_UNAVAILABLE")
	store.err = errors.New("database unavailable")
	if _, err = s.UpdateHomeQuestions(ctx, own, update); !errors.Is(err, store.err) || len(audit.logs) != 1 {
		t.Fatal("failed write must return the error without an audit entry")
	}
}
