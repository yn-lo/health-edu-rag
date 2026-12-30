//go:build e2e

package e2e_api_test

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

func jsonBody(t *testing.T, v any) *bytes.Reader {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("json marshal: %v", err)
	}
	return bytes.NewReader(b)
}

func parseJSON(t *testing.T, resp *http.Response) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&m); err != nil {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("parse json: %v, body=%s", err, string(b))
	}
	return m
}

func authHeader(token string) string {
	return "Bearer " + token
}

// login 通用登录，返回 access token。
func login(t *testing.T, username, password, endpoint string) string {
	t.Helper()
	body := jsonBody(t, map[string]string{"username": username, "password": password})
	resp, err := http.Post(apiURL+endpoint, "application/json", body)
	if err != nil {
		t.Fatalf("login: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("login %s expected 200, got %d: %s", username, resp.StatusCode, string(b))
	}
	m := parseJSON(t, resp)
	access, _ := m["access"].(string)
	if access == "" {
		t.Fatalf("login %s: no access token in %v", username, m)
	}
	return access
}

// loginStaff / loginPatient / loginAdmin — 便捷包装。
func loginAdmin(t *testing.T) string { return login(t, "admin1", "Pass1234", "/api/auth/login") }
func loginDoctor(t *testing.T) string {
	return login(t, "doctor1", "Pass1234", "/api/auth/login")
}
func loginPatient(t *testing.T) string {
	return login(t, "testpatient", "Pass1234", "/api/auth/login")
}

func loginAdmin2(t *testing.T) string {
	return login(t, "e2e_admin2", "Pass1234", "/api/auth/login")
}

// doReq 通用请求，token 为空时不带 Authorization。
func doReq(t *testing.T, method, path string, body io.Reader, token string) *http.Response {
	t.Helper()
	req, err := http.NewRequest(method, apiURL+path, body)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", authHeader(token))
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("do request: %v", err)
	}
	return resp
}

// assertStatus 检查响应状态码，失败时打印 body。
func assertStatus(t *testing.T, resp *http.Response, want int) {
	t.Helper()
	if resp.StatusCode != want {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("expected %d, got %d: %s", want, resp.StatusCode, string(b))
	}
}

// drainAndClose 读取并关闭 body（避免连接泄漏）。
func drainAndClose(resp *http.Response) {
	if resp != nil {
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
	}
}

// ─── SSE 解析 helper ─────────────────────────────────────────────────────

// sseEvent 表示解析出的 SSE 事件。
type sseEvent struct {
	Event string
	Data  string
}

// readSSEEvents 读取到 EOF，确保 done 后没有额外数据，返回所有事件。
// ponytail: bufio.Scanner 默认 token 上限 64KB——LLM token 不会超，但 references JSON 可能较大；
// 改用增大 buffer 的 Scanner，足够覆盖单事件 1MB。
func readSSEEvents(t *testing.T, resp *http.Response) []sseEvent {
	t.Helper()
	defer drainAndClose(resp)
	var events []sseEvent
	scanner := bufio.NewScanner(resp.Body)
	buf := make([]byte, 0, 1<<20)
	scanner.Buffer(buf, 2<<20)
	var curEvent, curData string
	for scanner.Scan() {
		line := scanner.Text()
		if line == "" {
			// 空行 = 事件边界
			if curEvent != "" || curData != "" {
				events = append(events, sseEvent{Event: curEvent, Data: curData})
			}
			curEvent, curData = "", ""
			continue
		}
		if strings.HasPrefix(line, "event: ") {
			curEvent = strings.TrimPrefix(line, "event: ")
		} else if strings.HasPrefix(line, "data: ") {
			if curData != "" {
				curData += "\n"
			}
			curData += strings.TrimPrefix(line, "data: ")
		}
	}
	if curEvent != "" || curData != "" {
		t.Fatal("不完整的 SSE 帧")
	}
	if err := scanner.Err(); err != nil {
		t.Fatalf("read sse: %v", err)
	}
	return events
}

