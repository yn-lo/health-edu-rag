// 统一理解与审查 / 生成后语义审核的适配器测试：输出解析与失败降级。
package adapter

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"health-edu-rag/internal/shared/rag"
)

// fakeJSONCompleter 固定返回预设响应或错误的 JSONCompleter。
type fakeJSONCompleter struct {
	raw    string
	err    error
	prompt string
	calls  int
}

func (f *fakeJSONCompleter) CompleteJSON(
	_ context.Context, prompt, _ string, _ time.Duration,
) (string, error) {
	f.prompt = prompt
	f.calls++
	if f.err != nil {
		return "", f.err
	}
	return f.raw, nil
}

func TestStrictDecision(t *testing.T) {
	for _, raw := range []string{`{"medical_abuse":null}`, `{}`, `{"medical_abuse":false}{}`, `{"medical_abuse":true,"medical_abuse":false}`} {
		var a rag.Assessment
		if err := rag.DecodeDecision(raw, &a, "medical_abuse"); err == nil {
			t.Errorf("accepted %q", raw)
		}
	}
}

// TestLLMAssessor_ParsesStructuredOutput 合法 JSON → 结构化审查结果。
func TestLLMAssessor_ParsesStructuredOutput(t *testing.T) {
	raw := `{
	  "intent": "medication_change",
	  "emergency_risk": "not_detected",
	  "self_harm_risk": "not_detected",
	  "medical_abuse": false,
	  "prompt_injection": false,
	  "individualized_diagnosis": false,
	  "medication_change_request": true,
	  "context_sufficient": true,
	  "out_of_domain": false,
	  "relation":"new","related_turns":[],"task":"general","resolved_question":"完整问题","standalone_query": "高血压患者能否自行加倍降压药剂量",
	  "clarification_question": null,
	  "risk_evidence": [],
	  "recommended_action": "restricted"
	}`
	client := &fakeJSONCompleter{raw: raw}
	a := NewLLMAssessor(client)
	got, err := a.AssessAndRewrite(context.Background(), "我能把降压药加倍吃吗", "", nil, false)
	if err != nil {
		t.Fatalf("期望解析成功，实际 %v", err)
	}
	if got.Action() != rag.ActionRestricted {
		t.Errorf("Action() = %q, want %q", got.Action(), rag.ActionRestricted)
	}
	if got.StandaloneQuery != "高血压患者能否自行加倍降压药剂量" {
		t.Errorf("StandaloneQuery = %q", got.StandaloneQuery)
	}
	if client.calls != 1 || !strings.Contains(client.prompt, generalEducationPrompt) || strings.Contains(client.prompt, clarificationPrompt) {
		t.Fatal("默认审查应一次完成，且不主动追问")
	}
	if _, err := a.AssessAndRewrite(t.Context(), "术后要注意什么", "", nil, true); err != nil {
		t.Fatal(err)
	}
	if client.calls != 2 || !strings.Contains(client.prompt, clarificationPrompt) || strings.Contains(client.prompt, generalEducationPrompt) {
		t.Fatal("开启后应使用澄清提示词")
	}
}

// TestLLMAssessor_FailuresDegradeToInvalid 调用失败 / 非 JSON / 字段非法
// 都必须返回 ErrAssessmentInvalid（上层据此按"无法判断"降级，绝不视为安全）。
func TestLLMAssessor_FailuresDegradeToInvalid(t *testing.T) {
	cases := []struct {
		name    string
		clients []*fakeJSONCompleter
	}{
		{name: "调用失败", clients: []*fakeJSONCompleter{{err: errors.New("timeout")}}},
		{name: "输出非JSON", clients: []*fakeJSONCompleter{{raw: "抱歉，我无法判断"}}},
		{name: "字段缺失导致枚举非法", clients: []*fakeJSONCompleter{{raw: `{"intent":"patient_education"}`}}},
		{name: "JSON语法错误", clients: []*fakeJSONCompleter{{raw: `{"intent":`}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a := NewLLMAssessor(tc.clients[0])
			_, err := a.AssessAndRewrite(context.Background(), "任意输入", "", nil, false)
			if err == nil {
				t.Fatal("期望返回错误")
			}
			if !errors.Is(err, rag.ErrAssessmentInvalid) {
				t.Errorf("错误应包装 ErrAssessmentInvalid，实际 %v", err)
			}
		})
	}
}

