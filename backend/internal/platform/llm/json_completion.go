package llm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/sashabaranov/go-openai"
)

var ErrJSONTruncated = errors.New("json completion: incomplete response (length)")

// JSONCompleter 一次性（非流式）结构化输出能力。
// 供上层适配器实现"结构化审查"协议：由适配器负责提示词与结果解析，platform 只负责请求与超时。
type JSONCompleter interface {
	CompleteJSON(ctx context.Context, systemPrompt, userContent string, timeout time.Duration,
		schema string, history ...Message) (string, error)
}

// judgeTemperature 判定/审查类任务的采样温度。
// CompleteJSON 仅服务意图/风险判定（adapter.LLMAssessor）与答案审核（LLMOutputReviewer），
// 这类任务要求可复现、稳定的结构化输出，故锁定低温，覆盖 provider 的全局温度；
// 答案生成走 StreamChat，仍使用 provider 配置的温度，不受此影响。
const judgeTemperature = 0.1

// CompleteJSON 以 JSON 输出模式调用对话模型，返回响应原文。schema 非空时请求严格 JSON Schema。
// 超时优先取调用方传入值；<=0 时使用客户端自身配置的超时（由 HTTP 层兜底）。
// 未配置（API Key 缺失）时返回 ErrNotConfigured，调用方按不可用降级。
// history 与 userContent 都承载患者来源文本，出站前逐条做 PII 脱敏。
// 单次失败按"同 provider 重试 + 主备切换"策略处理（判定不可用会直接影响安全审查，必须有冗余）。
func (c *Client) CompleteJSON(
	ctx context.Context, systemPrompt, userContent string, timeout time.Duration, schema string, history ...Message,
) (string, error) {
	return withFailover(ctx, c, func(cc *Client) (string, error) {
		return cc.completeJSONOne(ctx, systemPrompt, userContent, timeout, schema, history...)
	})
}

func responseFormat(schema string) *openai.ChatCompletionResponseFormat {
	format := &openai.ChatCompletionResponseFormat{Type: openai.ChatCompletionResponseFormatTypeJSONObject}
	if schema != "" {
		format.Type = openai.ChatCompletionResponseFormatTypeJSONSchema
		format.JSONSchema = &openai.ChatCompletionResponseFormatJSONSchema{
			Name: "decision", Strict: true, Schema: json.RawMessage(schema)}
	}
	return format
}

// completeJSONOne 用本客户端完成一次结构化输出调用。
func (c *Client) completeJSONOne(
	ctx context.Context, systemPrompt, userContent string, timeout time.Duration, schema string, history ...Message,
) (string, error) {
	if c == nil || c.chat == nil {
		return "", ErrNotConfigured
	}
	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	msgs := buildChatMessages(sanitizeChatRequest(ChatRequest{
		SystemPrompt: systemPrompt, History: history, UserMessage: userContent,
	}))
	// 与流式回答共享供应商参数，仅覆盖输出格式和温度。
	req := c.chatRequest(c.cfg.ChatModel, msgs)
	req.ResponseFormat = responseFormat(schema)
	// 判定/审查任务锁定低温，保证结构化输出与风险判定的确定性。
	req.Temperature = judgeTemperature
	if err := c.checkInput(req.Messages, schema); err != nil {
		return "", err
	}
	resp, err := c.chat.CreateChatCompletion(ctx, req)
	if err != nil {
		return "", fmt.Errorf("json completion: %w", err)
	}
	if len(resp.Choices) == 0 {
		return "", errors.New("json completion: empty choices")
	}
	if resp.Choices[0].FinishReason == openai.FinishReasonLength {
		return "", ErrJSONTruncated
	}
	if resp.Choices[0].FinishReason != openai.FinishReasonStop {
		return "", fmt.Errorf("json completion: incomplete response (%s)", resp.Choices[0].FinishReason)
	}
	slog.InfoContext(ctx, "chat: decision model", "model", resp.Model, "pool_slot", c.poolSlot,
		"total_tokens", resp.Usage.TotalTokens, "enable_thinking", c.params["enable_thinking"],
		"reasoning_received", resp.Choices[0].Message.ReasoningContent != "")
	return resp.Choices[0].Message.Content, nil
}

// CompleteJSON 委托给当前客户端。未配置时返回 ErrNotConfigured。
func (sc *SwappableClient) CompleteJSON(
	ctx context.Context, systemPrompt, userContent string, timeout time.Duration, schema string, history ...Message,
) (string, error) {
	if c := sc.Load(); c != nil {
		return c.CompleteJSON(ctx, systemPrompt, userContent, timeout, schema, history...)
	}
	return "", ErrNotConfigured
}

// 编译期断言：SwappableClient 实现结构化输出接口。
var _ JSONCompleter = (*SwappableClient)(nil)