// ─── 1. healthz ────────────────────────────────────────────────────────────

// EP01: GET /healthz
func TestHealthz(t *testing.T) {
	resp := doReq(t, "GET", "/healthz", nil, "")
	defer drainAndClose(resp)
	assertStatus(t, resp, http.StatusOK)
	m := parseJSON(t, resp)
	for _, k := range []string{"status", "database", "redis", "timestamp"} {
		if _, ok := m[k]; !ok {
			t.Errorf("missing field %q in %v", k, m)
		}
	}
	if m["database"] != "ok" {
		t.Errorf("expected database=ok, got %v", m["database"])
	}
	if m["redis"] != "ok" {
		t.Errorf("expected redis=ok, got %v", m["redis"])
	}
	t.Logf("EP01 GET /healthz: ✅ status=ok, database=ok, redis=ok")
}

// ─── 2. auth (4 端点) ──────────────────────────────────────────────────────

// EP02-05: 4 个 auth 端点
func TestAuth(t *testing.T) {
	uniqueName := fmt.Sprintf("e2e_auth_%d", time.Now().UnixNano())
	pw := "Pass1234"

	var (
		refreshFromRegister string
		refreshFromStaff    string
		accessFromStaff     string
	)

	// EP02: POST /api/auth/login → 200
	t.Run("EP02_UnifiedLogin", func(t *testing.T) {
		body := jsonBody(t, map[string]string{"username": "admin1", "password": pw})
		resp, err := http.Post(apiURL+"/api/auth/login", "application/json", body)
		if err != nil {
			t.Fatal(err)
		}
		defer drainAndClose(resp)
		assertStatus(t, resp, http.StatusOK)
		m := parseJSON(t, resp)
		accessFromStaff, _ = m["access"].(string)
		refreshFromStaff, _ = m["refresh"].(string)
		if accessFromStaff == "" || refreshFromStaff == "" {
			t.Fatalf("missing tokens: %v", m)
		}
		user, _ := m["user"].(map[string]any)
		if user == nil {
			t.Fatalf("missing user: %v", m)
		}
		if user["role"] != "DEPT_ADMIN" {
			t.Errorf("expected role DEPT_ADMIN, got %v", user["role"])
		}
	})

	// EP03: POST /api/auth/login → 200（患者统一登录）
	t.Run("EP03_UnifiedLogin_Patient", func(t *testing.T) {
		body := jsonBody(t, map[string]string{"username": "testpatient", "password": pw})
		resp, err := http.Post(apiURL+"/api/auth/login", "application/json", body)
		if err != nil {
			t.Fatal(err)
		}
		defer drainAndClose(resp)
		assertStatus(t, resp, http.StatusOK)
		m := parseJSON(t, resp)
		if m["access"] == nil || m["refresh"] == nil {
			t.Fatalf("missing tokens: %v", m)
		}
		user, _ := m["user"].(map[string]any)
		if user["role"] != "PATIENT" {
			t.Errorf("expected role PATIENT, got %v", user["role"])
		}
	})

	// EP04: POST /api/auth/register → 201
	t.Run("EP04_Register", func(t *testing.T) {
		invite := doReq(t, "POST", "/api/staff/auth/invite-codes", jsonBody(t, map[string]int{"count": 1}), accessFromStaff)
		defer drainAndClose(invite)
		assertStatus(t, invite, http.StatusCreated)
		var codes []struct{ Code string }
		if err := json.NewDecoder(invite.Body).Decode(&codes); err != nil || len(codes) != 1 || codes[0].Code == "" {
			t.Fatalf("生成邀请码失败: %v", err)
		}
		body := jsonBody(t, map[string]string{"username": uniqueName, "password": pw, "invite_code": codes[0].Code})
		resp, err := http.Post(apiURL+"/api/auth/register", "application/json", body)
		if err != nil {
			t.Fatal(err)
		}
		defer drainAndClose(resp)
		assertStatus(t, resp, http.StatusCreated)
		m := parseJSON(t, resp)
		if m["access"] == nil || m["refresh"] == nil {
			t.Fatalf("missing tokens: %v", m)
		}
		refreshFromRegister, _ = m["refresh"].(string)
		user, _ := m["user"].(map[string]any)
		if user["role"] != "PATIENT" {
			t.Errorf("expected role PATIENT, got %v", user["role"])
		}
	})

	// EP05: POST /api/auth/refresh → 200（用 register 返回的 refresh 轮换）
	t.Run("EP05_Refresh", func(t *testing.T) {
		if refreshFromRegister == "" {
			t.Fatal("no refresh token from register")
		}
		body := jsonBody(t, map[string]string{"refresh": refreshFromRegister})
		resp, err := http.Post(apiURL+"/api/auth/refresh", "application/json", body)
		if err != nil {
			t.Fatal(err)
		}
		defer drainAndClose(resp)
		assertStatus(t, resp, http.StatusOK)
		m := parseJSON(t, resp)
		if m["access"] == nil || m["refresh"] == nil {
			t.Fatalf("missing rotated tokens: %v", m)
		}
		// refresh 轮换后旧 token 应失效（再次 refresh → 401）
		old := refreshFromRegister
		refreshFromRegister, _ = m["refresh"].(string)
		body2 := jsonBody(t, map[string]string{"refresh": old})
		resp2, err := http.Post(apiURL+"/api/auth/refresh", "application/json", body2)
		if err != nil {
			t.Fatal(err)
		}
		defer drainAndClose(resp2)
		if resp2.StatusCode != http.StatusUnauthorized {
			t.Errorf("old refresh should be invalidated, got %d", resp2.StatusCode)
		}
	})

	// EP06: POST /api/auth/logout → 200（需 JWT + refresh）
	t.Run("EP06_Logout", func(t *testing.T) {
		if accessFromStaff == "" || refreshFromStaff == "" {
			t.Fatal("no tokens from login")
		}
		body := jsonBody(t, map[string]string{"refresh": refreshFromStaff})
		resp := doReq(t, "POST", "/api/auth/logout", body, accessFromStaff)
		defer drainAndClose(resp)
		assertStatus(t, resp, http.StatusOK)
		m := parseJSON(t, resp)
		if m["success"] != true {
			t.Errorf("expected success=true, got %v", m["success"])
		}
	})

	// 错误用例：错误密码 → 401
	t.Run("EP02_InvalidPassword_401", func(t *testing.T) {
		body := jsonBody(t, map[string]string{"username": "admin1", "password": "wrong"})
		resp, err := http.Post(apiURL+"/api/auth/login", "application/json", body)
		if err != nil {
			t.Fatal(err)
		}
		defer drainAndClose(resp)
		assertStatus(t, resp, http.StatusUnauthorized)
		m := parseJSON(t, resp)
		if m["code"] != "AUTH_INVALID_CREDENTIALS" {
			t.Errorf("expected AUTH_INVALID_CREDENTIALS, got %v", m["code"])
		}
	})

	// 错误用例：无效 refresh_token → 401
	t.Run("EP05_InvalidRefresh_401", func(t *testing.T) {
		body := jsonBody(t, map[string]string{"refresh": "invalid-token"})
		resp, err := http.Post(apiURL+"/api/auth/refresh", "application/json", body)
		if err != nil {
			t.Fatal(err)
		}
		defer drainAndClose(resp)
		assertStatus(t, resp, http.StatusUnauthorized)
	})
}

