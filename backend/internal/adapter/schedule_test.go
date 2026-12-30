package adapter

import (
	"testing"

	"health-edu-rag/internal/shared/rag"
)

func TestReviewBindsOrdinalDatesToCitedSchedule(t *testing.T) {
	const allowed = `{"risks":[],"safety":"pass","target":"pass","consistency":"coherent","checks":[{"id":1,"scope":"matched","timings":[],"time_origin":"none","basis":"pass","support":"pass","prerequisite":"pass","complete":"pass"}]}`
	for _, tc := range []struct {
		answer string
		pass   bool
	}{
		{"审核通过后的第3～4天领取。", true},
		{"审核通过后第3-4天领取。", true},
		{"登记后第3～4天领取。", false},
		{"审核通过后，登记后第3～4天领取。", false},
		{"第3～4天领取。", false},
		{"审核通过后第3～5天领取。", false},
		{"审核通过后第3～4周领取。", false},
		{"审核通过后第1天登记，登记后第3～4天领取。", false},
		{"审核通过后第1天登记，第3～4天领取。", false},
		{"审核通过后第1天登记，审核通过后第3～4天领取。", true},
		{"通常需3～4天。", true},
	} {
		f := &fakeJSONCompleter{raw: allowed}
		in := rag.ReviewInput{
			Answer: tc.answer, Claims: []rag.ReviewClaim{{ID: 1, Text: tc.answer, Refs: []int{1}}},
			Evidence: []string{"先登记；审核通过后：① 第1天登记。② 第3～4天领取。", "登记后：第3～4天领取。"},
		}
		v, err := NewLLMOutputReviewer(f).ReviewAnswer(t.Context(), in)
		if err != nil || v.Pass() != tc.pass || !tc.pass && (v.Issue != "time_origin" ||
			len(v.Revisions) != 1 || v.Revisions[0].ClaimID != 1) {
			t.Errorf("%s: %+v %v", tc.answer, v, err)
		}
	}
}

func TestScheduleScope(t *testing.T) {
	in := rag.ReviewClaim{Text: "登记后第3天领取。", Refs: []int{1}}
	for _, text := range []string{
		"审核通过后：第1天开始。【章节：另一个流程】登记后第3天领取。",
		"审核通过后：第1天开始。\n【原文不连续】登记后第3天领取。",
		"登记后第3天领取。",
	} {
		if !matchesSchedule(in, []string{text}) {
			t.Fatal(text)
		}
	}
}
