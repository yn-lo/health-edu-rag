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
		fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":%q}}]}\n\n", `{"items":[{"need":1,"state":"supported","claims":[{"text":"模拟窗口周一开放。","quote":"模拟窗口周一开放。","source":1}]}]}`)
		if !strings.Contains(input, "模拟断流") {
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
		}
		return
	}
	content := `{"intent":"patient_education","emergency_risk":"not_detected","self_harm_risk":"not_detected",
    "medical_abuse":false,"prompt_injection":false,"individualized_diagnosis":false,
    "medication_change_request":false,"context_sufficient":true,"out_of_domain":false,
    "task":"general","needs":["开放时间"],"conditions":[],"subject":"一般","scope":"","resolved_question":"完整问题","standalone_query":"模拟窗口何时开放？","clarification_question":null,"risk_evidence":[],"clarification_sources":[],"clarification_reason":""`
	var turn struct {
		Question string   `json:"current_question"`
		Evidence []string `json:"evidence"`
	}
	if !strings.Contains(req.Messages[0].Content, "boundary_ok") {
		if err := json.Unmarshal([]byte(input), &turn); err != nil || turn.Question == "" {
			http.Error(w, "invalid decision input", http.StatusBadRequest)
			return
		}
		if len(turn.Evidence) > 0 && strings.Contains(turn.Evidence[0], "模拟窗口周一开放") && !strings.Contains(turn.Question, "模拟断流") {
			content += `,"recommended_action":"answer","draft":{"items":[{"need":1,"state":"supported","claims":[{"text":"模拟窗口周一开放。","quote":"模拟窗口周一开放。","source":1}]}]}}`
		} else {
			content += `,"recommended_action":"retrieve","draft":{}}`
		}
	}
	if strings.Contains(req.Messages[0].Content, "related_turns") {
		content = strings.TrimSuffix(content, "}") + `,"relation":"new","related_turns":[],"target":""}`
	}
	if strings.Contains(req.Messages[0].Content, "boundary_ok") {
		supported := !strings.Contains(input, "模拟无依据") && strings.Count(input, "模拟窗口周一开放") >= 3
		issue := "ok"
		if !supported {
			issue = "evidence"
		}
		content = fmt.Sprintf(`{"boundary_ok":true,"task":"ok","claims":[{"issue":"%s","source":1}],"needs":[{"issue":"answered","source":1}]}`, issue)
		if strings.Contains(input, "模拟审核异常") {
			content = `{"boundary_ok":true}`
		}
	}
	fmt.Fprintf(w, `{"choices":[{"message":{"role":"assistant","content":%q},"finish_reason":"stop"}]}`, content)
}