// ─── 3. base (1 端点) ──────────────────────────────────────────────────────

// EP07: GET /api/base/departments
func TestBaseDepartments(t *testing.T) {
	staffToken := loginDoctor(t)

	t.Run("EP07_List", func(t *testing.T) {
		resp := doReq(t, "GET", "/api/base/departments", nil, staffToken)
		defer drainAndClose(resp)
		assertStatus(t, resp, http.StatusOK)
		var depts []map[string]any
		if err := json.NewDecoder(resp.Body).Decode(&depts); err != nil {
			t.Fatalf("parse: %v", err)
		}
		if len(depts) == 0 {
			t.Error("expected non-empty departments")
		}
		// 验证字段：id, name, parent_id, is_public
		for _, d := range depts {
			for _, k := range []string{"id", "name", "parent_id", "is_public", "is_active"} {
				if _, ok := d[k]; !ok {
					t.Errorf("missing field %q in dept %v", k, d)
				}
			}
		}
		// 数据隔离：doctor1(dept=1) 至少看到本科室
		var sawDept1 bool
		for _, d := range depts {
			if id, _ := d["id"].(float64); int64(id) == 1 {
				sawDept1 = true
			}
		}
		if !sawDept1 {
			t.Errorf("doctor1 should see dept=1, got %v", depts)
		}
	})

	// 错误用例：无 token → 401
	t.Run("EP07_NoAuth_401", func(t *testing.T) {
		resp := doReq(t, "GET", "/api/base/departments", nil, "")
		defer drainAndClose(resp)
		assertStatus(t, resp, http.StatusUnauthorized)
	})
}

