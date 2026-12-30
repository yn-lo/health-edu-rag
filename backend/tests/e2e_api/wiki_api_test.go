//go:build e2e

package e2e_api_test

import (
	"fmt"
	"io"
	"net/http"
	"testing"
	"time"
)

// ─── 4. wiki 公开 (2 端点) ────────────────────────────────────────────────

// EP08-09: GET /api/wiki/articles, GET /api/wiki/articles/{id}
func TestWikiPublic(t *testing.T) {

	// EP08: GET /api/wiki/articles
	articleID := setupChatSeed(t)
	t.Run("EP08_List", func(t *testing.T) {
		resp := doReq(t, "GET", "/api/wiki/articles?department_id=2&page=1&page_size=10", nil, "")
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
			t.Fatal("expected non-empty items, seed articles missing")
		}
		first, _ := items[0].(map[string]any)
		for _, k := range []string{"id", "title", "summary", "department_id", "view_count", "version"} {
			if _, ok := first[k]; !ok {
				t.Errorf("article missing field %q: %v", k, first)
			}
		}
		if fmt.Sprint(first["id"]) != articleID || first["version"] != float64(1) || first["title"] != "模拟窗口说明" {
			t.Fatalf("列表未命中指定的已发布文章: %v", first)
		}
	})

	// EP09: GET /api/wiki/articles/{id}
	t.Run("EP09_Detail", func(t *testing.T) {
		resp := doReq(t, "GET", "/api/wiki/articles/"+articleID, nil, "")
		defer drainAndClose(resp)
		assertStatus(t, resp, http.StatusOK)
		m := parseJSON(t, resp)
		if fmt.Sprint(m["id"]) != articleID || m["version"] != float64(1) || m["content"] != "模拟窗口周一开放。" {
			t.Fatalf("文章详情与发布快照不符: %v", m)
		}
		for _, k := range []string{"id", "title", "content", "summary", "view_count", "department_id", "version"} {
			if _, ok := m[k]; !ok {
				t.Errorf("detail missing field %q: %v", k, m)
			}
		}
	})

	// 错误用例：不存在的 id → 404
	t.Run("EP09_NotFound_404", func(t *testing.T) {
		resp := doReq(t, "GET", "/api/wiki/articles/9999999", nil, "")
		defer drainAndClose(resp)
		assertStatus(t, resp, http.StatusNotFound)
	})
}

// ─── 5. wiki 医护文章 (8 端点) ────────────────────────────────────────────

