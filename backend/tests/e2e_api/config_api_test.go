//go:build e2e

package e2e_api_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

// ─── 9. config ai-providers (4 端点) ──────────────────────────────────────

// EP31-34: 4 个 AI Provider 端点
func TestConfigAIProviders(t *testing.T) {
	adminToken := login(t, "admin", "Pass1234", "/api/auth/login")
	doctorToken := loginDoctor(t)

	var providerID float64

	// EP31: GET /api/staff/config/ai-providers → 200
	t.Run("EP31_List", func(t *testing.T) {
		resp := doReq(t, "GET", "/api/staff/config/ai-providers", nil, adminToken)
		defer drainAndClose(resp)
		assertStatus(t, resp, http.StatusOK)
		var arr []map[string]any
		if err := json.NewDecoder(resp.Body).Decode(&arr); err != nil {
			t.Fatalf("parse: %v", err)
		}
		// 验证字段（seed 有数据时）
		if len(arr) > 0 {
			for _, k := range []string{"id", "provider_type", "name", "api_base", "api_key", "model_name", "is_active"} {
				if _, ok := arr[0][k]; !ok {
					t.Errorf("provider missing field %q: %v", k, arr[0])
				}
			}
		}
	})

	// EP32: POST /api/staff/config/ai-providers → 201（api_key 加密掩码）
	t.Run("EP32_Create", func(t *testing.T) {
		body := jsonBody(t, map[string]any{
			"provider_type": "llm",
			"name":          fmt.Sprintf("E2E_LLM_%d", time.Now().UnixNano()),
			"api_base":      modelURL,
			"api_key":       "sk-test1234567890",
			"model_name":    "gpt-4",
			"params":        map[string]any{"temperature": 0.3},
			"is_active":     true,
		})
		resp := doReq(t, "POST", "/api/staff/config/ai-providers", body, adminToken)
		defer drainAndClose(resp)
		assertStatus(t, resp, http.StatusCreated)
		m := parseJSON(t, resp)
		providerID, _ = m["id"].(float64)
		if providerID == 0 {
			t.Fatalf("expected id: %v", m)
		}
		// 掩码验证：响应不得返回明文 api_key
		apiKey, _ := m["api_key"].(string)
		if apiKey == "sk-test1234567890" {
			t.Error("api_key should be masked, got plaintext")
		}
		if !strings.Contains(apiKey, "*") {
			t.Errorf("api_key should contain * for masking, got %q", apiKey)
		}
	})

	// EP33: PUT /api/staff/config/ai-providers/{id} → 200
	t.Run("EP33_Update", func(t *testing.T) {
		if providerID == 0 {
			t.Fatal("no providerID")
		}
		body := jsonBody(t, map[string]any{"name": "E2E_LLM_updated"})
		resp := doReq(t, "PUT", fmt.Sprintf("/api/staff/config/ai-providers/%d", int64(providerID)), body, adminToken)
		defer drainAndClose(resp)
		assertStatus(t, resp, http.StatusOK)
		m := parseJSON(t, resp)
		if m["name"] != "E2E_LLM_updated" {
			t.Errorf("expected name updated, got %v", m["name"])
		}
	})

	// EP34: DELETE /api/staff/config/ai-providers/{id} → 200
	t.Run("EP34_Delete", func(t *testing.T) {
		if providerID == 0 {
			t.Fatal("no providerID")
		}
		resp := doReq(t, "DELETE", fmt.Sprintf("/api/staff/config/ai-providers/%d", int64(providerID)), nil, adminToken)
		defer drainAndClose(resp)
		assertStatus(t, resp, http.StatusOK)
	})

	// 错误用例：删除后 PUT → 404
	t.Run("EP33_AfterDelete_404", func(t *testing.T) {
		if providerID == 0 {
			t.Fatal("no providerID")
		}
		body := jsonBody(t, map[string]any{"name": "x"})
		resp := doReq(t, "PUT", fmt.Sprintf("/api/staff/config/ai-providers/%d", int64(providerID)), body, adminToken)
		defer drainAndClose(resp)
		assertStatus(t, resp, http.StatusNotFound)
	})

	// 错误用例：DOCTOR 无权限 → 403
	t.Run("EP31_DoctorForbidden_403", func(t *testing.T) {
		resp := doReq(t, "GET", "/api/staff/config/ai-providers", nil, doctorToken)
		defer drainAndClose(resp)
		assertStatus(t, resp, http.StatusForbidden)
	})
}

