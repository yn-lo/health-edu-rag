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

	check(own, "怎么查预约记录？", "复诊要带什么？", "在哪里看检验报告？")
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