// EP10-17: 8 个医护端文章端点（含状态机验证）
func TestWikiStaffArticles(t *testing.T) {
	doctor1Token := loginDoctor(t)
	admin1Token := loginAdmin(t)

	var (
		draftID       float64 // 主流程文章 ID
		draftVersion  float64
		rejectID      float64 // reject 流程文章 ID
		archiveID     float64 // archive 流程文章 ID
		invalidTranID float64 // 状态非法转换测试
	)

	// EP10: POST /api/staff/wiki/articles → 201（创建草稿）
	t.Run("EP10_Create", func(t *testing.T) {
		body := jsonBody(t, map[string]any{
			"title":           fmt.Sprintf("E2E_Create_%d", time.Now().UnixNano()),
			"content":         "测试文章内容",
			"department_id":   1,
			"allow_reference": false,
		})
		resp := doReq(t, "POST", "/api/staff/wiki/articles", body, doctor1Token)
		defer drainAndClose(resp)
		assertStatus(t, resp, http.StatusCreated)
		m := parseJSON(t, resp)
		draftID, _ = m["id"].(float64)
		if draftID == 0 {
			t.Fatalf("expected id: %v", m)
		}
		if m["status"] != "draft" {
			t.Errorf("expected status=draft, got %v", m["status"])
		}
		if m["author_id"] == nil {
			t.Errorf("expected author_id: %v", m)
		}
	})

	// EP11: GET /api/staff/wiki/articles → 200
	t.Run("EP11_ListMine", func(t *testing.T) {
		resp := doReq(t, "GET", "/api/staff/wiki/articles", nil, doctor1Token)
		defer drainAndClose(resp)
		assertStatus(t, resp, http.StatusOK)
		m := parseJSON(t, resp)
		if _, ok := m["items"]; !ok {
			t.Errorf("expected items: %v", m)
		}
	})

	// EP12: PUT /api/staff/wiki/articles/{id} → 200（更新草稿）
	t.Run("EP12_Update", func(t *testing.T) {
		if draftID == 0 {
			t.Fatal("no draftID")
		}
		body := jsonBody(t, map[string]any{"title": "E2E 更新后的标题"})
		resp := doReq(t, "PUT", fmt.Sprintf("/api/staff/wiki/articles/%d", int64(draftID)), body, doctor1Token)
		defer drainAndClose(resp)
		assertStatus(t, resp, http.StatusOK)
		m := parseJSON(t, resp)
		draftVersion, _ = m["version"].(float64)
		if draftVersion <= 0 {
			t.Fatal("更新文章后缺少有效版本号")
		}
		if m["title"] != "E2E 更新后的标题" {
			t.Errorf("expected title updated, got %v", m["title"])
		}
	})

	// EP13: POST /api/staff/wiki/articles/{id}/submit → 200（draft→pending）
	t.Run("EP13_Submit", func(t *testing.T) {
		if draftID == 0 {
			t.Fatal("no draftID")
		}
		resp := doReq(t, "POST", fmt.Sprintf("/api/staff/wiki/articles/%d/submit", int64(draftID)), nil, doctor1Token)
		defer drainAndClose(resp)
		assertStatus(t, resp, http.StatusOK)
		m := parseJSON(t, resp)
		if m["success"] != true {
			t.Errorf("expected success=true, got %v", m["success"])
		}
	})

	// 错误用例：自审 → 403
	t.Run("EP14_SelfApprove_403", func(t *testing.T) {
		if draftID == 0 {
			t.Fatal("no draftID")
		}
		body := jsonBody(t, map[string]any{"version": draftVersion})
		resp := doReq(t, "POST", fmt.Sprintf("/api/staff/wiki/articles/%d/approve", int64(draftID)), body, doctor1Token)
		defer drainAndClose(resp)
		assertStatus(t, resp, http.StatusForbidden)
		m := parseJSON(t, resp)
		if m["code"] != "WIKI_REVIEW_FORBIDDEN" {
			t.Errorf("expected WIKI_REVIEW_FORBIDDEN (non-admin self-review not allowed), got %v", m["code"])
		}
	})

	// 错误用例：状态非法转换（draft 状态直接 archive → 409）
	t.Run("EP17_InvalidTransition_409", func(t *testing.T) {
		// 创建新草稿
		body := jsonBody(t, map[string]any{
			"title":         fmt.Sprintf("E2E_InvalidTran_%d", time.Now().UnixNano()),
			"content":       "测试非法转换",
			"department_id": 1,
		})
		resp := doReq(t, "POST", "/api/staff/wiki/articles", body, doctor1Token)
		defer drainAndClose(resp)
		if resp.StatusCode != http.StatusCreated {
			b, _ := io.ReadAll(resp.Body)
			t.Fatalf("create: expected 201, got %d: %s", resp.StatusCode, string(b))
		}
		m := parseJSON(t, resp)
		invalidTranID, _ = m["id"].(float64)

		// draft 状态 archive → 409
		resp2 := doReq(t, "POST", fmt.Sprintf("/api/staff/wiki/articles/%d/archive", int64(invalidTranID)), nil, admin1Token)
		defer drainAndClose(resp2)
		if resp2.StatusCode != http.StatusConflict {
			t.Errorf("archive draft expected 409, got %d", resp2.StatusCode)
		}
	})

	// EP14: POST /api/staff/wiki/articles/{id}/approve → 200（pending→published，admin1 审）
	t.Run("EP14_Approve", func(t *testing.T) {
		if draftID == 0 {
			t.Fatal("no draftID")
		}
		body := jsonBody(t, map[string]any{"note": "E2E 审核通过", "version": draftVersion})
		resp := doReq(t, "POST", fmt.Sprintf("/api/staff/wiki/articles/%d/approve", int64(draftID)), body, admin1Token)
		defer drainAndClose(resp)
		assertStatus(t, resp, http.StatusOK)
	})

	// EP15: POST /api/staff/wiki/articles/{id}/reject → 200（pending→draft，需新文章）
	t.Run("EP15_Reject", func(t *testing.T) {
		// 创建新文章 → submit → reject
		createBody := jsonBody(t, map[string]any{
			"title":         fmt.Sprintf("E2E_Reject_%d", time.Now().UnixNano()),
			"content":       "待驳回文章",
			"department_id": 1,
		})
		createResp := doReq(t, "POST", "/api/staff/wiki/articles", createBody, doctor1Token)
		defer drainAndClose(createResp)
		if createResp.StatusCode != http.StatusCreated {
			b, _ := io.ReadAll(createResp.Body)
			t.Fatalf("create: expected 201, got %d: %s", createResp.StatusCode, string(b))
		}
		cm := parseJSON(t, createResp)
		rejectID, _ = cm["id"].(float64)
		version, ok := cm["version"].(float64)
		if !ok || version <= 0 {
			t.Fatal("创建文章后缺少有效版本号")
		}

		submitResp := doReq(t, "POST", fmt.Sprintf("/api/staff/wiki/articles/%d/submit", int64(rejectID)), nil, doctor1Token)
		drainAndClose(submitResp)
		if submitResp.StatusCode != http.StatusOK {
			t.Fatalf("submit: expected 200, got %d", submitResp.StatusCode)
		}

		rejectURL := fmt.Sprintf("/api/staff/wiki/articles/%d/reject", int64(rejectID))
		for _, tc := range []struct {
			body map[string]any
			want int
		}{
			{map[string]any{"reason": "缺少版本"}, http.StatusUnprocessableEntity},
			{map[string]any{"reason": "错误版本", "version": version + 1}, http.StatusConflict},
		} {
			rejected := doReq(t, "POST", rejectURL, jsonBody(t, tc.body), admin1Token)
			drainAndClose(rejected)
			if rejected.StatusCode != tc.want {
				t.Fatalf("reject: expected %d, got %d", tc.want, rejected.StatusCode)
			}
		}
		rejectBody := jsonBody(t, map[string]any{"reason": "E2E 内容需要修改", "version": version})
		resp := doReq(t, "POST", rejectURL, rejectBody, admin1Token)
		defer drainAndClose(resp)
		assertStatus(t, resp, http.StatusOK)
	})

	// EP17: POST /api/staff/wiki/articles/{id}/archive → 200（published→archived）
	t.Run("EP17_Archive", func(t *testing.T) {
		// 创建新文章 → submit → approve → archive
		createBody := jsonBody(t, map[string]any{
			"title":         fmt.Sprintf("E2E_Archive_%d", time.Now().UnixNano()),
			"content":       "待归档文章",
			"department_id": 1,
		})
		createResp := doReq(t, "POST", "/api/staff/wiki/articles", createBody, doctor1Token)
		defer drainAndClose(createResp)
		if createResp.StatusCode != http.StatusCreated {
			b, _ := io.ReadAll(createResp.Body)
			t.Fatalf("create: expected 201, got %d: %s", createResp.StatusCode, string(b))
		}
		cm := parseJSON(t, createResp)
		archiveID, _ = cm["id"].(float64)

		submitResp := doReq(t, "POST", fmt.Sprintf("/api/staff/wiki/articles/%d/submit", int64(archiveID)), nil, doctor1Token)
		drainAndClose(submitResp)

		approveBody := jsonBody(t, map[string]any{"note": "approve for archive", "version": cm["version"]})
		approveResp := doReq(t, "POST", fmt.Sprintf("/api/staff/wiki/articles/%d/approve", int64(archiveID)), approveBody, admin1Token)
		assertStatus(t, approveResp, http.StatusOK)
		drainAndClose(approveResp)

		resp := doReq(t, "POST", fmt.Sprintf("/api/staff/wiki/articles/%d/archive", int64(archiveID)), nil, admin1Token)
		defer drainAndClose(resp)
		assertStatus(t, resp, http.StatusOK)
	})

	// EP16: DELETE /api/staff/wiki/articles/{id} → 200（软删除）
	t.Run("EP16_Delete", func(t *testing.T) {
		if draftID == 0 {
			t.Fatal("no draftID")
		}
		resp := doReq(t, "DELETE", fmt.Sprintf("/api/staff/wiki/articles/%d", int64(draftID)), nil, doctor1Token)
		defer drainAndClose(resp)
		assertStatus(t, resp, http.StatusOK)
		m := parseJSON(t, resp)
		if m["success"] != true {
			t.Errorf("expected success=true, got %v", m["success"])
		}
	})

	// 错误用例：非本科室创建 → 403
	t.Run("EP10_CrossDept_403", func(t *testing.T) {
		body := jsonBody(t, map[string]any{
			"title":         "E2E 跨科室",
			"content":       "should fail",
			"department_id": 2, // doctor1 在 dept=1，无权在 dept=2 创建
		})
		resp := doReq(t, "POST", "/api/staff/wiki/articles", body, doctor1Token)
		defer drainAndClose(resp)
		assertStatus(t, resp, http.StatusForbidden)
	})

	// 错误用例：必填字段缺失 → 422
	t.Run("EP10_MissingFields_422", func(t *testing.T) {
		body := jsonBody(t, map[string]any{"summary": "只有摘要"})
		resp := doReq(t, "POST", "/api/staff/wiki/articles", body, doctor1Token)
		defer drainAndClose(resp)
		assertStatus(t, resp, http.StatusUnprocessableEntity)
	})
}