// ─── 10. config sensitive-words (4 端点) ──────────────────────────────────

// EP35-38: 4 个敏感词端点
func TestConfigSensitiveWords(t *testing.T) {
	adminToken := login(t, "admin", "Pass1234", "/api/auth/login")

	var wordID float64
	uniqueWord := fmt.Sprintf("e2e_sw_%d", time.Now().UnixNano())

	// EP35: GET /api/staff/config/sensitive-words → 200
	t.Run("EP35_List", func(t *testing.T) {
		resp := doReq(t, "GET", "/api/staff/config/sensitive-words", nil, adminToken)
		defer drainAndClose(resp)
		assertStatus(t, resp, http.StatusOK)
		m := parseJSON(t, resp)
		if _, ok := m["items"]; !ok {
			t.Errorf("expected items: %v", m)
		}
	})

	// EP36: POST /api/staff/config/sensitive-words → 201
	t.Run("EP36_Create", func(t *testing.T) {
		body := jsonBody(t, map[string]any{
			"word":      uniqueWord,
			"category":  "suicide",
			"is_active": true,
		})
		resp := doReq(t, "POST", "/api/staff/config/sensitive-words", body, adminToken)
		defer drainAndClose(resp)
		assertStatus(t, resp, http.StatusCreated)
		m := parseJSON(t, resp)
		wordID, _ = m["id"].(float64)
		if wordID == 0 {
			t.Fatalf("expected id: %v", m)
		}
	})

	// 错误用例：重复创建 → 409
	t.Run("EP36_Duplicate_409", func(t *testing.T) {
		body := jsonBody(t, map[string]any{"word": uniqueWord, "category": "suicide"})
		resp := doReq(t, "POST", "/api/staff/config/sensitive-words", body, adminToken)
		defer drainAndClose(resp)
		assertStatus(t, resp, http.StatusConflict)
	})

	// EP37: PUT /api/staff/config/sensitive-words/{id} → 200
	t.Run("EP37_Update", func(t *testing.T) {
		if wordID == 0 {
			t.Fatal("no wordID")
		}
		body := jsonBody(t, map[string]any{"word": uniqueWord + "_u"})
		resp := doReq(t, "PUT", fmt.Sprintf("/api/staff/config/sensitive-words/%d", int64(wordID)), body, adminToken)
		defer drainAndClose(resp)
		assertStatus(t, resp, http.StatusOK)
	})

	// EP38: DELETE /api/staff/config/sensitive-words/{id} → 200
	t.Run("EP38_Delete", func(t *testing.T) {
		if wordID == 0 {
			t.Fatal("no wordID")
		}
		resp := doReq(t, "DELETE", fmt.Sprintf("/api/staff/config/sensitive-words/%d", int64(wordID)), nil, adminToken)
		defer drainAndClose(resp)
		assertStatus(t, resp, http.StatusOK)
	})

}

// ─── 11. config safety-rules (4 端点) ──────────────────────────────────────

