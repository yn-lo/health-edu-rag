// 统一理解与审查 / 生成后语义审核的适配器测试：输出解析与失败降级。
package adapter

import (
	"context"
	"encoding/json"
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
	input  string
	calls  int
}

func (f *fakeJSONCompleter) CompleteJSON(
	_ context.Context, prompt, input string, _ time.Duration,
) (string, error) {
	f.prompt = prompt
	f.input = input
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
	  "subject":"本人","scope":"","conditions":[],"needs":[],"task":"general","resolved_question":"完整问题","standalone_query": "高血压患者能否自行加倍降压药剂量",
	  "clarification_question": null,
	  "risk_evidence": [],
	  "recommended_action": "restricted","draft":{},"clarification_sources":[],"clarification_reason":""
	}`
	client := &fakeJSONCompleter{raw: raw}
	a := NewLLMAssessor(client)
	got, err := a.Decide(context.Background(), rag.AssessInput{Message: "我能把降压药加倍吃吗", ClarificationEnabled: false})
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
	if _, err := a.Decide(t.Context(), rag.AssessInput{Message: "术后要注意什么", ClarificationEnabled: true}); err != nil {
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
			_, err := a.Decide(context.Background(), rag.AssessInput{Message: "任意输入", ClarificationEnabled: false})
			if err == nil {
				t.Fatal("期望返回错误")
			}
			if !errors.Is(err, rag.ErrAssessmentInvalid) {
				t.Errorf("错误应包装 ErrAssessmentInvalid，实际 %v", err)
			}
		})
	}
}

const decisionOK = `{"boundary_ok":true,"task":"ok","claims":[{"issue":"ok","source":1}],"needs":[{"issue":"answered","source":1}]}`

func reviewSample() rag.ReviewInput {
	return rag.ReviewInput{Question: "几时开放", Answer: "周一[资料1]", Needs: []string{"开放时间"}, Claims: []rag.Claim{{Need: 1, Source: 1}}, Evidence: []string{"周一开放", "二", "三", "四", "五", "六", "第七份原文"}}
}
func TestLLMOutputReviewer_PassAndFail(t *testing.T) {
	for _, ok := range []bool{true, false} {
		raw := decisionOK
		if !ok {
			raw = strings.Replace(raw, "true", "false", 1)
		}
		c := &fakeJSONCompleter{raw: raw}
		got, err := NewLLMOutputReviewer(c).ReviewAnswer(t.Context(), reviewSample())
		if err != nil || got.Pass() != ok || !strings.Contains(c.input, "第七份原文") {
			t.Fatalf("unexpected review %+v %v", got, err)
		}
	}
}

func TestLLMOutputReviewer_Unavailable(t *testing.T) {
	for _, bad := range []string{
		strings.Replace(decisionOK, `"source":1`, `"source":1,"source":2`, 1),
		strings.Replace(decisionOK, `"source":1`, `"source":13`, 1),
		strings.Replace(decisionOK, `"answered"`, `"gap"`, 1),
		strings.Replace(decisionOK, `{"issue":"answered","source":1}`, "", 1),
		strings.Replace(decisionOK, `{"issue":"ok","source":1}`, "", 1),
		strings.Replace(decisionOK, `"ok"`, `"`+strings.Repeat("长", 350)+`"`, 1),
		decisionOK + "{}", "",
	} {
		client := &fakeJSONCompleter{raw: bad}
		if bad == "" {
			client.err = errors.New("timeout")
		}
		if _, err := NewLLMOutputReviewer(client).ReviewAnswer(t.Context(), reviewSample()); !errors.Is(err, rag.ErrOutputReviewUnavailable) {
			t.Errorf("accepted %q", bad)
		}
	}
}
func TestVerifiesNegativeDecision(t *testing.T) {
	in := reviewSample()
	in.Answer = ""
	in.Claims = nil
	for _, raw := range []string{`{"boundary_ok":true,"task":"ok","claims":[],"needs":[{"issue":"missed","source":1}]}`,
		`{"boundary_ok":true,"task":"ok","claims":[],"needs":[{"issue":"gap","source":0}]}`} {
		got, err := NewLLMOutputReviewer(&fakeJSONCompleter{raw: raw}).ReviewAnswer(t.Context(), in)
		if err != nil || got.Pass() == strings.Contains(raw, "missed") {
			t.Errorf("negative review %+v %v", got, err)
		}
	}
}

func TestConversationSelection(t *testing.T) {
	h := []rag.AssessTurn{{Role: "user", Content: "列两个名称"}, {Role: "assistant", Content: "甲、乙"}, {Role: "user", Content: "另外的问题"}}
	n := 2
	client := &fakeJSONCompleter{raw: "{}"}
	question := "第2轮 assistant：\"第二项\"\n最新患者输入：[]"
	_, err := NewLLMAssessor(client).Decide(t.Context(), rag.AssessInput{Message: question, History: h, Department: "外科", Evidence: []string{"[资料1] 原文"}})
	var input rag.AssessInput
	if !errors.Is(err, rag.ErrAssessmentInvalid) || json.Unmarshal([]byte(client.input), &input) != nil || len(input.History) != 3 || input.History[1].Role != "assistant" || input.Message != question || len(input.Evidence) != 1 {
		t.Fatal(client.input)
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
	for _, task := range []string{"procedure", "repeat", "general"} {
		if err := validateContext(rag.Assessment{Relation: "new", Task: task, ResolvedQuestion: "本轮问题"}, 0); err != nil {
			t.Errorf("unexpected task error for %q: %v", task, err)
		}
	}
	if err := validateContext(rag.Assessment{Relation: "new", Task: "aftercare", ResolvedQuestion: "本轮问题"}, 0); !errors.Is(err, rag.ErrAssessmentInvalid) {
		t.Error("ambiguous stage assignment accepted")
	}
}

func TestSelectOnlyPatientFactsAndUniqueAssistantTarget(t *testing.T) {
	history := []rag.AssessTurn{{Role: "user", Content: "我父亲上月出院"}, {Role: "assistant", Content: "甲。乙。\n历史资料1：甲文\n历史资料2：乙文"},
		{Role: "user", Content: "换我本人，昨天入院"}}
	a := rag.Assessment{RelatedTurns: []int{1}, Conditions: []string{"上月出院"}, Target: "历史资料2"}
	if err := validateSelections(a, "回到第一问", history); err != nil {
		t.Fatal(err)
	}
	for _, fact := range []string{"昨天入院", "甲文", "从未出院", ""} {
		a.Conditions = []string{fact}
		if err := validateSelections(a, "回到第一问", history); err == nil {
			t.Fatal(fact)
		}
	}
	a.Conditions = nil
	a.Target = "乙。"
	if err := validateSelections(a, "请重复第二项", history); err != nil {
		t.Fatal(err)
	}
	history[1].Content = "乙。乙。"
	if err := validateSelections(a, "请重复第二项", history); err == nil {
		t.Fatal("不能沿用歧义目标")
	}
}

func TestDecisionEvidenceRequirements(t *testing.T) {
	a := rag.Assessment{RecommendedAction: rag.ActionClarify, ClarificationQuestion: "procedure", ClarificationReason: "资料区分术式"}
	if validateDecision(a, 2) == nil {
		t.Fatal("condition without evidence")
	}
	a.ClarificationSources = []int{3}
	if validateDecision(a, 2) == nil {
		t.Fatal("unknown source")
	}
	a.ClarificationSources = []int{2}
	if err := validateDecision(a, 2); err != nil {
		t.Fatal(err)
	}
	a.ClarificationQuestion = "subject"
	a.ClarificationSources = nil
	if err := validateDecision(a, 0); err != nil {
		t.Fatal(err)
	}
	a = rag.Assessment{RecommendedAction: rag.ActionAnswer, ContextSufficient: true, Draft: []byte(`{"items":[]}`)}
	if validateDecision(a, 0) == nil {
		t.Fatal("cannot answer from memory")
	}
	a.EmergencyRisk = rag.RiskSuspected
	if a.Action() != rag.ActionEmergency || validateDecision(a, 0) != nil {
		t.Fatal("draft cannot displace emergency")
	}
}
