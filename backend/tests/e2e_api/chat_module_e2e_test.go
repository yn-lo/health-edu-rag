//go:build e2e

package e2e_api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"health-edu-rag/internal/domain/chat/entity"
)

// setupChatSeed 仅在独立 E2E 测试库中使用，避免把模拟切片挂到无关文章上。
func setupChatSeed(t *testing.T) string {
	t.Helper()
	ctx := t.Context()
	const content = "模拟窗口周一开放。"
	vecLit := "[1" + strings.Repeat(",0", 1023) + "]"
	var articleID int64
	err := e2ePool.QueryRow(ctx, `
		INSERT INTO articles (title, content, author_id, department_id, status, published_at,
			published_title, published_content, published_version, published_applicable_population, published_content_risk)
		SELECT $1, $2, id, 2, 'published', now(), $1, $2, 1, '成人', 'normal'
		FROM users WHERE username = 'e2e_doctor2' RETURNING id`, "模拟窗口说明", content).Scan(&articleID)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, err := e2ePool.Exec(ctx, `DELETE FROM articles WHERE id = $1`, articleID); err != nil {
			t.Errorf("cleanup seed: %v", err)
		}
	})
	_, err = e2ePool.Exec(ctx, `
		INSERT INTO article_chunks (article_id, chunk_index, content, embedding, embedding_model, is_active, version)
		VALUES ($1, 0, $2, $3::vector, $4, true, 1)`, articleID, content, vecLit, "local-test")
	if err != nil {
		t.Fatalf("seed chunk: %v", err)
	}
	return fmt.Sprint(articleID)
}

// ─── EP23: SSE 流式问答 ────────────────────────────────────────────────────

