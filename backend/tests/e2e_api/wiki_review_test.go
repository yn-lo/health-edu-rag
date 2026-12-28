//go:build e2e

package e2e_api_test

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/pgvector/pgvector-go"

	"health-edu-rag/internal/di"
	"health-edu-rag/internal/domain/wiki/repository"
)

// 在 TestMain 创建的临时库中模拟已应用旧版 schema 的实例，走启动迁移与真实审核接口。
func TestLegacyArticleReview(t *testing.T) {
	ctx := t.Context()
	admin := loginAdmin(t)
	const staff = "/api/staff/wiki/articles"
	const public = "/api/wiki/articles"
	const search = "?search=legacy-review-"
	var id int64
	err := e2ePool.QueryRow(ctx, `INSERT INTO articles
		(title,content,author_id,department_id,status,version,published_at,published_version,
		 published_title,published_content,published_content_risk,applicable_population)
		SELECT 'legacy-review-old','原文',id,1,'published',7,now(),7,'legacy-review-old','原文','normal','已核对人群'
		FROM users WHERE username='doctor1' RETURNING id`).Scan(&id)
	if err != nil {
		t.Fatal(err)
	}
	path := fmt.Sprintf("/%d", id)
	vec := make([]float32, 1024)
	vec[0] = 1
	_, err = e2ePool.Exec(ctx, `INSERT INTO article_chunks
		(article_id,chunk_index,content,embedding,embedding_model,version)
		VALUES ($1,0,'原文',$2,'legacy-review',7)`, id, pgvector.NewVector(vec))
	if err != nil {
		t.Fatal(err)
	}
	_, err = e2ePool.Exec(ctx, `INSERT INTO articles
		(title,content,author_id,department_id,status,published_at,published_applicable_population,is_deleted)
		SELECT 'legacy-review-'||v.label,'对照',u.id,v.dept,v.status,v.pub,v.population,v.deleted
		FROM users u CROSS JOIN (VALUES
			('new',1,'pending',NULL::timestamptz,NULL::text,false),
			('other',2,'published',now(),NULL,false),
			('undated',1,'published',NULL,NULL,false),
			('empty',1,'published',now(),'',false),
			('draft',1,'draft',now(),NULL,false),
			('archived',1,'archived',now(),NULL,false),
			('deleted',1,'published',now(),NULL,true)
		) v(label,dept,status,pub,population,deleted) WHERE u.username='doctor1'`)
	if err != nil {
		t.Fatal(err)
	}

	request := func(method, url, token string, version, want int) map[string]any {
		t.Helper()
		var resp *http.Response
		if version == 0 {
			resp = doReq(t, method, url, nil, token)
		} else {
			resp = doReq(t, method, url, jsonBody(t, map[string]int{"version": version}), token)
		}
		defer drainAndClose(resp)
		assertStatus(t, resp, want)
		return parseJSON(t, resp)
	}
	checkVisible := func(visible bool) {
		t.Helper()
		want, status := 0, http.StatusNotFound
		if visible {
			want, status = 1, http.StatusOK
		}
		request("GET", public+path, "", 0, status)
		if page := request("GET", public+search, "", 0, 200); page["total"] != float64(want) {
			t.Fatalf("患者列表异常: %v", page)
		}
		hits, err := repository.NewChunkRepo(e2ePool).SearchByVector(ctx, vec, 10, []int64{1}, 0, "legacy-review")
		if err != nil || len(hits) != want || (visible && (hits[0].ArticleID != id || hits[0].ApplicablePopulation != "已核对人群")) {
			t.Fatalf("检索命中与审核状态不符: %v, %v", hits, err)
		}
	}
	queue := staff + search + "&status=pending&page_size=1"
	checkVisible(false)
	if page := request("GET", queue, admin, 0, 200); page["total"] != float64(1) {
		t.Fatalf("升级前应只有首次送审稿件: %v", page)
	}
	// 强制重放一次迁移，已入队记录不得再次变动。
	for range 2 {
		if _, err := e2ePool.Exec(ctx, "DELETE FROM schema_applied WHERE file='requeue_legacy_articles.sql'"); err != nil {
			t.Fatal(err)
		}
		if err := di.ApplySchema(ctx, e2ePool.Config().ConnString(), "development", ""); err != nil {
			t.Fatal(err)
		}
	}
	page := request("GET", queue, admin, 0, 200)
	if page["total"] != float64(3) || page["legacy_review_count"] != float64(2) {
		t.Fatalf("本科室待审总数和复审数不符: %v", page)
	}
	undated := request("GET", staff+search+"undated&status=pending", admin, 0, 200)
	if undated["total"] != float64(1) || undated["legacy_review_count"] != float64(1) {
		t.Fatalf("无发布时间的旧文未识别为复审: %v", undated)
	}
	var submits int
	err = e2ePool.QueryRow(ctx, `SELECT count(*) FROM article_audit_logs
		WHERE article_id=$1 AND action='submit' AND operator_id=0 AND to_status='pending'`, id).Scan(&submits)
	if err != nil || submits != 1 {
		t.Fatalf("重复升级只应记一次系统送审: %d, %v", submits, err)
	}
	detail := request("GET", staff+path, admin, 0, 200)
	if detail["needs_legacy_review"] != true || detail["version"] != float64(7) || detail["content"] != "原文" {
		t.Fatalf("复审稿件信息有误: %v", detail)
	}
	request("POST", staff+path+"/approve", loginAdmin2(t), 7, 403)
	request("POST", staff+path+"/approve", admin, 6, 409)
	checkVisible(false)
	request("POST", staff+path+"/approve", admin, 7, 200)
	request("POST", staff+path+"/approve", admin, 7, 409)
	checkVisible(true)
	if page := request("GET", queue, admin, 0, 200); page["total"] != float64(2) || page["legacy_review_count"] != float64(1) {
		t.Fatalf("审核后队列异常: %v", page)
	}
	var queued, audited bool
	err = e2ePool.QueryRow(ctx, `SELECT EXISTS(SELECT FROM vectorize_outbox WHERE article_id=$1),
		EXISTS(SELECT FROM article_audit_logs WHERE article_id=$1 AND action='publish')`, id).Scan(&queued, &audited)
	if err != nil || !queued || !audited {
		t.Fatalf("发布后缺少向量化任务或审核记录: %v, %v, %v", queued, audited, err)
	}
}
