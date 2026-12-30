package service

import "testing"

func TestValidateChatWindow(t *testing.T) {
	p := map[string]any{"context_window": 131072.}
	if validateChatParams(p) == nil {
		t.Fatal("partial window accepted")
	}
	p["input_token_limit"] = 130048.
	p["output_token_reserve"] = 32768.
	p["max_tokens"] = 32769.
	if validateChatParams(p) == nil {
		t.Fatal("output limit larger than reserve")
	}
	p["max_tokens"] = 32768.
	if err := validateChatParams(p); err != nil {
		t.Fatal(err)
	}
}