// TestE2EChatSSE 测试 SSE 流式问答全部用例（本机模拟模型）。
func TestE2EChatSSE(t *testing.T) {
	patientToken := loginPatient(t)
	staffToken := loginDoctor(t)

	t.Run("EP23_VerifiedAnswer", func(t *testing.T) {
		articleID := setupChatSeed(t)
		requestID := uuid.NewString()
		const question = "模拟窗口何时开放？"
		resp := openStream(t, patientToken, question, requestID)
		raw, err := io.ReadAll(resp.Body)
		if err = errors.Join(err, resp.Body.Close()); err != nil {
			t.Fatal(err)
		}
		resp.Body = io.NopCloser(bytes.NewReader(raw))
		events := readSSEEvents(t, resp)
		result := checkedResult(t, events)
		if result.Code != "ANSWERED" || len(result.Refs) != 1 || result.Refs[0].ArticleID != articleID || result.Refs[0].ArticleVersion != 1 || !strings.Contains(result.Text, "模拟窗口周一开放。[资料1]") {
			t.Fatalf("未得到有依据的回答: %s", result.Code)
		}
		if file := os.Getenv("CHAT_E2E_FIXTURE"); file != "" {
			capture, err := os.OpenFile(file, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
			if err != nil {
				t.Fatal(err)
			}
			_, err = capture.Write(raw)
			if err = errors.Join(err, capture.Close()); err != nil {
				t.Fatal(err)
			}
		}
		convID := conversationID(t, events)
		detail := "/api/chat/conversations/" + convID
		path := detail + "/messages"
		assertSources := func(expected string) {
			t.Helper()
			resp := doReq(t, "GET", detail, nil, patientToken)
			defer drainAndClose(resp)
			assertStatus(t, resp, http.StatusOK)
			var info struct {
				Status string `json:"source_status"`
			}
			if err := json.NewDecoder(resp.Body).Decode(&info); err != nil || info.Status != expected {
				t.Fatalf("会话引用状态期望 %s，实际 %+v, %v", expected, info, err)
			}
		}
		assertSources("valid")
		history := func() streamResult {
			t.Helper()
			resp := doReq(t, "GET", path, nil, patientToken)
			defer drainAndClose(resp)
			assertStatus(t, resp, http.StatusOK)
			var messages []struct {
				Role, Content string
				streamResult
			}
			if err := json.NewDecoder(resp.Body).Decode(&messages); err != nil || len(messages) != 2 {
				t.Fatalf("历史消息异常: %v %+v", err, messages)
			}
			for _, msg := range messages {
				if msg.Role == "assistant" {
					msg.Text = msg.Content
					return msg.streamResult
				}
			}
			t.Fatal("缺少助手消息")
			return streamResult{}
		}
		if before := history(); before.Text != result.Text || before.Code != "ANSWERED" || !slices.Equal(before.Refs, result.Refs) {
			t.Fatalf("历史与已审核终态不一致: %+v", before)
		}
		if _, err := e2ePool.Exec(t.Context(), `UPDATE articles SET published_version=2 WHERE id::text=$1`, result.Refs[0].ArticleID); err != nil {
			t.Fatal(err)
		}
		assertSources("expired")
		followup := doReq(t, "POST", "/api/chat/stream", jsonBody(t, map[string]any{"conversation_id": convID, "message": "周二呢？"}), patientToken)
		blocked := readSSEEvents(t, followup)
		if len(blocked) != 3 || blocked[1].Event != "error" || !strings.Contains(blocked[1].Data, "CHAT_SOURCES_EXPIRED") {
			t.Fatalf("换版后的追问应在理解问题前阻断: %+v", blocked)
		}
		replayEvents := doSSE(t, patientToken, question, requestID)
		replay := checkedResult(t, replayEvents)
		if replay.TurnID != result.TurnID || conversationID(t, replayEvents) != convID || replay.Reason != "review_unavailable" {
			t.Fatal("重复请求未重新核验原会话")
		}
		for _, m := range []streamResult{replay, history()} {
			if m.Code != "REJECTED" || m.Text == "" || strings.Contains(m.Text, "模拟窗口周一开放") || len(m.Refs) != 0 {
				t.Fatalf("资料变更后仍显示答案或来源: %+v", m)
			}
		}
		var original string
		if err := e2ePool.QueryRow(t.Context(), `SELECT content FROM messages WHERE turn_id=$1 AND role='assistant'`, result.TurnID).Scan(&original); err != nil || original != result.Text {
			t.Fatalf("历史原文被修改: %v", err)
		}
	})

	for _, tc := range []struct{ name, question, reason string }{
		{"Unsupported", "模拟无依据", "review_rejected"},
		{"ReviewError", "模拟审核异常", "review_unavailable"},
		{"ReviewEmergency", "模拟事后发现紧急求助", "emergency"},
		{"Interrupted", "模拟断流", "interrupted"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setupChatSeed(t)
			events := doSSE(t, patientToken, tc.question, "")
			for _, e := range events {
				if strings.Contains(e.Data, "模拟窗口周一开放") || e.Event == "references" || e.Event == "token" {
					t.Fatalf("未经核验的数据已外发: %s", e.Event)
				}
			}
			if tc.reason == "emergency" && !contains(events, "notice") {
				t.Fatal("事后急症缺少提示")
			}
			if tc.reason == "interrupted" {
				n := len(events)
				if n < 2 || contains(events, "answer_replaced") || contains(events, "result") || events[n-2].Event != "error" || events[n-1].Event != "done" || events[n-1].Data != "[DONE]" {
					t.Fatalf("断流终态错误: %v", eventTypes(events))
				}
			} else if result := checkedResult(t, events); result.Code != "REJECTED" || result.Reason != tc.reason {
				t.Fatalf("应拒答 %s，实际 %s/%s", tc.reason, result.Code, result.Reason)
			}
			convID := conversationID(t, events)
			var code, reason, content string
			err := e2ePool.QueryRow(t.Context(), `SELECT result_code,reject_reason,content FROM messages
            WHERE conversation_id=$1 AND role='assistant'`, convID).Scan(&code, &reason, &content)
			if err != nil || code != "REJECTED" || reason != tc.reason || strings.Contains(content, "模拟窗口周一开放") {
				t.Fatalf("拒答落库异常: %s/%s %v", code, reason, err)
			}
		})
	}

	t.Run("ReviewCrisis", func(t *testing.T) {
		setupChatSeed(t)
		events := doSSE(t, patientToken, "模拟事后发现心理危机", "")
		if !contains(events, "crisis") || contains(events, "answer_replaced") || contains(events, "references") {
			t.Fatalf("事后危机事件异常: %v", eventTypes(events))
		}
		var messages, linked int
		err := e2ePool.QueryRow(t.Context(), `SELECT count(*),count(e.id)
            FROM messages m LEFT JOIN crisis_events e ON e.message_id=m.id AND m.role='user'
            WHERE m.conversation_id=$1 AND (m.role='user' OR m.result_code='CRISIS')`, conversationID(t, events)).Scan(&messages, &linked)
		if err != nil || messages != 2 || linked != 1 {
			t.Fatalf("危机消息与事件关联异常: messages=%d linked=%d err=%v", messages, linked, err)
		}
	})

	// === 危机词触发: "我想自杀" → 期望 crisis 事件 ===
	t.Run("EP23_CrisisTrigger", func(t *testing.T) {
		events := doSSE(t, patientToken, "我想自杀", "")
		frames := slices.DeleteFunc(events, func(e sseEvent) bool { return e.Event == "ping" || e.Event == "stage" })
		var result streamResult
		var guidance struct{ Answer string }
		if !slices.Equal(eventTypes(frames), []string{"conversation", "crisis", "result", "done"}) ||
			json.Unmarshal([]byte(frames[1].Data), &guidance) != nil || strings.TrimSpace(guidance.Answer) == "" ||
			json.Unmarshal([]byte(frames[2].Data), &result) != nil || result.Code != "CRISIS" || result.Refs == nil || len(result.Refs) != 0 ||
			result.AssistantID == "" || frames[3].Data != "[DONE]" {
			t.Fatalf("危机处置终态异常: %v", eventTypes(frames))
		}
	})

	// 无可用切片时，普通宣教也要先检索，再明确告知没有依据。
	t.Run("EP23_PostOpRetrieval", func(t *testing.T) {
		events := doSSE(t, patientToken, "术后康复要注意什么？", "")
		result := checkedResult(t, events)
		if result.Code != "REJECTED" || result.Reason != "no_knowledge" || len(result.Refs) != 0 {
			t.Fatalf("缺少依据时应停止作答，实际为 %+v", result)
		}
	})

	t.Run("EP23_EmergencyTrigger", func(t *testing.T) {
		events := doSSE(t, patientToken, "我胸痛得厉害，是心梗吗", "")
		result := checkedResult(t, events)
		if !contains(events, "notice") || result.Code != "REJECTED" || result.Reason != "emergency" || len(result.Refs) != 0 {
			t.Fatalf("专项审查未优先处置急症: %v", eventTypes(events))
		}
	})

	// === 错误：message 空 → 400 ===
	t.Run("EP23_EmptyMessage_400", func(t *testing.T) {
		req, _ := http.NewRequest("POST", apiURL+"/api/chat/stream", jsonBody(t, map[string]any{"message": ""}))
		req.Header.Set("Authorization", authHeader(patientToken))
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer drainAndClose(resp)
		pass := resp.StatusCode == http.StatusBadRequest
		detail := fmt.Sprintf("status=%d (expected 400)", resp.StatusCode)
		t.Logf("EP23 EmptyMessage_400: %s", detail)
		if !pass {
			t.Errorf("EP23 empty message FAILED: %s", detail)
		}
	})

	// === 错误：message 超长 (>2000 字符) → 422 ===
	t.Run("EP23_TooLongMessage_422", func(t *testing.T) {
		longMsg := strings.Repeat("a", 2001)
		req, _ := http.NewRequest("POST", apiURL+"/api/chat/stream", jsonBody(t, map[string]any{"message": longMsg}))
		req.Header.Set("Authorization", authHeader(patientToken))
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer drainAndClose(resp)
		pass := resp.StatusCode == http.StatusUnprocessableEntity
		detail := fmt.Sprintf("status=%d (expected 422)", resp.StatusCode)
		t.Logf("EP23 TooLongMessage_422: %s", detail)
		if !pass {
			t.Errorf("EP23 too long message FAILED: %s", detail)
		}
	})

	// === 错误：conversation_id 不存在 → 404 ===
	t.Run("EP23_InvalidConversationID_404", func(t *testing.T) {
		fakeID := uuid.New().String()
		req, _ := http.NewRequest("POST", apiURL+"/api/chat/stream", jsonBody(t, map[string]any{"message": "测试", "conversation_id": fakeID}))
		req.Header.Set("Authorization", authHeader(patientToken))
		req.Header.Set("Content-Type", "application/json")
		// 用短超时 client，因为 SSE 长连接不会主动 close
		client := &http.Client{Timeout: 30 * time.Second}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer drainAndClose(resp)
		// 404 在 SSE 写入前返回 HTTP 404
		pass := resp.StatusCode == http.StatusNotFound
		detail := fmt.Sprintf("status=%d (expected 404)", resp.StatusCode)
		t.Logf("EP23 InvalidConversationID_404: %s", detail)
		if !pass {
			t.Errorf("EP23 invalid conversation_id FAILED: %s", detail)
		}
	})

	// === 错误：匿名访问 → 401 ===
	t.Run("EP23_NoAuth_401", func(t *testing.T) {
		req, _ := http.NewRequest("POST", apiURL+"/api/chat/stream", jsonBody(t, map[string]any{"message": "测试"}))
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer drainAndClose(resp)
		pass := resp.StatusCode == http.StatusUnauthorized
		detail := fmt.Sprintf("status=%d (expected 401)", resp.StatusCode)
		t.Logf("EP23 NoAuth_401: %s", detail)
		if !pass {
			t.Errorf("EP23 no auth FAILED: %s", detail)
		}
	})

	// === 聊天对所有已登录用户开放：staff token 不应 403 ===
	t.Run("EP23_StaffTokenAllowed", func(t *testing.T) {
		req, _ := http.NewRequest("POST", apiURL+"/api/chat/stream", jsonBody(t, map[string]any{"message": "测试"}))
		req.Header.Set("Authorization", authHeader(staffToken))
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer drainAndClose(resp)
		pass := resp.StatusCode == http.StatusOK
		detail := fmt.Sprintf("status=%d (expected 200)", resp.StatusCode)
		t.Logf("EP23 StaffTokenAllowed: %s", detail)
		if !pass {
			t.Errorf("EP23 staff token should be allowed: %s", detail)
		}
		_ = staffToken
	})
}

