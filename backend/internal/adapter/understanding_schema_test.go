package adapter

import (
	"encoding/json"
	"testing"

	"health-edu-rag/internal/shared/rag"
)

// 严格结构化输出要求每层对象声明所有必填字段，包含数组元素。
func TestStrictUnderstandingSchema(t *testing.T) {
	var schema map[string]any
	if err := json.Unmarshal([]byte(assessSchema), &schema); err != nil {
		t.Fatal(err)
	}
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
	check("decision", schema)
}

func TestAbsentReferenceIsZero(t *testing.T) {
	const raw = `{"safety_review_required":false,"decision":{"action":"understood","origins":[],"subject_turns":[],"session_turn":0,"turns":[],"source_turn":0,"item":0,"quote":"","reference":0,"requests":[{"question":"窗口何时开放","purpose":"education","topic":"","stage":""}]}}`
	result, kind := decodeAssessment(raw, rag.AssessInput{Message: "窗口何时开放"})
	if kind != "" || result.Target != "" || result.Action() != rag.ActionRetrieve {
		t.Fatalf("zero reference: %+v %s", result, kind)
	}
}
