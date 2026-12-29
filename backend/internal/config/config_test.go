package config

import "testing"

func TestChatClarificationConfig(t *testing.T) {
	t.Chdir(t.TempDir())
	for _, tc := range []struct {
		value   string
		enabled bool
	}{{"", false}, {"true", true}, {"false", false}} {
		t.Setenv("HEALTH_EDU_RAG_CHAT_CLARIFICATION_ENABLED", tc.value)
		cfg, err := Load()
		if err != nil {
			t.Fatal(err)
		}
		if cfg.Chat.ClarificationEnabled != tc.enabled {
			t.Errorf("clarification_enabled (%q) = %t", tc.value, cfg.Chat.ClarificationEnabled)
		}
	}
}