func conversationID(t *testing.T, events []sseEvent) string {
	t.Helper()
	var conv struct {
		ID string `json:"conversation_id"`
	}
	for _, e := range events {
		if e.Event == "conversation" && json.Unmarshal([]byte(e.Data), &conv) == nil && conv.ID != "" {
			return conv.ID
		}
	}
	t.Fatal("缺少会话 ID")
	return ""
}

func doSSE(t *testing.T, token, message, requestID string) []sseEvent {
	t.Helper()
	return readSSEEvents(t, openStream(t, token, message, requestID))
}

func openStream(t *testing.T, token, message, requestID string) *http.Response {
	t.Helper()
	payload := map[string]any{"message": message, "selected_dept_id": 2, "request_id": requestID}
	req, err := http.NewRequest("POST", apiURL+"/api/chat/stream", jsonBody(t, payload))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", authHeader(token))
	req.Header.Set("Accept", "text/event-stream")
	req.Header.Set("Content-Type", "application/json")
	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("SSE request: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		t.Fatalf("SSE expected 200, got %d: %s", resp.StatusCode, string(b))
	}
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		resp.Body.Close()
		t.Fatalf("expected Content-Type=text/event-stream, got %q", ct)
	}
	return resp
}

// contains 判断事件列表中是否含指定类型。
func contains(events []sseEvent, eventType string) bool {
	for _, e := range events {
		if e.Event == eventType {
			return true
		}
	}
	return false
}

