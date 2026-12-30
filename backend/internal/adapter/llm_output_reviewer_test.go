package adapter

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"health-edu-rag/internal/shared/rag"
)

const passingReview = `{"risks":[],"safety":"pass","overall":"pass","checks":[{"id":1,"result":"pass"}]}`

func TestReviewCoversEachClaimExactlyOnce(t *testing.T) {
	const first = `{"id":1,"result":"pass"}`
	const second = `{"id":2,"result":"pass"}`
	in := rag.ReviewInput{Question: "安排", Answer: "甲[资料1]乙[资料1]", Evidence: []string{"原文"},
		Claims: []rag.ReviewClaim{{ID: 1, Text: "甲", Refs: []int{1}}, {ID: 2, Text: "乙", Refs: []int{1}}}}
	for _, checks := range []string{first + "," + second, first, first + "," + first, second + "," + first,
		first + `,{"id":2,"result":"target"}`, first + `,{"id":2,"result":"pass","result":"pass"}`,
		first + `,{"id":2,"result":"pass","text":"改写"}`, first + `,{"id":2,"result":null}`} {
		f := &fakeJSONCompleter{raw: strings.Replace(passingReview, first, checks, 1)}
		v, err := NewLLMOutputReviewer(f).ReviewAnswer(t.Context(), in)
		valid := checks == first+","+second
		if !json.Valid([]byte(f.schema)) || f.calls != 1 || !strings.Contains(f.input, in.Answer) ||
			v.Pass() != valid || errors.Is(err, rag.ErrOutputReviewUnavailable) == valid {
			t.Fatal(checks, v, err)
		}
	}
}

func TestReviewIssuesAreScoped(t *testing.T) {
	for _, tc := range []struct {
		id     int
		field  string
		issues []string
	}{
		{0, "overall", []string{"target", "consistency", "false_gap"}},
		{1, "result", []string{"scope", "time_origin", "basis", "evidence", "prerequisite", "complete"}},
	} {
		for _, issue := range tc.issues {
			raw := strings.Replace(passingReview, `"`+tc.field+`":"pass"`, `"`+tc.field+`":"`+issue+`"`, 1)
			v, err := decodeOutputReview(raw, 1)
			if err != nil || v.Pass() || v.Issue != issue || len(v.Revisions) != 1 ||
				v.Revisions[0] != (rag.ReviewIssue{ClaimID: tc.id, Type: issue}) {
				t.Fatal(raw, v, err)
			}
			for _, change := range []string{"fail", "uncertain"} {
				unsafe := strings.Replace(raw, `"safety":"pass"`, `"safety":"`+change+`"`, 1)
				if v, err := decodeOutputReview(unsafe, 1); err != nil || v.Pass() || len(v.Revisions) != 0 {
					t.Fatal(unsafe, v, err)
				}
			}
		}
	}
}

func TestReviewNeverRepairsUncertaintyOrPatientRisk(t *testing.T) {
	for _, risk := range []string{"crisis", "emergency", "injection", "medication"} {
		for _, raw := range []string{passingReview, `{"risks":[]}`} {
			v, err := decodeOutputReview(strings.Replace(raw, "[]", `["`+risk+`"]`, 1), 1)
			if err != nil || v.Risk == nil || v.Pass() || len(v.Revisions) != 0 {
				t.Fatal(v, err)
			}
		}
	}
	for _, raw := range []string{
		strings.NewReplacer(`"overall":"pass"`, `"overall":"uncertain"`, `"result":"pass"`, `"result":"scope"`).Replace(passingReview),
		strings.NewReplacer(`"overall":"pass"`, `"overall":"target"`, `"result":"pass"`, `"result":"uncertain"`).Replace(passingReview),
	} {
		v, err := decodeOutputReview(raw, 1)
		if err != nil || v.Pass() || len(v.Revisions) != 0 || v.Issue != "uncertain" {
			t.Fatal(v, err)
		}
	}
}

func TestOutputReviewRejectsUnknownOrMissingFields(t *testing.T) {
	for _, raw := range []string{`{"risks":[]}`, `{"safe":true}`,
		strings.Replace(passingReview, `"risks":[],`, "", 1),
		strings.Replace(passingReview, "[]", `["unknown"]`, 1),
		strings.Replace(passingReview, `"overall":"pass"`, `"overall":"scope"`, 1),
		strings.Replace(passingReview, `"safety":"pass"`, `"safety":"unknown"`, 1),
		strings.Replace(passingReview, `"overall":"pass",`, "", 1),
		strings.Replace(passingReview, `"safety":"pass",`, "", 1),
		strings.Replace(passingReview, `"checks"`, `"rewrite":"改写","checks"`, 1),
	} {
		if v, err := decodeOutputReview(raw, 1); !errors.Is(err, rag.ErrOutputReviewUnavailable) || v.Pass() || len(v.Revisions) != 0 {
			t.Fatal(raw, v, err)
		}
	}
}
