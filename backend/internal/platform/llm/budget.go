package llm

import (
	"errors"

	"github.com/sashabaranov/go-openai"

	"health-edu-rag/internal/shared/tokenbudget"
)

// InputBudget 预留所有同级和备用模型的回复空间。切换服务时不能截断已选取的资料。
func (c *Client) InputBudget(limit int) (int, error) {
	for _, provider := range c.allClients() {
		n, err := tokenbudget.InputLimit(provider.params)
		if err != nil {
			return 0, err
		}
		if n > 0 {
			limit = min(limit, n)
		}
	}
	return limit, nil
}

func (sc *SwappableClient) InputBudget(limit int) (int, error) {
	return sc.Load().InputBudget(limit)
}

// 发送前以当前模型和实际消息重新检查。包括热切换、脱敏后的文本及结构化输出协议。
func (c *Client) checkInput(messages []openai.ChatCompletionMessage, schema string) error {
	limit, err := tokenbudget.InputLimit(c.params)
	if err != nil || limit == 0 {
		return err
	}
	const messageOverhead = 8
	used := tokenbudget.Estimate(schema)
	for _, m := range messages {
		used += messageOverhead + tokenbudget.Estimate(m.Content)
	}
	if used > limit {
		return errors.New("estimated input exceeds model token budget")
	}
	return nil
}