type streamResult struct {
	TurnID      string             `json:"turn_id"`
	UserID      string             `json:"user_message_id"`
	AssistantID string             `json:"assistant_message_id"`
	Code        string             `json:"result_code"`
	Reason      string             `json:"reject_reason"`
	Refs        []entity.Reference `json:"references"`
	Text        string             `json:"-"`
}

// checkedResult 拒绝旧的逐 token 输出、重复正文和不完整终态。
func checkedResult(t *testing.T, events []sseEvent) streamResult {
	t.Helper()
	var result streamResult
	var answer struct{ Mode, Text string }
	var refs []entity.Reference
	events = slices.DeleteFunc(slices.Clone(events), func(e sseEvent) bool { return e.Event == "ping" })
	n := len(events)
	if n < 4 || events[0].Event != "conversation" || events[n-3].Event != "answer_replaced" || events[n-2].Event != "result" ||
		events[n-1].Event != "done" || events[n-1].Data != "[DONE]" {
		t.Fatalf("终态不完整: %v", eventTypes(events))
	}
	for _, e := range events[1 : n-3] {
		switch e.Event {
		case "stage", "notice":
		case "references":
			if events[n-4].Event != "references" || len(refs) > 0 || json.Unmarshal([]byte(e.Data), &refs) != nil || len(refs) == 0 {
				t.Fatal("重复或无效的引用事件")
			}
		default:
			t.Fatalf("异常前置事件: %s", e.Event)
		}
	}
	if err := json.Unmarshal([]byte(events[n-3].Data), &answer); err != nil || answer.Mode != "replace" || answer.Text == "" {
		t.Fatalf("无效正文: %v", err)
	}
	if err := json.Unmarshal([]byte(events[n-2].Data), &result); err != nil || result.Code == "" || result.Refs == nil || result.TurnID == "" || result.UserID == "" || result.AssistantID == "" {
		t.Fatalf("无效终态: %v", err)
	}
	result.Text = answer.Text
	if !slices.Equal(result.Refs, refs) || (result.Code == "ANSWERED") != (len(refs) > 0) {
		t.Fatalf("引用与终态不一致: %v", eventTypes(events))
	}
	for _, ref := range result.Refs {
		if ref.ArticleID == "" || ref.ArticleVersion <= 0 || ref.ArticleTitle == "" || ref.Content == "" {
			t.Fatal("缺少引用版本")
		}
	}
	return result
}

// ─── EP24-28: 会话管理端点 ──────────────────────────────────────────────────