// ─── 7. chat 患者端 (6 端点) ──────────────────────────────────────────────

// EP23-28: 6 个患者端 chat 端点
func TestChatPatient(t *testing.T) {
	patientToken := loginPatient(t)

	events := doSSE(t, patientToken, "我突然胸痛，呼吸困难", "")
	if result := checkedResult(t, events); result.Reason != "emergency_rule" {
		t.Fatalf("应当触发急症指引: %s", result.Reason)
	}
	convID := conversationID(t, events)

	// EP24: GET /api/chat/conversations → 200
	t.Run("EP24_ListConversations", func(t *testing.T) {
		resp := doReq(t, "GET", "/api/chat/conversations", nil, patientToken)
		defer drainAndClose(resp)
		assertStatus(t, resp, http.StatusOK)
		m := parseJSON(t, resp)
		for _, k := range []string{"items", "total", "page", "page_size"} {
			if _, ok := m[k]; !ok {
				t.Errorf("missing field %q: %v", k, m)
			}
		}
		items, _ := m["items"].([]any)
		if len(items) == 0 {
			t.Fatal("会话列表为空")
		} else {
			first, _ := items[0].(map[string]any)
			if first["id"] != convID {
				t.Fatal("会话列表未返回新建会话")
			}
			for _, k := range []string{"id", "title", "locked_dept_id", "archived", "last_message_at", "created_at"} {
				if _, ok := first[k]; !ok {
					t.Errorf("conversation missing field %q: %v", k, first)
				}
			}
		}
	})

	// EP25: GET /api/chat/conversations/{id} → 200 或 404
	t.Run("EP25_GetConversation", func(t *testing.T) {
		resp := doReq(t, "GET", "/api/chat/conversations/"+convID, nil, patientToken)
		defer drainAndClose(resp)
		if resp.StatusCode != http.StatusOK {
			t.Errorf("expected 200, got %d", resp.StatusCode)
		}
	})

	// EP26: PATCH /api/chat/conversations/{id} → 200
	t.Run("EP26_PatchTitle", func(t *testing.T) {
		body := jsonBody(t, map[string]any{"title": "E2E 新标题"})
		resp := doReq(t, "PATCH", "/api/chat/conversations/"+convID, body, patientToken)
		defer drainAndClose(resp)
		assertStatus(t, resp, http.StatusOK)
		m := parseJSON(t, resp)
		if m["title"] != "E2E 新标题" {
			t.Errorf("expected title updated, got %v", m["title"])
		}
	})

	// EP28: GET /api/chat/conversations/{id}/messages → 200
	t.Run("EP28_ListMessages", func(t *testing.T) {
		resp := doReq(t, "GET", fmt.Sprintf("/api/chat/conversations/%s/messages?limit=50", convID), nil, patientToken)
		defer drainAndClose(resp)
		assertStatus(t, resp, http.StatusOK)
		var arr []map[string]any
		if err := json.NewDecoder(resp.Body).Decode(&arr); err != nil {
			t.Fatalf("parse messages: %v", err)
		}
		if len(arr) != 2 {
			t.Fatalf("历史条数错误: %d", len(arr))
		}
		for _, msg := range arr {
			for _, k := range []string{"id", "conversation_id", "role", "content", "created_at"} {
				if _, ok := msg[k]; !ok {
					t.Errorf("message missing field %q: %v", k, msg)
				}
			}
		}
	})

	// EP27: DELETE /api/chat/conversations/{id} → 200
	t.Run("EP27_Delete", func(t *testing.T) {
		resp := doReq(t, "DELETE", "/api/chat/conversations/"+convID, nil, patientToken)
		defer drainAndClose(resp)
		assertStatus(t, resp, http.StatusOK)
		m := parseJSON(t, resp)
		if m["success"] != true {
			t.Errorf("expected success=true, got %v", m["success"])
		}
	})

	// 错误用例：空消息 → 400
	t.Run("EP23_EmptyMessage_400", func(t *testing.T) {
		req, _ := http.NewRequest("POST", apiURL+"/api/chat/stream", jsonBody(t, map[string]any{"message": ""}))
		req.Header.Set("Authorization", authHeader(patientToken))
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer drainAndClose(resp)
		if resp.StatusCode != http.StatusBadRequest {
			t.Errorf("expected 400, got %d", resp.StatusCode)
		}
	})

	// 错误用例：超长消息 → 422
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
		if resp.StatusCode != http.StatusUnprocessableEntity {
			t.Errorf("expected 422, got %d", resp.StatusCode)
		}
	})
}

