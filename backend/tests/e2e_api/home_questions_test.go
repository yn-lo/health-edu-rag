//go:build e2e

package e2e_api_test

import (
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"

	"health-edu-rag/internal/domain/wiki/repository"
)

func TestHomeQuestions(t *testing.T) {
	const staff = "/api/staff/config/home-questions"
	const public = "/api/public/home-questions"
	const own = "?department_id=1"
	const other = "?department_id=2"
	admin := login(t, "admin", "Pass1234", "/api/auth/login")
	dept := loginAdmin(t)
	request := func(method, path, token, body string, status int) *http.Response {
		t.Helper()
		var data io.Reader
		if body != "" {
			data = strings.NewReader(body)
		}
		res := doReq(t, method, path, data, token)
		t.Cleanup(func() { drainAndClose(res) })
		assertStatus(t, res, status)
		return res
	}
	check := func(scope string, want ...string) {
		t.Helper()
		res := request("GET", public+scope, "", "", 200)
		var items []struct{ Text string }
		if err := json.NewDecoder(res.Body).Decode(&items); err != nil || items == nil {
			t.Fatalf("expected an array, got %+v: %v", items, err)
		}
		var got []string
		for _, item := range items {
			got = append(got, item.Text)
		}
		if !slices.Equal(got, want) {
			t.Fatalf("scope %s got %v, want %v", scope, got, want)
		}
	}

	// 初始推荐不能展示未配置的办事示例。仅命中当前可用的已发布快照。
	var articleID int64
	err := e2ePool.QueryRow(t.Context(), `INSERT INTO articles
		(title, content, author_id, department_id, status, published_at, published_version,
		 published_title,published_content,published_content_risk,published_applicable_population)
		SELECT '未审稿', '正文', id, 1, 'published', now(), 2, '示例', '正文', 'normal', ''
		FROM users WHERE username='doctor1' RETURNING id`).Scan(&articleID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = e2ePool.Exec(t.Context(), `INSERT INTO article_chunks
		(article_id,chunk_index,content,content_hash,embedding,embedding_model,version)
		VALUES ($1,0,'正文','example',array_fill(1.0::real, ARRAY[1024])::vector,'demo',1)`, articleID); err != nil {
		t.Fatal(err)
	}
	chunks := repository.NewChunkRepo(e2ePool)
	checkSource := func(id int64, title string, n int) {
		t.Helper()
		hits, err := chunks.SummaryByTitle(t.Context(), id, title)
		if err != nil || len(hits) != n || n == 1 && (hits[0].ArticleID != articleID || hits[0].Version != 2) {
			t.Fatalf("unexpected summary source: %d hits, %v", len(hits), err)
		}
	}
	checkSource(1, "示例", 0)
	check(own)
	if _, err = e2ePool.Exec(t.Context(), `UPDATE article_chunks SET version=2 WHERE article_id=$1`, articleID); err != nil {
		t.Fatal(err)
	}
	checkSource(1, "示例", 1)
	checkSource(2, "示例", 0)
	var anchor int64
	if err := e2ePool.QueryRow(t.Context(), "SELECT id FROM article_chunks WHERE article_id=$1", articleID).Scan(&anchor); err != nil {
		t.Fatal(err)
	}
	for dept, want := range map[int64]int{1: 1, 2: 0} {
		hits, err := chunks.Adjacent(t.Context(), dept, []int64{anchor})
		if err != nil || len(hits) != want {
			t.Fatalf("adjacent %d: %v %v", dept, len(hits), err)
		}
	}
	checkSource(1, "未审稿", 0)
	check(own, "《示例》讲了哪几点？")
	check(other)
	if _, err = e2ePool.Exec(t.Context(), `DELETE FROM articles WHERE id=$1`, articleID); err != nil {
		t.Fatal(err)
	}
	for _, scope := range []string{"", other} {
		request("GET", staff+scope, dept, "", 403)
		request("PUT", staff+scope, dept, `{"items":[]}`, 403)
	}
	for _, query := range []string{"?department_id=0", "?department_id=", own + "&department_id=2", "?department=2"} {
		request("PUT", staff+query, admin, `{"items":[]}`, 422)
	}
	request("PUT", staff, admin, `{"inherit":true}`, 422)
	request("PUT", staff, admin, `{"items":[{"text":" 全院问题 ","icon":"calendar","enabled":true}]}`, 200)
	check(own, "全院问题")
	request("PUT", staff+own, dept, `{"items":[
		{"text":"问题二","icon":"message","enabled":true},
		{"text":"隐藏","icon":"pill","enabled":false},
		{"text":"问题一","icon":"report","enabled":true}
	]}`, 200)
	check(own, "问题二", "问题一")
	check(other, "全院问题")
	request("PUT", staff+own, admin, `{"items":[]}`, 200)
	check(own)
	reset := parseJSON(t, request("PUT", staff+own, dept, `{"inherit":true}`, 200))
	if reset["inherited"] != true {
		t.Fatal("未恢复继承")
	}
	check(own, "全院问题")
	request("GET", public+"?department_id=999999", "", "", 404)
	request("PUT", staff+"?department_id=999999", admin, `{"items":[]}`, 404)

	// 科室已配置后转为私有或停用，公开接口不能继续暴露原有问题。
	var id int64
	if err := e2ePool.QueryRow(t.Context(),
		`INSERT INTO departments (name, is_public) VALUES ('推荐问题测试', true) RETURNING id`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	scope := "?department_id=" + strconv.FormatInt(id, 10)
	request("PUT", staff+scope, admin, `{"items":[{"text":"科室问题","icon":"pill","enabled":true}]}`, 200)
	check(scope, "科室问题")
	for _, active := range []bool{true, false} {
		if _, err := e2ePool.Exec(t.Context(), `UPDATE departments SET is_public=$1, is_active=$2 WHERE id=$3`,
			!active, active, id); err != nil {
			t.Fatal(err)
		}
		request("GET", public+scope, "", "", 404)
		request("PUT", staff+scope, admin, `{"items":[]}`, 404)
	}
	if _, err := e2ePool.Exec(t.Context(), `DELETE FROM departments WHERE id=$1`, id); err != nil {
		t.Fatal(err)
	}
}