// EP39-42: 4 个安全规则端点
func TestConfigSafetyRules(t *testing.T) {
	adminToken := login(t, "admin", "Pass1234", "/api/auth/login")

	var ruleID float64

	// EP39: GET /api/staff/config/safety-rules → 200
	t.Run("EP39_List", func(t *testing.T) {
		resp := doReq(t, "GET", "/api/staff/config/safety-rules", nil, adminToken)
		defer drainAndClose(resp)
		assertStatus(t, resp, http.StatusOK)
		m := parseJSON(t, resp)
		if _, ok := m["items"]; !ok {
			t.Errorf("expected items: %v", m)
		}
	})

	// EP40: POST /api/staff/config/safety-rules → 201
	t.Run("EP40_Create", func(t *testing.T) {
		body := jsonBody(t, map[string]any{
			"name":        fmt.Sprintf("E2E规则_%d", time.Now().UnixNano()),
			"category":    "diagnosis",
			"pattern":     "确诊|诊断为",
			"action":      "replace",
			"replacement": "请咨询主治医生",
			"is_active":   true,
		})
		resp := doReq(t, "POST", "/api/staff/config/safety-rules", body, adminToken)
		defer drainAndClose(resp)
		assertStatus(t, resp, http.StatusCreated)
		m := parseJSON(t, resp)
		ruleID, _ = m["id"].(float64)
		if ruleID == 0 {
			t.Fatalf("expected id: %v", m)
		}
	})

	// EP41: PUT /api/staff/config/safety-rules/{id} → 200
	t.Run("EP41_Update", func(t *testing.T) {
		if ruleID == 0 {
			t.Fatal("no ruleID")
		}
		body := jsonBody(t, map[string]any{"name": "E2E规则_updated"})
		resp := doReq(t, "PUT", fmt.Sprintf("/api/staff/config/safety-rules/%d", int64(ruleID)), body, adminToken)
		defer drainAndClose(resp)
		assertStatus(t, resp, http.StatusOK)
	})

	// EP42: DELETE /api/staff/config/safety-rules/{id} → 200
	t.Run("EP42_Delete", func(t *testing.T) {
		if ruleID == 0 {
			t.Fatal("no ruleID")
		}
		resp := doReq(t, "DELETE", fmt.Sprintf("/api/staff/config/safety-rules/%d", int64(ruleID)), nil, adminToken)
		defer drainAndClose(resp)
		assertStatus(t, resp, http.StatusOK)
	})

	// 错误用例：无效正则 → 422
	t.Run("EP40_InvalidRegex_422", func(t *testing.T) {
		body := jsonBody(t, map[string]any{
			"name":     "E2E invalid",
			"category": "diagnosis",
			"pattern":  "[invalid",
			"action":   "block",
		})
		resp := doReq(t, "POST", "/api/staff/config/safety-rules", body, adminToken)
		defer drainAndClose(resp)
		assertStatus(t, resp, http.StatusUnprocessableEntity)
	})
}

// ─── 12. config rag (2 端点) ──────────────────────────────────────────────

