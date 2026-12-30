package adapter

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"health-edu-rag/internal/domain/config/entity"

	"health-edu-rag/internal/platform/llm"
)

// TestBuildSwappableClients 构造 3 个 SwappableClient（初始均未配置）。
func TestBuildSwappableClients(t *testing.T) {
	sc := BuildSwappableClients()
	if sc.Chat == nil || sc.Embed == nil || sc.Rerank == nil {
		t.Error("BuildSwappableClients() returned nil field")
	}
	// 初始状态应该是未配置
	if sc.Chat.IsReady() {
		t.Error("BuildSwappableClients() Chat should not be ready initially")
	}
}

// TestSwappableClients_AsInterfaces 验证 SwappableClient 可以赋值给接口变量。
func TestSwappableClients_AsInterfaces(t *testing.T) {
	sc := llm.NewSwappableClient(nil)

	// 应该可以赋值给接口——编译期断言
	var _ llm.Streamer = sc
	var _ llm.Embedder = sc
	var _ llm.Reranker = sc
	var _ llm.JSONCompleter = sc
}

// TestSwappableClients_SwapEachCapability 验证 SwappableClients 可以独立 Swap 每个能力。
func TestSwappableClients_SwapEachCapability(t *testing.T) {
	sc := BuildSwappableClients()

	// Swap nil 不应 panic
	sc.Chat.Swap(nil)
	sc.Embed.Swap(nil)
	sc.Rerank.Swap(nil)

	if sc.Chat.IsReady() {
		t.Error("Chat should not be ready after Swap(nil)")
	}
}

func TestChatPoolOnlyGroupsPrimaryPeers(t *testing.T) {
	configs := make([]providerClient, 0, 6)
	for i := range 6 {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			fmt.Fprintf(w, `{"choices":[{"finish_reason":"stop","message":{"content":"%d"}}]}`, i)
		}))
		t.Cleanup(server.Close)
		p := &entity.AIProvider{APIURL: "https://primary.example", ModelName: "primary"}
		switch i {
		case 1:
			p.Priority = 10
		case 2:
			p.APIURL = "https://other.example"
		case 3:
			p.ModelName = "other"
		case 4:
			p.IsFullURL = true
		}
		c := llm.NewClientFromProvider("llm", server.URL, "test-key", p.ModelName, time.Second, nil, false)
		configs = append(configs, providerClient{p: p, c: c})
	}
	pool := buildChatPool(configs)
	for _, want := range []string{"0", "5", "0", "5"} {
		got, err := pool.CompleteJSON(context.Background(), "sys", "test", time.Second, "")
		if err != nil || got != want {
			t.Fatalf("got %s %v, want %s", got, err, want)
		}
	}
}
