// Package tokenbudget 统一模型配置、检索预算和出站请求的输入上限。
package tokenbudget

import (
	"errors"
	"math"
	"unicode"

	"health-edu-rag/internal/shared/constants"
)

// InputLimit 未声明窗口时返回 0，保留服务方原有行为。三个本地字段不发送给模型。
func InputLimit(params map[string]any) (int, error) {
	_, window := params["context_window"]
	_, input := params["input_token_limit"]
	_, reserve := params["output_token_reserve"]
	if !window && !input && !reserve {
		return 0, nil
	}
	total := count(params["context_window"])
	maximum := count(params["input_token_limit"])
	output := count(params["output_token_reserve"])
	if total == 0 || maximum == 0 || output == 0 {
		return 0, errors.New("总窗口、输入上限和输出预留须同时填写正整数或全部留空")
	}
	if maximum > total {
		return 0, errors.New("输入上限不能超过总窗口")
	}
	available := min(maximum, total-output)
	if available < constants.MinGenerationTokenBudget {
		return 0, errors.New("扣除输出预留后可用输入至少需 8192 Token")
	}
	if maxOutput, ok := params["max_tokens"]; ok && (count(maxOutput) == 0 || count(maxOutput) > output) {
		return 0, errors.New("单次回复上限须为正整数且不超过输出预留")
	}
	return available, nil
}

func count(value any) int {
	n, ok := value.(float64)
	if !ok || n < 1 || n > math.MaxInt32 || math.Trunc(n) != n {
		return 0
	}
	return int(n)
}

// Estimate 估算文本的 token 数。
// ponytail: 真实 tokenizer 需依赖 tiktoken-go（引入新依赖），折中；
// 当前按字符类别加权近似——中文 1.5 token/字符（实际均值 1-2）、英文 0.25 token/字符（4 字符≈1 token）、
// 数字与符号 0.5 token/字符、空格不计。中文场景比 utf8.RuneCountInString/2 更接近实际，避免超长上下文突破 LLM 窗口。
// 上限——仍是估算，极端文本（混合未登录词、罕见 Unicode）可能偏差；
// 升级路径：阶段 2 接入 tiktoken-go 后改为精确估算。
func Estimate(text string) int {
	var tokens float64
	for _, r := range text {
		switch {
		case unicode.Is(unicode.Han, r):
			tokens += 1.5
		case unicode.IsLetter(r):
			tokens += 0.25
		case unicode.IsDigit(r):
			tokens += 0.5
		case unicode.IsSpace(r):
			// 空格不计
		default:
			tokens += 0.5
		}
	}
	return int(math.Ceil(tokens))
}