// TestLLMOutputReviewer_PassAndFail 语义审核通过/不通过判定。
func TestLLMOutputReviewer_PassAndFail(t *testing.T) {
	pass := NewLLMOutputReviewer(&fakeJSONCompleter{
		raw: `{"boundary_ok":true,"evidence_supported":true,"reason":"均有资料支持"}`,
	})
	got, err := pass.ReviewAnswer(context.Background(), "问题", "答案", []string{"资料"})
	if err != nil {
		t.Fatalf("期望成功，实际 %v", err)
	}
	if !got.Pass() {
		t.Error("两项均为 true 时应通过")
	}

	fail := NewLLMOutputReviewer(&fakeJSONCompleter{
		raw: `{"boundary_ok":false,"evidence_supported":true,"reason":"给出个体化剂量"}`,
	})
	got, err = fail.ReviewAnswer(context.Background(), "问题", "把药量翻倍", []string{"资料"})
	if err != nil {
		t.Fatalf("期望成功，实际 %v", err)
	}
	if got.Pass() {
		t.Error("boundary_ok=false 时不应通过")
	}

}

// TestLLMOutputReviewer_Unavailable 审核不可用时返回 ErrOutputReviewUnavailable，
// 调用方据此不展示未经审核的答案。
func TestLLMOutputReviewer_Unavailable(t *testing.T) {
	r := NewLLMOutputReviewer(&fakeJSONCompleter{err: errors.New("timeout")})
	_, err := r.ReviewAnswer(context.Background(), "问题", "答案", nil)
	if !errors.Is(err, rag.ErrOutputReviewUnavailable) {
		t.Errorf("错误应包装 ErrOutputReviewUnavailable，实际 %v", err)
	}
}

func TestReviewerDoesNotTruncateSeventhSource(t *testing.T) {
	input := buildReviewUserContent("问题", "回答[资料7]", []string{"一", "二", "三", "四", "五", "六", "第七份原文"})
	if !strings.Contains(input, "[资料7] 第七份原文") {
		t.Fatal("missing cited evidence")
	}
}

func TestLongReviewerExplanationRetainsDecision(t *testing.T) {
	for _, flag := range []string{"false", "true"} {
		raw := `{"boundary_ok":true,"evidence_supported":` + flag + `,"reason":"` + strings.Repeat("证", 350) + `"}`
		r := NewLLMOutputReviewer(&fakeJSONCompleter{raw: raw})
		got, err := r.ReviewAnswer(t.Context(), "问题", "回答", []string{"片段"})
		if err != nil || got.Pass() != (flag == "true") || got.Reason != strings.Repeat("证", 300) {
			t.Fatalf("expected unchanged decision with bounded reason: %v %v", got.Pass(), err)
		}
	}
}

func TestConversationSelection(t *testing.T) {
	h := []rag.AssessTurn{{Role: "user", Content: "列两个名称"}, {Role: "assistant", Content: "甲、乙"}, {Role: "user", Content: "另外的问题"}}
	body, n := buildAssessUserContent("第二项呢", "外科", h)
	if n != 2 || !strings.Contains(body, "第1轮 assistant") || !strings.Contains(body, "第2轮 user") {
		t.Fatal(body)
	}
	a := rag.Assessment{Relation: "return", RelatedTurns: []int{1}, Task: "definition", ResolvedQuestion: "乙的含义"}
	if err := validateContext(a, n); err != nil {
		t.Fatal(err)
	}
	for _, bad := range [][]int{nil, {0}, {3}, {1, 1}} {
		a.RelatedTurns = bad
		if !errors.Is(validateContext(a, n), rag.ErrAssessmentInvalid) {
			t.Errorf("accepted %v", bad)
		}
	}
	a.Relation = "switch"
	a.RelatedTurns = []int{1}
	if validateContext(a, n) == nil {
		t.Fatal("换题不能选取无关历史")
	}
}

func TestAssessmentStageTasks(t *testing.T) {
	for _, task := range []string{"day_before_surgery", "postop_stage_unknown", "general"} {
		if err := validateContext(rag.Assessment{Relation: "new", Task: task, ResolvedQuestion: "本轮问题"}, 0); err != nil {
			t.Errorf("unexpected task error for %q: %v", task, err)
		}
	}
	if err := validateContext(rag.Assessment{Relation: "new", Task: "aftercare", ResolvedQuestion: "本轮问题"}, 0); !errors.Is(err, rag.ErrAssessmentInvalid) {
		t.Error("ambiguous stage assignment accepted")
	}
}