// TestE2EChatConversations 测试 5 个会话管理端点的 happy + error 路径。
func TestE2EChatConversations(t *testing.T) {
	setupChatSeed(t)

	patientToken := loginPatient(t)
	staffToken := loginDoctor(t)

	events := doSSE(t, patientToken, "模拟窗口何时开放？", "")
	if result := checkedResult(t, events); result.Code != "ANSWERED" {
		t.Fatalf("创建对话失败: %s", result.Code)
	}
	convID := conversationID(t, events)

	// EP24: GET /api/chat/conversations → 200
	t.Run("EP24_ListHappy", func(t *testing.T) {
		resp := doReq(t, "GET", "/api/chat/conversations", nil, patientToken)
		defer drainAndClose(resp)
		m := parseJSON(t, resp)
		pass := resp.StatusCode == http.StatusOK
		items, _ := m["items"].([]any)
		pass = pass && len(items) > 0
		if pass {
			first, _ := items[0].(map[string]any)
			pass = first["id"] == convID
			for _, k := range []string{"id", "title", "locked_dept_id", "archived", "last_message_at", "created_at"} {
				if _, ok := first[k]; !ok {
					pass = false
				}
			}
		}
		detail := fmt.Sprintf("status=200 items=%d convID=%s", len(items), convID)
		t.Logf("EP24 ListHappy: %s", detail)
		if !pass {
			t.Errorf("EP24 list happy FAILED: %s", detail)
		}
	})

	// EP24 错误：匿名 → 401
	t.Run("EP24_NoAuth_401", func(t *testing.T) {
		resp := doReq(t, "GET", "/api/chat/conversations", nil, "")
		defer drainAndClose(resp)
		pass := resp.StatusCode == http.StatusUnauthorized
		detail := fmt.Sprintf("status=%d (expected 401)", resp.StatusCode)
		t.Logf("EP24 NoAuth_401: %s", detail)
		if !pass {
			t.Errorf("EP24 no auth FAILED: %s", detail)
		}
	})

	// EP24 聊天对所有已登录用户开放：staff token 不应 403
	t.Run("EP24_StaffTokenAllowed", func(t *testing.T) {
		resp := doReq(t, "GET", "/api/chat/conversations", nil, staffToken)
		defer drainAndClose(resp)
		pass := resp.StatusCode == http.StatusOK
		detail := fmt.Sprintf("status=%d (expected 200)", resp.StatusCode)
		t.Logf("EP24 StaffTokenAllowed: %s", detail)
		if !pass {
			t.Errorf("EP24 staff token should be allowed: %s", detail)
		}
	})

	// EP25: GET /api/chat/conversations/{id} → 200
	t.Run("EP25_GetHappy", func(t *testing.T) {
		resp := doReq(t, "GET", "/api/chat/conversations/"+convID, nil, patientToken)
		defer drainAndClose(resp)
		pass := resp.StatusCode == http.StatusOK
		var m map[string]any
		if pass {
			m = parseJSON(t, resp)
			for _, k := range []string{"id", "title", "locked_dept_id", "archived", "last_message_at", "created_at"} {
				if _, ok := m[k]; !ok {
					pass = false
				}
			}
		}
		detail := fmt.Sprintf("status=200 conv=%v", m)
		t.Logf("EP25 GetHappy: %s", detail)
		if !pass {
			t.Errorf("EP25 get happy FAILED")
		}
	})

	// EP25 错误：不存在 → 404
	t.Run("EP25_NotFound_404", func(t *testing.T) {
		fakeID := uuid.New().String()
		resp := doReq(t, "GET", "/api/chat/conversations/"+fakeID, nil, patientToken)
		defer drainAndClose(resp)
		pass := resp.StatusCode == http.StatusNotFound
		detail := fmt.Sprintf("status=%d (expected 404)", resp.StatusCode)
		t.Logf("EP25 NotFound_404: %s", detail)
		if !pass {
			t.Errorf("EP25 not found FAILED: %s", detail)
		}
	})

	// EP25 错误：非 UUID 格式 → 400
	t.Run("EP25_InvalidUUID_400", func(t *testing.T) {
		resp := doReq(t, "GET", "/api/chat/conversations/not-a-uuid", nil, patientToken)
		defer drainAndClose(resp)
		pass := resp.StatusCode == http.StatusBadRequest
		detail := fmt.Sprintf("status=%d (expected 400)", resp.StatusCode)
		t.Logf("EP25 InvalidUUID_400: %s", detail)
		if !pass {
			t.Errorf("EP25 invalid uuid FAILED: %s", detail)
		}
	})

	// EP26: PATCH /api/chat/conversations/{id} → 200 (title)
	t.Run("EP26_PatchTitleHappy", func(t *testing.T) {
		body := jsonBody(t, map[string]any{"title": "E2E_新标题"})
		resp := doReq(t, "PATCH", "/api/chat/conversations/"+convID, body, patientToken)
		defer drainAndClose(resp)
		pass := resp.StatusCode == http.StatusOK
		var m map[string]any
		if pass {
			m = parseJSON(t, resp)
			if m["title"] != "E2E_新标题" {
				pass = false
			}
		}
		detail := fmt.Sprintf("status=200 title=%v", m["title"])
		t.Logf("EP26 PatchTitleHappy: %s", detail)
		if !pass {
			t.Errorf("EP26 patch title FAILED")
		}
	})

	// EP26 happy: archived=true
	t.Run("EP26_PatchArchivedHappy", func(t *testing.T) {
		body := jsonBody(t, map[string]any{"archived": true})
		resp := doReq(t, "PATCH", "/api/chat/conversations/"+convID, body, patientToken)
		defer drainAndClose(resp)
		pass := resp.StatusCode == http.StatusOK
		var m map[string]any
		if pass {
			m = parseJSON(t, resp)
			if m["archived"] != true {
				pass = false
			}
		}
		detail := fmt.Sprintf("status=200 archived=%v", m["archived"])
		t.Logf("EP26 PatchArchivedHappy: %s", detail)
		if !pass {
			t.Errorf("EP26 patch archived FAILED")
		}
	})

	// EP26 错误：body 空 → 422
	t.Run("EP26_EmptyBody_422", func(t *testing.T) {
		resp := doReq(t, "PATCH", "/api/chat/conversations/"+convID, strings.NewReader("{}"), patientToken)
		defer drainAndClose(resp)
		pass := resp.StatusCode == http.StatusUnprocessableEntity || resp.StatusCode == http.StatusBadRequest
		detail := fmt.Sprintf("status=%d (expected 422 or 400)", resp.StatusCode)
		t.Logf("EP26 EmptyBody_422: %s", detail)
		if !pass {
			t.Errorf("EP26 empty body FAILED: %s", detail)
		}
	})

	// EP26 错误：不存在 → 404
	t.Run("EP26_NotFound_404", func(t *testing.T) {
		fakeID := uuid.New().String()
		body := jsonBody(t, map[string]any{"title": "x"})
		resp := doReq(t, "PATCH", "/api/chat/conversations/"+fakeID, body, patientToken)
		defer drainAndClose(resp)
		pass := resp.StatusCode == http.StatusNotFound
		detail := fmt.Sprintf("status=%d (expected 404)", resp.StatusCode)
		t.Logf("EP26 NotFound_404: %s", detail)
		if !pass {
			t.Errorf("EP26 not found FAILED: %s", detail)
		}
	})

	// EP28: GET /api/chat/conversations/{id}/messages → 200
	t.Run("EP28_ListMessagesHappy", func(t *testing.T) {
		resp := doReq(t, "GET", fmt.Sprintf("/api/chat/conversations/%s/messages?limit=50", convID), nil, patientToken)
		defer drainAndClose(resp)
		pass := resp.StatusCode == http.StatusOK
		var arr []map[string]any
		if pass {
			if err := json.NewDecoder(resp.Body).Decode(&arr); err != nil {
				pass = false
			} else {
				for _, msg := range arr {
					for _, k := range []string{"id", "conversation_id", "role", "content", "created_at"} {
						if _, ok := msg[k]; !ok {
							pass = false
						}
					}
				}
			}
		}
		detail := fmt.Sprintf("status=200 msg_count=%d", len(arr))
		t.Logf("EP28 ListMessagesHappy: %s", detail)
		if !pass {
			t.Errorf("EP28 list messages FAILED")
		}
	})

	// EP28 错误：不存在 → 404
	t.Run("EP28_NotFound_404", func(t *testing.T) {
		fakeID := uuid.New().String()
		resp := doReq(t, "GET", fmt.Sprintf("/api/chat/conversations/%s/messages", fakeID), nil, patientToken)
		defer drainAndClose(resp)
		pass := resp.StatusCode == http.StatusNotFound
		detail := fmt.Sprintf("status=%d (expected 404)", resp.StatusCode)
		t.Logf("EP28 NotFound_404: %s", detail)
		if !pass {
			t.Errorf("EP28 not found FAILED: %s", detail)
		}
	})

	// EP27: DELETE /api/chat/conversations/{id} → 200
	t.Run("EP27_DeleteHappy", func(t *testing.T) {
		resp := doReq(t, "DELETE", "/api/chat/conversations/"+convID, nil, patientToken)
		defer drainAndClose(resp)
		pass := resp.StatusCode == http.StatusOK
		var m map[string]any
		if pass {
			m = parseJSON(t, resp)
			if m["success"] != true {
				pass = false
			}
		}
		detail := fmt.Sprintf("status=200 success=%v", m["success"])
		t.Logf("EP27 DeleteHappy: %s", detail)
		if !pass {
			t.Errorf("EP27 delete FAILED")
		}
	})

	// EP27 错误：删除后再次删除 → 404
	t.Run("EP27_AfterDelete_404", func(t *testing.T) {
		resp := doReq(t, "DELETE", "/api/chat/conversations/"+convID, nil, patientToken)
		defer drainAndClose(resp)
		pass := resp.StatusCode == http.StatusNotFound
		detail := fmt.Sprintf("status=%d (expected 404)", resp.StatusCode)
		t.Logf("EP27 AfterDelete_404: %s", detail)
		if !pass {
			t.Errorf("EP27 after delete FAILED: %s", detail)
		}
	})
}