// ─── 6. wiki 引用授权 (5 端点) ────────────────────────────────────────────

// EP18-22: 5 个引用授权端点
// 测试场景：doctor1(dept=1) 创建带 allow_reference 的文章 → 发布 →
// admin2(dept=2) 引用 dept=1 的文章到 dept=2（待源科室审批）→
// admin1(dept=1, 源科室 admin) 撤销引用。
func TestWikiReferences(t *testing.T) {
	doctor1Token := loginDoctor(t)
	admin1Token := loginAdmin(t)
	admin2Token := loginAdmin2(t)

	var (
		refID          float64
		publishedArtID float64 // allow_reference=true 且 published 的文章
	)

	// 准备：创建 allow_reference=true 的文章并发布
	t.Run("Setup_PublishArticle", func(t *testing.T) {
		body := jsonBody(t, map[string]any{
			"title":           fmt.Sprintf("E2E_Ref_%d", time.Now().UnixNano()),
			"content":         "可引用的文章",
			"department_id":   1,
			"allow_reference": true,
		})
		resp := doReq(t, "POST", "/api/staff/wiki/articles", body, doctor1Token)
		defer drainAndClose(resp)
		if resp.StatusCode != http.StatusCreated {
			b, _ := io.ReadAll(resp.Body)
			t.Fatalf("setup create: expected 201, got %d: %s", resp.StatusCode, string(b))
		}
		m := parseJSON(t, resp)
		publishedArtID, _ = m["id"].(float64)

		subResp := doReq(t, "POST", fmt.Sprintf("/api/staff/wiki/articles/%d/submit", int64(publishedArtID)), nil, doctor1Token)
		assertStatus(t, subResp, http.StatusOK)
		drainAndClose(subResp)
		appResp := doReq(t, "POST", fmt.Sprintf("/api/staff/wiki/articles/%d/approve", int64(publishedArtID)),
			jsonBody(t, map[string]any{"note": "for ref test", "version": m["version"]}), admin1Token)
		assertStatus(t, appResp, http.StatusOK)
		drainAndClose(appResp)
	})

	// EP18: POST /api/staff/wiki/references → 201（待源科室审批）
	t.Run("EP18_Apply", func(t *testing.T) {
		if publishedArtID == 0 {
			t.Fatal("no published article")
		}
		body := jsonBody(t, map[string]any{
			"article_id":     int64(publishedArtID),
			"target_dept_id": 2,
		})
		resp := doReq(t, "POST", "/api/staff/wiki/references", body, admin2Token)
		defer drainAndClose(resp)
		assertStatus(t, resp, http.StatusCreated)
		m := parseJSON(t, resp)
		refID, _ = m["id"].(float64)
		if refID == 0 {
			t.Fatalf("expected ref id: %v", m)
		}
		if m["status"] != "pending" {
			t.Errorf("expected status=pending, got %v", m["status"])
		}
		if m["source_dept_id"] != float64(1) {
			t.Errorf("expected source_dept_id=1, got %v", m["source_dept_id"])
		}
		if m["target_dept_id"] != float64(2) {
			t.Errorf("expected target_dept_id=2, got %v", m["target_dept_id"])
		}
	})

	// EP19: GET /api/staff/wiki/references → 200
	t.Run("EP19_List", func(t *testing.T) {
		resp := doReq(t, "GET", "/api/staff/wiki/references", nil, admin1Token)
		defer drainAndClose(resp)
		assertStatus(t, resp, http.StatusOK)
		m := parseJSON(t, resp)
		if _, ok := m["items"]; !ok {
			t.Errorf("expected items: %v", m)
		}
	})

	// 错误用例：重复引用 → 409（待审批时不可重复申请）
	t.Run("EP18_Duplicate_409", func(t *testing.T) {
		if publishedArtID == 0 {
			t.Fatal("no published article")
		}
		body := jsonBody(t, map[string]any{
			"article_id":     int64(publishedArtID),
			"target_dept_id": 2,
		})
		resp := doReq(t, "POST", "/api/staff/wiki/references", body, admin2Token)
		defer drainAndClose(resp)
		assertStatus(t, resp, http.StatusConflict)
	})

	// 错误用例：DOCTOR 不可审核 → 403
	t.Run("EP20_DoctorApprove_403", func(t *testing.T) {
		if refID == 0 {
			t.Fatal("no refID")
		}
		body := jsonBody(t, map[string]any{"note": "doctor tries"})
		resp := doReq(t, "POST", fmt.Sprintf("/api/staff/wiki/references/%d/approve", int64(refID)), body, doctor1Token)
		defer drainAndClose(resp)
		assertStatus(t, resp, http.StatusForbidden)
	})

	// 错误用例：目标科室 admin 尝试 approve → 403
	t.Run("EP20_TargetDeptApprove_403", func(t *testing.T) {
		if refID == 0 {
			t.Fatal("no refID")
		}
		body := jsonBody(t, map[string]any{"note": "target dept tries"})
		resp := doReq(t, "POST", fmt.Sprintf("/api/staff/wiki/references/%d/approve", int64(refID)), body, admin2Token)
		defer drainAndClose(resp)
		assertStatus(t, resp, http.StatusForbidden)
	})

	t.Run("EP20_SourceDeptApprove", func(t *testing.T) {
		resp := doReq(t, "POST", fmt.Sprintf("/api/staff/wiki/references/%d/approve", int64(refID)),
			jsonBody(t, map[string]string{"note": "同意引用"}), admin1Token)
		defer drainAndClose(resp)
		assertStatus(t, resp, http.StatusOK)
	})

	// EP20: 已 approved 的引用再次 approve → 409（仅 pending 可审批）
	t.Run("EP20_ApproveAlreadyApproved_409", func(t *testing.T) {
		if refID == 0 {
			t.Fatal("no refID")
		}
		body := jsonBody(t, map[string]any{"note": "E2E 测试备注"})
		resp := doReq(t, "POST", fmt.Sprintf("/api/staff/wiki/references/%d/approve", int64(refID)), body, admin1Token)
		defer drainAndClose(resp)
		assertStatus(t, resp, http.StatusConflict)
	})

	// EP21: 已 approved 的引用 reject → 409（仅 pending 可驳回）
	t.Run("EP21_RejectAlreadyApproved_409", func(t *testing.T) {
		if refID == 0 {
			t.Fatal("no refID")
		}
		rejectBody := jsonBody(t, map[string]any{"reason": "E2E 不允许引用"})
		rejectResp := doReq(t, "POST", fmt.Sprintf("/api/staff/wiki/references/%d/reject", int64(refID)), rejectBody, admin1Token)
		defer drainAndClose(rejectResp)
		assertStatus(t, rejectResp, http.StatusConflict)
	})

	// EP22: DELETE /api/staff/wiki/references/{id} → 200（approved→revoked）
	t.Run("EP22_Revoke", func(t *testing.T) {
		if refID == 0 {
			t.Fatal("no refID")
		}
		resp := doReq(t, "DELETE", fmt.Sprintf("/api/staff/wiki/references/%d", int64(refID)), nil, admin1Token)
		defer drainAndClose(resp)
		assertStatus(t, resp, http.StatusOK)
	})

	// 错误用例：reason 缺失 reject → 422 或 409（已 revoked）
	t.Run("EP21_MissingReason_422", func(t *testing.T) {
		if refID == 0 {
			t.Fatal("no refID")
		}
		body := jsonBody(t, map[string]any{"reason": ""})
		resp := doReq(t, "POST", fmt.Sprintf("/api/staff/wiki/references/%d/reject", int64(refID)), body, admin1Token)
		defer drainAndClose(resp)
		if resp.StatusCode != http.StatusUnprocessableEntity && resp.StatusCode != http.StatusConflict {
			t.Errorf("expected 422 or 409 (already revoked), got %d", resp.StatusCode)
		}
	})
}