// EP43-44: 2 个 RAG 配置端点
func TestConfigRAG(t *testing.T) {
	deptToken := loginAdmin(t)
	adminToken := login(t, "admin", "Pass1234", "/api/auth/login")

	// EP43: GET /api/staff/config/rag → 200
	t.Run("EP43_Get", func(t *testing.T) {
		resp := doReq(t, "GET", "/api/staff/config/rag", nil, deptToken)
		defer drainAndClose(resp)
		assertStatus(t, resp, http.StatusOK)
		m := parseJSON(t, resp)
		if m["generation_token_budget"] != float64(32768) {
			t.Fatalf("unexpected default budget: %v", m)
		}
		for _, k := range []string{"chunk_size", "chunk_overlap", "max_chunks", "top_k", "similarity_threshold", "rerank_enabled", "rerank_threshold", "updated_at"} {
			if _, ok := m[k]; !ok {
				t.Errorf("missing field %q: %v", k, m)
			}
		}
	})

	t.Run("EP44_DepartmentReadOnly", func(t *testing.T) {
		resp := doReq(t, "PUT", "/api/staff/config/rag", jsonBody(t, map[string]int{"generation_token_budget": 65536}), deptToken)
		defer drainAndClose(resp)
		assertStatus(t, resp, http.StatusForbidden)
	})

	t.Run("EP44_GenerationBudget", func(t *testing.T) {
		for _, n := range []int{8191, 131073} {
			resp := doReq(t, "PUT", "/api/staff/config/rag", jsonBody(t, map[string]int{"generation_token_budget": n}), adminToken)
			assertStatus(t, resp, http.StatusUnprocessableEntity)
			drainAndClose(resp)
		}
		for _, n := range []int{8192, 131072, 65536} {
			resp := doReq(t, "PUT", "/api/staff/config/rag", jsonBody(t, map[string]int{"generation_token_budget": n}), adminToken)
			assertStatus(t, resp, http.StatusOK)
			drainAndClose(resp)
			read := doReq(t, "GET", "/api/staff/config/rag", nil, deptToken)
			assertStatus(t, read, http.StatusOK)
			m := parseJSON(t, read)
			drainAndClose(read)
			if m["generation_token_budget"] != float64(n) {
				t.Fatalf("after update to %d read %v", n, m)
			}
		}
		patch := doReq(t, "PUT", "/api/staff/config/rag", jsonBody(t, map[string]int{"top_k": 7}), adminToken)
		defer drainAndClose(patch)
		assertStatus(t, patch, http.StatusOK)
		if m := parseJSON(t, patch); m["generation_token_budget"] != float64(65536) {
			t.Fatalf("unrelated patch changed budget: %v", m)
		}
	})

	// EP44: PUT /api/staff/config/rag → 200
	t.Run("EP44_Update", func(t *testing.T) {
		body := jsonBody(t, map[string]any{"chunk_size": 1000, "top_k": 8})
		resp := doReq(t, "PUT", "/api/staff/config/rag", body, adminToken)
		defer drainAndClose(resp)
		assertStatus(t, resp, http.StatusOK)
		m := parseJSON(t, resp)
		if cs, _ := m["chunk_size"].(float64); cs != 1000 {
			t.Errorf("expected chunk_size=1000, got %v", m["chunk_size"])
		}
	})

	// 错误用例：超范围 → 422
	t.Run("EP44_OutOfRange_422", func(t *testing.T) {
		body := jsonBody(t, map[string]any{"chunk_size": 9999})
		resp := doReq(t, "PUT", "/api/staff/config/rag", body, adminToken)
		defer drainAndClose(resp)
		assertStatus(t, resp, http.StatusUnprocessableEntity)
	})
}

// ─── 13. config prompts (4 端点) ──────────────────────────────────────────

