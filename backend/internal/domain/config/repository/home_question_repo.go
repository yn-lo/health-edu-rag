package repository

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"health-edu-rag/internal/domain/config/entity"
	"health-edu-rag/internal/platform/postgres"
)

type HomeQuestionRepo struct {
	pool *pgxpool.Pool
}

func NewHomeQuestionRepo(pool *pgxpool.Pool) *HomeQuestionRepo {
	return &HomeQuestionRepo{pool: pool}
}

// 只接受全院或问答首页可选的公开、启用科室，避免把私有科室的配置暴露给访客。
const availableScope = `($1::bigint IS NULL OR EXISTS (
	SELECT 1 FROM departments WHERE id = $1 AND is_public AND is_active
))`

func (r *HomeQuestionRepo) Get(ctx context.Context, departmentID *int64) (*entity.HomeQuestionConfig, error) {
	const q = `SELECT department_id, items, updated_at,
		department_id IS NULL AND items = '[
			{"text":"怎么查预约记录？","icon":"calendar","enabled":true},
			{"text":"复诊要带什么？","icon":"clipboard","enabled":true},
			{"text":"在哪里看检验报告？","icon":"report","enabled":true}
		]'::jsonb AND NOT EXISTS (
			SELECT 1 FROM config_audit_logs WHERE entity_type='home_questions' AND entity_id IS NULL
		)
		FROM home_question_configs
		WHERE (department_id = $1 OR department_id IS NULL) AND ` + availableScope + `
		ORDER BY department_id NULLS LAST LIMIT 1`
	var c entity.HomeQuestionConfig
	err := postgres.Q(ctx, r.pool).QueryRow(ctx, q, departmentID).Scan(
		&c.DepartmentID, &c.Items, &c.UpdatedAt, &c.OriginalDefaults)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("read home questions: %w", err)
	}
	return &c, nil
}

// nil 删除科室覆盖，非 nil（包括空数组）保存独立配置。
func (r *HomeQuestionRepo) Save(ctx context.Context, departmentID *int64, items []entity.HomeQuestion) error {
	db := postgres.Q(ctx, r.pool)
	if items == nil {
		const dropOverride = `DELETE FROM home_question_configs WHERE department_id = $1 AND ` + availableScope
		_, err := db.Exec(ctx, dropOverride, departmentID)
		return err
	}
	const q = `INSERT INTO home_question_configs (department_id, items)
		SELECT $1::bigint, $2::jsonb WHERE ` + availableScope + `
		ON CONFLICT (department_id) DO UPDATE SET items = excluded.items, updated_at = now()`
	_, err := db.Exec(ctx, q, departmentID, items)
	return err
}
