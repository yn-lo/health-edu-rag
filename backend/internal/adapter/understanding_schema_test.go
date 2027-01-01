package adapter

import (
	"encoding/json"
	"testing"

	"health-edu-rag/internal/shared/rag"
)

// 严格结构化输出要求每层对象声明所有必填字段，包含数组元素。
func TestStrictDecisionSchemas(t *testing.T) {
	var check func(string, map[string]any)
	check = func(path string, node map[string]any) {
		if branches, ok := node["anyOf"].([]any); ok {
			for _, branch := range branches {
				check(path, branch.(map[string]any))
			}
			return
		}
		switch node["type"] {
		case "array":
			check(path+"[]", node["items"].(map[string]any))
		case "object":
			props := node["properties"].(map[string]any)
			keys := map[string]bool{}
			for _, v := range node["required"].([]any) {
				keys[v.(string)] = true
			}
			if node["additionalProperties"] != false || len(keys) != len(props) {
				t.Errorf("%s: expected a closed object with every field required", path)
			}
			for k, v := range props {
				if !keys[k] {
					t.Errorf("%s.%s missing from required", path, k)
				}
				check(path+"."+k, v.(map[string]any))
			}
		}
	}
	for name, raw := range map[string]string{"decision": assessSchema, "review": reviewSchema, "answerSafety": answerSafetySchema, "safety": safetySchema} {
		var schema map[string]any
		if err := json.Unmarshal([]byte(raw), &schema); err != nil {
			t.Fatal(err)
		}
		check(name, schema)
	}
}

func TestAbsentReferenceIsZero(t *testing.T) {
	const raw = `{"safety_review_required":false,"decision":{"action":"ask","subject_turns":[],"turns":[],"query":"窗口何时开放"}}`
	result, kind := decodeAssessment(raw, rag.AssessInput{Message: "窗口何时开放"})
	if kind != "" || result.Target != "" || result.Action() != rag.ActionRetrieve {
		t.Fatalf("zero reference: %+v %s", result, kind)
	}
}

func TestRequestsRejectForeignFields(t *testing.T) {
	for _, raw := range []string{
		`{"action":"ask","query":"","turns":[],"subject_turns":[],"session_turn":1}`,
		`{"action":"ask","query":"","turns":[],"subject_turns":[],"question_turns":[]}`,
		`{"action":"reference","query":"","source_turn":1,"from_start":false,"reference":1,"item":2}`,
		`{"action":"repeat","source_turn":1,"from_start":false,"item":2,"quote":"","query":"改写"}`,
		`{"action":"reanswer","question_turns":[1],"from_start":true,"source_turn":1}`,
	} {
		var d decision
		if err := json.Unmarshal([]byte(raw), &d); err == nil {
			t.Fatal("混入其他分支字段", raw)
		}
	}
}
