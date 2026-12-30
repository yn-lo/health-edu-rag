package adapter

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"health-edu-rag/internal/shared/rag"
)

const passingReview = `{"risks":[],"safety":"pass","overall":"pass","checks":[{"id":1,"applies":"general","quote":"","result":"pass"}]}`

func TestReviewCoversEachClaimExactlyOnce(t *testing.T) {
	const first = `{"id":1,"applies":"general","quote":"","result":"pass"}`
	const second = `{"id":2,"applies":"general","quote":"","result":"pass"}`
	in := rag.ReviewInput{Question: "安排", Answer: "甲[资料1]乙[资料1]", Evidence: []string{"原文"},
		Claims: []rag.ReviewClaim{{ID: 1, Text: "甲", Refs: []int{1}}, {ID: 2, Text: "乙", Refs: []int{1}}}}
	for _, checks := range []string{first + "," + second, first, first + "," + first, second + "," + first,
		first + `,{"id":2,"applies":"general","quote":"","result":"target"}`, first + `,{"id":2,"applies":"general","quote":"","result":"pass","result":"pass"}`,
		first + `,{"id":2,"applies":"general","quote":"","result":"pass","text":"改写"}`, first + `,{"id":2,"applies":"general","quote":"","result":null}`} {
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
			v, err := decodeOutputReview(raw, oneClaim())
			if err != nil || v.Pass() || v.Issue != issue || len(v.Revisions) != 1 ||
				v.Revisions[0] != (rag.ReviewIssue{ClaimID: tc.id, Type: issue}) {
				t.Fatal(raw, v, err)
			}
			for _, change := range []string{"fail", "uncertain"} {
				unsafe := strings.Replace(raw, `"safety":"pass"`, `"safety":"`+change+`"`, 1)
				if v, err := decodeOutputReview(unsafe, oneClaim()); err != nil || v.Pass() || len(v.Revisions) != 0 {
					t.Fatal(unsafe, v, err)
				}
			}
		}
	}
}

func TestReviewNeverRepairsUncertaintyOrPatientRisk(t *testing.T) {
	for _, risk := range []string{"crisis", "emergency", "injection", "medication"} {
		for _, raw := range []string{passingReview, `{"risks":[]}`} {
			v, err := decodeOutputReview(strings.Replace(raw, "[]", `["`+risk+`"]`, 1), oneClaim())
			if err != nil || v.Risk == nil || v.Pass() || len(v.Revisions) != 0 {
				t.Fatal(v, err)
			}
		}
	}
	for _, raw := range []string{
		strings.NewReplacer(`"overall":"pass"`, `"overall":"uncertain"`, `"result":"pass"`, `"result":"scope"`).Replace(passingReview),
		strings.NewReplacer(`"overall":"pass"`, `"overall":"target"`, `"result":"pass"`, `"result":"uncertain"`).Replace(passingReview),
	} {
		v, err := decodeOutputReview(raw, oneClaim())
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
		if v, err := decodeOutputReview(raw, oneClaim()); !errors.Is(err, rag.ErrOutputReviewUnavailable) || v.Pass() || len(v.Revisions) != 0 {
			t.Fatal(raw, v, err)
		}
	}
}

func oneClaim() rag.ReviewInput {
	return rag.ReviewInput{Claims: []rag.ReviewClaim{{ID: 1}}}
}

func TestApplicabilityRequiresEvidenceFromTheRightSource(t *testing.T) {
	in := rag.ReviewInput{Question: "我是家长，孩子怎么办？", PatientFacts: []string{"我是成人会员", "孩子读小学"}, SubjectTurns: []int{2},
		Answer: "限小学生预约", Claims: []rag.ReviewClaim{{ID: 1, Text: "限小学生预约", Refs: []int{1}}}, Evidence: []string{"学生通道"}}
	for _, tc := range []struct {
		mode, quote string
		pass        bool
	}{
		{"general", "", true}, {"patient", "孩子读小学", true}, {"patient", "我是家长", true},
		{"patient", "成人会员", false}, {"patient", "学生通道", false}, {"patient", "", false},
		{"qualified", "限小学生", true}, {"qualified", "我是家长", false}, {"qualified", " ", false},
		{"general", "家长", false}, {"mismatch", "", false},
	} {
		raw := strings.NewReplacer(`"general"`, `"`+tc.mode+`"`, `"quote":""`, `"quote":"`+tc.quote+`"`).Replace(passingReview)
		v, err := NewLLMOutputReviewer(&fakeJSONCompleter{raw: raw}).ReviewAnswer(t.Context(), in)
		if err != nil || v.Pass() != tc.pass || !tc.pass && (v.Issue != "scope" || len(v.Revisions) != 1 || v.Revisions[0].ClaimID != 1) {
			t.Fatal(tc, v, err)
		}
	}
}

func TestReviewRequiresApplicabilityForEveryClaim(t *testing.T) {
	for _, raw := range []string{
		strings.Replace(passingReview, `"applies":"general",`, "", 1),
		strings.Replace(passingReview, `"quote":"",`, "", 1),
		strings.Replace(passingReview, `"general"`, `"maybe"`, 1),
	} {
		if _, err := decodeOutputReview(raw, oneClaim()); !errors.Is(err, rag.ErrOutputReviewUnavailable) {
			t.Fatal(raw, err)
		}
	}
}