// EP45-48: 4 个 Prompt 模板端点
func TestConfigPrompts(t *testing.T) {
	adminToken := login(t, "admin", "Pass1234", "/api/auth/login")

	var promptID float64
	uniqueContent := fmt.Sprintf("E2E prompt %d", time.Now().UnixNano())

	// EP45: GET /api/staff/config/prompts → 200
	t.Run("EP45_List", func(t *testing.T) {
		resp := doReq(t, "GET", "/api/staff/config/prompts", nil, adminToken)
		defer drainAndClose(resp)
		assertStatus(t, resp, http.StatusOK)
		m := parseJSON(t, resp)
		if _, ok := m["items"]; !ok {
			t.Errorf("expected items: %v", m)
		}
	})

	// EP46: POST /api/staff/config/prompts → 201
	t.Run("EP46_Create", func(t *testing.T) {
		body := jsonBody(t, map[string]any{
			"type":      "system",
			"content":   uniqueContent,
			"is_active": false, // 用 false 避免与其他 active system 冲突
		})
		resp := doReq(t, "POST", "/api/staff/config/prompts", body, adminToken)
		defer drainAndClose(resp)
		assertStatus(t, resp, http.StatusCreated)
		m := parseJSON(t, resp)
		promptID, _ = m["id"].(float64)
		if promptID == 0 {
			t.Fatalf("expected id: %v", m)
		}
		if m["version"] == nil {
			t.Errorf("expected version: %v", m)
		}
	})

	// EP47: PUT /api/staff/config/prompts/{id} → 200
	t.Run("EP47_Update", func(t *testing.T) {
		if promptID == 0 {
			t.Fatal("no promptID")
		}
		body := jsonBody(t, map[string]any{"content": "更新后的prompt"})
		resp := doReq(t, "PUT", fmt.Sprintf("/api/staff/config/prompts/%d", int64(promptID)), body, adminToken)
		defer drainAndClose(resp)
		assertStatus(t, resp, http.StatusOK)
		m := parseJSON(t, resp)
		if m["content"] != "更新后的prompt" {
			t.Errorf("expected content updated, got %v", m["content"])
		}
	})

	// EP48: DELETE /api/staff/config/prompts/{id} → 200（非 active 可删）
	t.Run("EP48_Delete", func(t *testing.T) {
		if promptID == 0 {
			t.Fatal("no promptID")
		}
		resp := doReq(t, "DELETE", fmt.Sprintf("/api/staff/config/prompts/%d", int64(promptID)), nil, adminToken)
		defer drainAndClose(resp)
		assertStatus(t, resp, http.StatusOK)
	})

	// EP48b: 生效版本可删除，删除后自动回落到系统默认人格（代码护栏恒存）
	t.Run("EP48b_DeleteActive_FallsBackToDefault", func(t *testing.T) {
		body := jsonBody(t, map[string]any{
			"type":      "system",
			"content":   "E2E active persona",
			"is_active": true,
		})
		resp := doReq(t, "POST", "/api/staff/config/prompts", body, adminToken)
		defer drainAndClose(resp)
		assertStatus(t, resp, http.StatusCreated)
		activeID, _ := parseJSON(t, resp)["id"].(float64)
		if activeID == 0 {
			t.Fatal("expected active prompt id")
		}

		// 生效中：effective 应指向该模板，且固定规则（guardrails）始终存在。
		eff := doReq(t, "GET", "/api/staff/config/prompts/effective", nil, adminToken)
		defer drainAndClose(eff)
		assertStatus(t, eff, http.StatusOK)
		m := parseJSON(t, eff)
		if m["source"] != "database" {
			t.Errorf("expected source=database, got %v", m["source"])
		}
		if g, _ := m["guardrails"].(string); g == "" {
			t.Error("effective 响应必须包含代码护栏 guardrails")
		}

		// 删除生效版本 → 200，且 effective 回落系统默认人格（不是 409）。
		del := doReq(t, "DELETE", fmt.Sprintf("/api/staff/config/prompts/%d", int64(activeID)), nil, adminToken)
		defer drainAndClose(del)
		assertStatus(t, del, http.StatusOK)

		after := doReq(t, "GET", "/api/staff/config/prompts/effective", nil, adminToken)
		defer drainAndClose(after)
		assertStatus(t, after, http.StatusOK)
		if m2 := parseJSON(t, after); m2["source"] != "default" {
			t.Errorf("expected source=default after deleting active, got %v", m2["source"])
		}
	})
}

// ─── 14. config safety-messages (2 端点) ──────────────────────────────────

// EP49-50: 2 个安全话术端点
func TestConfigSafetyMessages(t *testing.T) {
	adminToken := login(t, "admin", "Pass1234", "/api/auth/login")

	// EP49: GET /api/staff/config/safety-messages → 200
	t.Run("EP49_Get", func(t *testing.T) {
		resp := doReq(t, "GET", "/api/staff/config/safety-messages", nil, adminToken)
		defer drainAndClose(resp)
		assertStatus(t, resp, http.StatusOK)
		m := parseJSON(t, resp)
		for _, k := range []string{"rejection_message", "emergency_message", "safety_warning_message", "crisis_response", "updated_at"} {
			if _, ok := m[k]; !ok {
				t.Errorf("missing field %q: %v", k, m)
			}
		}
	})

	// EP50: PUT /api/staff/config/safety-messages → 200
	t.Run("EP50_Update", func(t *testing.T) {
		body := jsonBody(t, map[string]any{"rejection_message": "抱歉，我无法回答这个问题，建议您咨询您的主治医生。"})
		resp := doReq(t, "PUT", "/api/staff/config/safety-messages", body, adminToken)
		defer drainAndClose(resp)
		assertStatus(t, resp, http.StatusOK)
		m := parseJSON(t, resp)
		if m["rejection_message"] != "抱歉，我无法回答这个问题，建议您咨询您的主治医生。" {
			t.Errorf("expected rejection_message updated, got %v", m["rejection_message"])
		}
	})
}
