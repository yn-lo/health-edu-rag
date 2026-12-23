package llm

import "testing"

func TestFilterAndToolsCannotEndAnAnswer(t *testing.T) {
	if ok, truncated := classifyFinishReason("content_filter"); ok || !truncated {
		t.Fatal("filtered text admitted")
	}
	if ok, truncated := classifyFinishReason("tool_calls"); ok || !truncated {
		t.Fatal("tool result admitted")
	}
	if ok, truncated := classifyFinishReason("unknown"); ok || !truncated {
		t.Fatal("unknown finish admitted")
	}
}
