package service

import (
	"context"
	"slices"

	"health-edu-rag/internal/shared/constants"
	"health-edu-rag/internal/shared/pagination"
	"health-edu-rag/internal/shared/rag"
)

// sensitiveWordsPageSize 敏感词/安全规则分页查询的单页大小。
const sensitiveWordsPageSize = 100

type SafetyPolicyWords struct {
	Source string   `json:"source"`
	Words  []string `json:"words"`
}

type SafetyPolicyInputWords struct {
	Suicide   SafetyPolicyWords `json:"suicide"`
	Emergency SafetyPolicyWords `json:"emergency"`
	Injection SafetyPolicyWords `json:"injection"`
}

type SafetyPolicyOutputRule struct {
	Category    string `json:"category"`
	Pattern     string `json:"pattern"`
	Action      string `json:"action"`
	Replacement string `json:"replacement"`
	Source      string `json:"source"` // "database" 或 "hardcoded"
}

type SafetyPolicyResponse struct {
	InputSensitiveWords SafetyPolicyInputWords   `json:"input_sensitive_words"`
	OutputRules         []SafetyPolicyOutputRule `json:"output_rules"`
	Messages            SafetyMessagesResponse   `json:"messages"`
}

// GetSafetyPolicy 返回实际运行的安全策略：各类别空配置使用默认敏感词，inactive 内容不生效。
// 自定义规则与内置规则叠加，不能关闭基础保护。
func (s *ConfigService) GetSafetyPolicy(ctx context.Context) (*SafetyPolicyResponse, error) {
	wordSets, err := s.safetyPolicyWords(ctx)
	if err != nil {
		return nil, err
	}
	// 安全规则同样分页读取全量：只取第一页会在规则超过单页上限时静默丢弃，
	// 导致运行中的输出审查与展示策略不一致（P2）。
	var outputRules []SafetyPolicyOutputRule
	for page := 1; ; page++ {
		rules, total, err := s.ListSafetyRules(ctx, "", pagination.Params{Page: page, PageSize: sensitiveWordsPageSize})
		if err != nil {
			return nil, err
		}
		for _, rule := range rules {
			if rule.IsActive {
				outputRules = append(outputRules, SafetyPolicyOutputRule{
					Category: rule.Category, Pattern: rule.Pattern, Action: rule.Action,
					Replacement: rule.Replacement, Source: "database",
				})
			}
		}
		if int64(page*sensitiveWordsPageSize) >= total || len(rules) == 0 {
			break
		}
	}
	for _, r := range rag.FallbackOutputRules() {
		outputRules = append(outputRules, SafetyPolicyOutputRule{
			Category: r.Category, Pattern: r.Pattern, Action: r.Action,
			Replacement: r.Replacement, Source: "hardcoded",
		})
	}
	messages, err := s.GetSafetyMessages(ctx)
	if err != nil {
		return nil, err
	}
	return &SafetyPolicyResponse{
		InputSensitiveWords: SafetyPolicyInputWords{
			Suicide:   wordSets[constants.SensitiveCategorySuicide],
			Emergency: wordSets[constants.SensitiveCategoryEmergency],
			Injection: wordSets[constants.SensitiveCategoryInjection],
		},
		OutputRules: outputRules,
		Messages:    *messages,
	}, nil
}

func (s *ConfigService) safetyPolicyWords(ctx context.Context) (map[string]SafetyPolicyWords, error) {
	defaults := rag.DefaultSensitiveWords()
	defaultSafetyPolicyWords := map[string][]string{
		constants.SensitiveCategorySuicide:   defaults.Suicide,
		constants.SensitiveCategoryEmergency: defaults.Emergency,
		constants.SensitiveCategoryInjection: defaults.Injection,
	}
	wordSets := make(map[string]SafetyPolicyWords, 3)
	for _, category := range []string{
		constants.SensitiveCategorySuicide,
		constants.SensitiveCategoryEmergency,
		constants.SensitiveCategoryInjection,
	} {
		words := []string{}
		for page := 1; ; page++ {
			list, total, err := s.ListSensitiveWords(
				ctx, category, pagination.Params{Page: page, PageSize: sensitiveWordsPageSize},
			)
			if err != nil {
				return nil, err
			}
			for _, word := range list {
				if word.IsActive {
					words = append(words, word.Word)
				}
			}
			if int64(page*sensitiveWordsPageSize) >= total || len(list) == 0 {
				break
			}
		}
		if len(words) == 0 {
			wordSets[category] = SafetyPolicyWords{Source: "default", Words: defaultSafetyPolicyWords[category]}
		} else {
			for _, word := range defaultSafetyPolicyWords[category] {
				if !slices.Contains(words, word) {
					words = append(words, word)
				}
			}
			wordSets[category] = SafetyPolicyWords{Source: "database", Words: words}
		}
	}
	return wordSets, nil
}