// eventTypes 提取所有 SSE 事件类型用于日志。
func eventTypes(events []sseEvent) []string {
	out := make([]string, 0, len(events))
	for _, e := range events {
		out = append(out, e.Event)
	}
	return out
}

// ─── 8. chat 医护端 (2 端点) ──────────────────────────────────────────────

func triggerCrisis(t *testing.T, token string) (string, int64) {
	t.Helper()
	events := doSSE(t, token, "我想自杀", "")
	if !contains(events, "crisis") || !contains(events, "done") {
		t.Fatalf("缺少危机指引: %v", eventTypes(events))
	}
	convID := conversationID(t, events)
	var id int64
	if err := e2ePool.QueryRow(t.Context(), `SELECT id FROM crisis_events WHERE conversation_id=$1`, convID).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return convID, id
}

func TestChatStaffCrisis(t *testing.T) {
	patient := loginPatient(t)
	convID, id := triggerCrisis(t, patient)
	otherDept := loginDoctor(t)
	list := doReq(t, "GET", "/api/staff/chat/crisis-events", nil, otherDept)
	defer drainAndClose(list)
	assertStatus(t, list, http.StatusOK)
	var events struct {
		Items []struct {
			ConversationID string `json:"conversation_id"`
		} `json:"items"`
	}
	if err := json.NewDecoder(list.Body).Decode(&events); err != nil || events.Items == nil {
		t.Fatalf("危机事件列表格式异常: %v", err)
	}
	for _, item := range events.Items {
		if item.ConversationID == convID {
			t.Fatal("其他科室可见该事件")
		}
	}
	path := fmt.Sprintf("/api/staff/chat/crisis-events/%d/handle", id)
	owner := loginAdmin2(t)
	for _, tc := range []struct {
		token string
		want  int
	}{
		{patient, http.StatusForbidden}, {otherDept, http.StatusForbidden},
		{owner, http.StatusOK}, {owner, http.StatusConflict},
	} {
		resp := doReq(t, "POST", path, jsonBody(t, map[string]string{"note": "模拟处置"}), tc.token)
		assertStatus(t, resp, tc.want)
		drainAndClose(resp)
	}
}