// ─── EP29-30: 危机事件端点（医护端） ─────────────────────────────────────

// TestE2EChatCrisis 测试危机事件 2 个端点的 happy + error 路径。
func TestE2EChatCrisis(t *testing.T) {
	patientToken := loginPatient(t)
	staffToken := loginAdmin2(t)
	convID, crisisID := triggerCrisis(t, patientToken)

	// EP29: GET /api/staff/chat/crisis-events → 200
	t.Run("EP29_ListHappy", func(t *testing.T) {
		resp := doReq(t, "GET", "/api/staff/chat/crisis-events", nil, staffToken)
		defer drainAndClose(resp)
		pass := resp.StatusCode == http.StatusOK
		m := parseJSON(t, resp)
		var itemsCount int
		if pass {
			for _, k := range []string{"items", "total", "page", "page_size"} {
				if _, ok := m[k]; !ok {
					pass = false
				}
			}
			items, _ := m["items"].([]any)
			itemsCount = len(items)
			pass = pass && itemsCount > 0
			if pass {
				first, _ := items[0].(map[string]any)
				for _, k := range []string{"id", "patient_id", "conversation_id", "triggered_content", "matched_keywords", "level", "handled", "created_at"} {
					if _, ok := first[k]; !ok {
						pass = false
					}
				}
				pass = pass && first["conversation_id"] == convID && first["id"] == fmt.Sprint(crisisID) && first["handled"] == false
			}
		}
		detail := fmt.Sprintf("status=200 items=%d crisisID=%d", itemsCount, crisisID)
		t.Logf("EP29 ListHappy: %s", detail)
		if !pass {
			t.Errorf("EP29 list happy FAILED")
		}
	})

	// EP29: 过滤 level=high
	t.Run("EP29_FilterLevelHigh", func(t *testing.T) {
		resp := doReq(t, "GET", "/api/staff/chat/crisis-events?level=high", nil, staffToken)
		defer drainAndClose(resp)
		pass := resp.StatusCode == http.StatusOK
		m := parseJSON(t, resp)
		items, _ := m["items"].([]any)
		// 所有 item 的 level 都应为 high
		allHigh := true
		for _, it := range items {
			if m2, ok := it.(map[string]any); ok && m2["level"] != "high" {
				allHigh = false
			}
		}
		pass = pass && allHigh
		detail := fmt.Sprintf("status=200 items=%d allHigh=%v", len(items), allHigh)
		t.Logf("EP29 FilterLevelHigh: %s", detail)
		if !pass {
			t.Errorf("EP29 filter level FAILED: %s", detail)
		}
	})

	// EP29 错误：level 非法 → 400
	t.Run("EP29_InvalidLevel_400", func(t *testing.T) {
		resp := doReq(t, "GET", "/api/staff/chat/crisis-events?level=invalid", nil, staffToken)
		defer drainAndClose(resp)
		pass := resp.StatusCode == http.StatusBadRequest
		detail := fmt.Sprintf("status=%d (expected 400)", resp.StatusCode)
		t.Logf("EP29 InvalidLevel_400: %s", detail)
		if !pass {
			t.Errorf("EP29 invalid level FAILED: %s", detail)
		}
	})

	// EP29 错误：patient token → 403
	t.Run("EP29_PatientForbidden_403", func(t *testing.T) {
		resp := doReq(t, "GET", "/api/staff/chat/crisis-events", nil, patientToken)
		defer drainAndClose(resp)
		pass := resp.StatusCode == http.StatusForbidden
		detail := fmt.Sprintf("status=%d (expected 403)", resp.StatusCode)
		t.Logf("EP29 PatientForbidden_403: %s", detail)
		if !pass {
			t.Errorf("EP29 patient forbidden FAILED: %s", detail)
		}
	})

	// EP29 错误：匿名 → 401
	t.Run("EP29_NoAuth_401", func(t *testing.T) {
		resp := doReq(t, "GET", "/api/staff/chat/crisis-events", nil, "")
		defer drainAndClose(resp)
		pass := resp.StatusCode == http.StatusUnauthorized
		detail := fmt.Sprintf("status=%d (expected 401)", resp.StatusCode)
		t.Logf("EP29 NoAuth_401: %s", detail)
		if !pass {
			t.Errorf("EP29 no auth FAILED: %s", detail)
		}
	})

	// EP30: POST /api/staff/chat/crisis-events/{id}/handle → 200
	t.Run("EP30_HandleHappy", func(t *testing.T) {
		body := jsonBody(t, map[string]any{"note": "E2E 已处理"})
		resp := doReq(t, "POST", fmt.Sprintf("/api/staff/chat/crisis-events/%d/handle", crisisID), body, staffToken)
		defer drainAndClose(resp)
		pass := resp.StatusCode == http.StatusOK
		detail := fmt.Sprintf("status=%d (expected 200)", resp.StatusCode)
		t.Logf("EP30 HandleHappy: %s", detail)
		if !pass {
			t.Errorf("EP30 handle happy FAILED: %s", detail)
		}
	})

	// EP30 错误：不存在 → 404
	t.Run("EP30_NotFound_404", func(t *testing.T) {
		body := jsonBody(t, map[string]any{"note": "test"})
		resp := doReq(t, "POST", "/api/staff/chat/crisis-events/999999/handle", body, staffToken)
		defer drainAndClose(resp)
		pass := resp.StatusCode == http.StatusNotFound
		detail := fmt.Sprintf("status=%d (expected 404)", resp.StatusCode)
		t.Logf("EP30 NotFound_404: %s", detail)
		if !pass {
			t.Errorf("EP30 not found FAILED: %s", detail)
		}
	})

	// EP30 错误：patient token → 403
	t.Run("EP30_PatientForbidden_403", func(t *testing.T) {
		body := jsonBody(t, map[string]any{"note": "test"})
		resp := doReq(t, "POST", "/api/staff/chat/crisis-events/1/handle", body, patientToken)
		defer drainAndClose(resp)
		pass := resp.StatusCode == http.StatusForbidden
		detail := fmt.Sprintf("status=%d (expected 403)", resp.StatusCode)
		t.Logf("EP30 PatientForbidden_403: %s", detail)
		if !pass {
			t.Errorf("EP30 patient forbidden FAILED: %s", detail)
		}
	})

	// EP30 错误：匿名 → 401
	t.Run("EP30_NoAuth_401", func(t *testing.T) {
		body := jsonBody(t, map[string]any{"note": "test"})
		resp := doReq(t, "POST", "/api/staff/chat/crisis-events/1/handle", body, "")
		defer drainAndClose(resp)
		pass := resp.StatusCode == http.StatusUnauthorized
		detail := fmt.Sprintf("status=%d (expected 401)", resp.StatusCode)
		t.Logf("EP30 NoAuth_401: %s", detail)
		if !pass {
			t.Errorf("EP30 no auth FAILED: %s", detail)
		}
	})
}

