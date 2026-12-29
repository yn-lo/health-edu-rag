package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"health-edu-rag/internal/domain/config/entity"
	"health-edu-rag/internal/domain/config/repository"
	"health-edu-rag/internal/shared/constants"
	"health-edu-rag/internal/shared/contextkeys"
	apperrors "health-edu-rag/internal/shared/errors"
)

const (
	maxHomeQuestions  = 3
	maxQuestionLength = 30
)

type HomeTopicReader interface {
	HomeTopics(ctx context.Context, dept *int64, limit int) ([]string, error)
}

type HomeQuestionInput struct {
	Text    string `json:"text"`
	Icon    string `json:"icon"`
	Enabled *bool  `json:"enabled"`
}

type UpdateHomeQuestionsRequest struct {
	Inherit bool                `json:"inherit"`
	Items   []HomeQuestionInput `json:"items"`
}

type HomeQuestionsResponse struct {
	Inherited bool                  `json:"inherited"`
	Items     []entity.HomeQuestion `json:"items"`
	UpdatedAt time.Time             `json:"updated_at"`
}

func checkQuestionScope(ctx context.Context, departmentID *int64) error {
	role := contextkeys.FromCtx(ctx, contextkeys.UserRole)
	dept, _ := ctx.Value(contextkeys.DeptID).(int64)
	if role == constants.RoleSuperAdmin ||
		(role == constants.RoleDeptAdmin && dept > 0 && departmentID != nil && *departmentID == dept) {
		return nil
	}
	return apperrors.Forbidden("FORBIDDEN", "只能管理本科室的首页推荐问题")
}

func (s *ConfigService) readHomeQuestions(
	ctx context.Context, departmentID *int64, public bool,
) (*HomeQuestionsResponse, error) {
	c, err := s.homeQuestionRepo.Get(ctx, departmentID)
	if errors.Is(err, repository.ErrNotFound) {
		return nil, apperrors.NotFound("CONFIG_SCOPE_UNAVAILABLE", "找不到该范围的推荐问题配置")
	}
	if err != nil {
		return nil, fmt.Errorf("get home questions: %w", err)
	}
	// 初始办事示例没有可靠来源。按当前科室生成问题，不改写管理员配置或显式空列表。
	if c.OriginalDefaults {
		titles, err := s.topics.HomeTopics(ctx, departmentID, maxHomeQuestions)
		if err != nil {
			return nil, fmt.Errorf("list recommended topics: %w", err)
		}
		c.Items = make([]entity.HomeQuestion, 0, len(titles))
		for _, title := range titles {
			c.Items = append(c.Items, entity.HomeQuestion{
				Text: "《" + strings.TrimSpace(title) + "》讲了哪几点？", Icon: "clipboard", Enabled: true,
			})
		}
	}
	inherited := departmentID != nil && c.DepartmentID == nil
	items := make([]entity.HomeQuestion, 0, len(c.Items))
	for _, item := range c.Items {
		// 患者和继承全院设置的科室只能看到已启用的问题。
		if item.Enabled || (!public && !inherited) {
			items = append(items, item)
		}
	}
	return &HomeQuestionsResponse{Inherited: inherited, Items: items, UpdatedAt: c.UpdatedAt}, nil
}

func (s *ConfigService) PublicHomeQuestions(ctx context.Context, departmentID *int64) ([]entity.HomeQuestion, error) {
	c, err := s.readHomeQuestions(ctx, departmentID, true)
	if err != nil {
		return nil, err
	}
	return c.Items, nil
}

func (s *ConfigService) GetHomeQuestions(ctx context.Context, departmentID *int64) (*HomeQuestionsResponse, error) {
	if err := checkQuestionScope(ctx, departmentID); err != nil {
		return nil, err
	}
	return s.readHomeQuestions(ctx, departmentID, false)
}

func (req UpdateHomeQuestionsRequest) questions(departmentID *int64) ([]entity.HomeQuestion, error) {
	if req.Inherit {
		if departmentID == nil || req.Items != nil {
			return nil, apperrors.Validation("CONFIG_INVALID_INHERIT", "仅科室可恢复继承，且不能同时指定问题")
		}
		return nil, nil
	}
	if req.Items == nil || len(req.Items) > maxHomeQuestions {
		return nil, apperrors.Validation("CONFIG_INVALID_QUESTIONS", "请提供问题列表，最多 3 条")
	}
	seen := make(map[string]bool)
	items := make([]entity.HomeQuestion, 0, len(req.Items))
	for _, input := range req.Items {
		text := strings.TrimSpace(input.Text)
		if text == "" || utf8.RuneCountInString(text) > maxQuestionLength ||
			strings.IndexFunc(text, unicode.IsControl) >= 0 {
			return nil, apperrors.Validation("CONFIG_INVALID_QUESTION", "问题须为 1 至 30 个字符的单行文字")
		}
		if seen[text] {
			return nil, apperrors.Validation("CONFIG_DUPLICATE_QUESTION", "问题不能重复")
		}
		seen[text] = true
		switch input.Icon {
		case "calendar", "clipboard", "report", "heart", "pill", "message":
		default:
			return nil, apperrors.Validation("CONFIG_INVALID_ICON", "请选择内置图标")
		}
		if input.Enabled == nil {
			return nil, apperrors.Validation("CONFIG_INVALID_QUESTION", "请指定问题是否启用")
		}
		items = append(items, entity.HomeQuestion{Text: text, Icon: input.Icon, Enabled: *input.Enabled})
	}
	return items, nil
}

func (s *ConfigService) UpdateHomeQuestions(
	ctx context.Context, departmentID *int64, req UpdateHomeQuestionsRequest,
) (*HomeQuestionsResponse, error) {
	if err := checkQuestionScope(ctx, departmentID); err != nil {
		return nil, err
	}
	items, err := req.questions(departmentID)
	if err != nil {
		return nil, err
	}
	var result *HomeQuestionsResponse
	err = s.withTx(ctx, func(ctx context.Context) error {
		if err := s.homeQuestionRepo.Save(ctx, departmentID, items); err != nil {
			return fmt.Errorf("save home questions: %w", err)
		}
		var readErr error
		result, readErr = s.readHomeQuestions(ctx, departmentID, false)
		return readErr
	})
	if err != nil {
		return nil, err
	}
	s.audit(ctx, entity.AuditActionUpdate, entity.AuditEntityHomeQuestions, departmentID,
		"inherit", req.Inherit, "items", items)
	return result, nil
}
