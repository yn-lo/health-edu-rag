package llm

import (
	"strings"
	"testing"

	"github.com/sashabaranov/go-openai"
)

func TestInputBudgetTracksWholePoolAndSwap(t *testing.T) {
	primary := &Client{params: map[string]any{"context_window": 131072., "input_token_limit": 130048., "output_token_reserve": 32768.}}
	backup := &Client{params: map[string]any{"context_window": 32768., "input_token_limit": 24576., "output_token_reserve": 16384.}}
	primary.fallbacks = []*Client{backup}
	sc := NewSwappableClient(primary)
	if n, err := sc.InputBudget(32768); err != nil || n != 16384 {
		t.Fatal(n, err)
	}
	sc.Swap(&Client{params: primary.params})
	if n, err := sc.InputBudget(32768); err != nil || n != 32768 {
		t.Fatal(n, err)
	}
	if n, err := sc.InputBudget(131072); err != nil || n != 98304 {
		t.Fatal(n, err)
	}
	messages := []openai.ChatCompletionMessage{{Role: "user", Content: strings.Repeat("问", 10000)}}
	if err := backup.checkInput(messages, ""); err != nil {
		t.Fatal(err)
	}
	if err := backup.checkInput(messages, strings.Repeat("字", 1000)); err == nil {
		t.Fatal("schema excluded")
	}
	if err := primary.checkInput(messages, ""); err != nil {
		t.Fatal(err)
	}
	if req := primary.chatRequest("model", messages); req.MaxTokens != 0 {
		t.Fatal("reserve changed output protocol")
	}
}