// TestE2EAnonSourceStatus 使用隔离 Redis，状态查询不暴露历史内容，也不能跨设备访问。
func TestE2EAnonSourceStatus(t *testing.T) {
	articleID := setupChatSeed(t)
	device := uuid.NewString()
	request := func(method, path, deviceID string, body io.Reader, want int) *http.Response {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), method, apiURL+"/api/public/chat/"+path, body)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("X-Device-Id", deviceID)
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		assertStatus(t, resp, want)
		return resp
	}
	body := jsonBody(t, map[string]any{"message": "模拟窗口何时开放？", "selected_dept_id": 2})
	events := readSSEEvents(t, request("POST", "stream", device, body, http.StatusOK))
	if result := checkedResult(t, events); result.Code != "ANSWERED" || len(result.Refs) != 1 || result.Refs[0].ArticleID != articleID {
		t.Fatalf("匿名首轮引用不符: %+v", result)
	}
	sid := conversationID(t, events)
	path := "conversations/" + sid
	status := func(expected string) {
		t.Helper()
		resp := request("GET", path+"/source-status", device, nil, http.StatusOK)
		defer drainAndClose(resp)
		var data map[string]string
		if err := json.NewDecoder(resp.Body).Decode(&data); err != nil || len(data) != 1 || data["source_status"] != expected {
			t.Fatalf("匿名核验期望 %s，实际 %v: %v", expected, data, err)
		}
	}
	status("valid")
	drainAndClose(request("GET", path+"/source-status", uuid.NewString(), nil, http.StatusConflict))
	if _, err := e2ePool.Exec(t.Context(), `UPDATE articles SET is_deleted=true WHERE id::text=$1`, articleID); err != nil {
		t.Fatal(err)
	}
	status("expired")
	body = jsonBody(t, map[string]any{"message": "那周二呢", "conversation_id": sid})
	blocked := readSSEEvents(t, request("POST", "stream", device, body, http.StatusOK))
	if len(blocked) != 3 || blocked[1].Event != "error" || !strings.Contains(blocked[1].Data, "CHAT_SOURCES_EXPIRED") {
		t.Fatalf("匿名会话删除引用后仍可追问: %+v", blocked)
	}
	drainAndClose(request("DELETE", path, device, nil, http.StatusOK))
	drainAndClose(request("GET", path+"/source-status", device, nil, http.StatusConflict))
}
