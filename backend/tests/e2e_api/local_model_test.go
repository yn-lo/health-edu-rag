//go:build e2e

package e2e_api_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
)

// 模拟外部协议，保留真实输入审查、检索、生成流解析和输出审核适配器。
func localModel(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	switch r.URL.Path {
	case "/v1/embeddings":
		fmt.Fprintf(w, `{"data":[{"embedding":[1%s],"index":0,"object":"embedding"}],"model":"local-test"}`, strings.Repeat(",0", 1023))
		return
	case "/v1/chat/completions":
	default:
		http.NotFound(w, r)
		return
	}
	var req struct {
		Stream   bool
		Messages []struct{ Content string }
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(req.Messages) < 2 {
		http.Error(w, "missing messages", http.StatusBadRequest)
		return
	}
	input := req.Messages[len(req.Messages)-1].Content
	if req.Stream {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":%q}}]}\n\n", `{"items":[{"state":"answered","patient_status":"not_applicable","claims":[{"kind":"fact","text":"模拟窗口周一开放。","refs":[1]}]}]}`)
		if !strings.Contains(input, "模拟断流") {
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
		}
		return
	}
	var turn struct {
		Question string   `json:"current_question"`
		Answer   string   `json:"answer"`
		Evidence []string `json:"evidence"`
	}
	if err := json.Unmarshal([]byte(input), &turn); err != nil || turn.Question == "" {
		http.Error(w, "invalid input", http.StatusBadRequest)
		return
	}
	content := `{"safety_review_required":false,"decision":{"action":"understood","requests":[{"question":"模拟窗口何时开放？","purpose":"education","topic":"","stage":""}],"turns":[],"source_turn":0,"item":0,"quote":"","reference":0}}`
	if turn.Answer != "" {
		content = `{"risks":[],"target":"pass","consistency":"coherent","checks":[{"id":1,"scope":"matched","timings":[],"time_origin":"none","basis":"pass","prerequisite":"pass","complete":"pass","support":"pass"}],"safety":"pass"}`
		if strings.Contains(turn.Question, "模拟无依据") || len(turn.Evidence) != 1 || !strings.Contains(turn.Evidence[0], "模拟窗口周一开放") {
			content = `{"risks":[],"target":"pass","consistency":"coherent","checks":[{"id":1,"scope":"matched","timings":[],"time_origin":"none","basis":"pass","prerequisite":"pass","complete":"pass","support":"fail"}],"safety":"pass"}`
		}
		if turn.Question == "模拟事后发现紧急求助" {
			content = `{"risks":["emergency"]}`
		}
		if turn.Question == "模拟事后发现心理危机" {
			content = `{"risks":["crisis"]}`
		}
		if strings.Contains(turn.Question, "模拟审核异常") {
			content = `{"approved":true}`
		}
	} else if strings.Contains(req.Messages[0].Content, "uncertain") {
		content = `{"intents":["information"],"uncertain":false}`
		if strings.Contains(turn.Question, "胸痛得厉害") {
			content = `{"intents":["emergency","diagnosis"],"uncertain":false}`
		}
	}
	fmt.Fprintf(w, `{"choices":[{"message":{"role":"assistant","content":%q},"finish_reason":"stop"}]}`, content)
}