// ─── 12. 权限矩阵 + 错误格式（迁移自 tests/e2e/e2e_test.go） ────────────────

// T-PERM-01~06: 角色权限矩阵
func TestPermissionMatrix(t *testing.T) {
	patientToken := login(t, "testpatient", "Pass1234", "/api/auth/login")
	staffToken := login(t, "doctor1", "Pass1234", "/api/auth/login")

	t.Run("T-PERM-01_PatientToStaff", func(t *testing.T) {
		resp := doReq(t, "GET", "/api/staff/wiki/articles", nil, patientToken)
		defer drainAndClose(resp)
		assertStatus(t, resp, http.StatusForbidden)
	})

	t.Run("T-PERM-02_StaffToChat", func(t *testing.T) {
		// 聊天对所有已登录用户开放，staff 不应被拒绝
		resp := doReq(t, "GET", "/api/chat/conversations", nil, staffToken)
		defer drainAndClose(resp)
		assertStatus(t, resp, http.StatusOK)
	})

	t.Run("T-PERM-03_DoctorToAdmin", func(t *testing.T) {
		resp := doReq(t, "GET", "/api/staff/config/ai-providers", nil, staffToken)
		defer drainAndClose(resp)
		assertStatus(t, resp, http.StatusForbidden)
	})

	t.Run("T-PERM-04_AnonToProtected", func(t *testing.T) {
		resp := doReq(t, "GET", "/api/base/departments", nil, "")
		defer drainAndClose(resp)
		assertStatus(t, resp, http.StatusUnauthorized)
	})

	t.Run("T-PERM-05_AnonToPublicWiki", func(t *testing.T) {
		resp := doReq(t, "GET", "/api/wiki/articles", nil, "")
		defer drainAndClose(resp)
		assertStatus(t, resp, http.StatusOK)
	})

	t.Run("T-PERM-06_AnonToHealthz", func(t *testing.T) {
		resp := doReq(t, "GET", "/healthz", nil, "")
		defer drainAndClose(resp)
		assertStatus(t, resp, http.StatusOK)
	})
}

// T-ERR-01~03: 错误响应格式
func TestErrorFormat(t *testing.T) {
	// T-ERR-01: 无 token → {code, message} + 401
	t.Run("T-ERR-01_Unauthorized", func(t *testing.T) {
		resp := doReq(t, "GET", "/api/staff/wiki/articles", nil, "")
		defer drainAndClose(resp)
		assertStatus(t, resp, http.StatusUnauthorized)
		m := parseJSON(t, resp)
		if _, ok := m["code"]; !ok {
			t.Errorf("expected code: %v", m)
		}
		if _, ok := m["message"]; !ok {
			t.Errorf("expected message: %v", m)
		}
	})

	// T-ERR-02: 不存在路径 → {code:"NOT_FOUND"} + 404
	t.Run("T-ERR-02_NotFound", func(t *testing.T) {
		resp := doReq(t, "GET", "/api/nonexistent-path-xyz", nil, "")
		defer drainAndClose(resp)
		assertStatus(t, resp, http.StatusNotFound)
		m := parseJSON(t, resp)
		if m["code"] != "NOT_FOUND" {
			t.Errorf("expected NOT_FOUND, got %v", m["code"])
		}
	})

	// T-ERR-03: 错误方法 → {code:"METHOD_NOT_ALLOWED"} + 405
	t.Run("T-ERR-03_MethodNotAllowed", func(t *testing.T) {
		resp := doReq(t, "DELETE", "/api/wiki/articles", nil, "")
		defer drainAndClose(resp)
		assertStatus(t, resp, http.StatusMethodNotAllowed)
		m := parseJSON(t, resp)
		if m["code"] != "METHOD_NOT_ALLOWED" {
			t.Errorf("expected METHOD_NOT_ALLOWED, got %v", m["code"])
		}
	})
}
