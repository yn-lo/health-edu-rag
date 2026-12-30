package service

import (
	"strings"
	"testing"

	"health-edu-rag/internal/domain/chat/entity"
	"health-edu-rag/internal/shared/constants"
	"health-edu-rag/internal/shared/rag"
)

func TestWindowBoundaryAndIndependentHistory(t *testing.T) {
	var h []*entity.Message
	for i := 0; i < constants.HistoryTurns+1; i++ {
		h = append(h, &entity.Message{Role: "user", Content: "原话"},
			&entity.Message{Role: "assistant", Content: "答复", ResultCode: constants.ResultRejected, SafetyChecked: true})
	}
	window, start := boundHistory(h, 1000)
	if start != "truncated" || len(window) != constants.HistoryTurns*2 {
		t.Fatal(start, len(window))
	}
	if _, start = boundHistory(h[:2], 1000); start != "known" {
		t.Fatal(start)
	}
	if _, start = boundHistory(h[:2], 1); start != "truncated" {
		t.Fatal(start)
	}
	a := rag.Assessment{ContextSufficient: true, RecommendedAction: rag.ActionRetrieve}
	if got := downstreamWindow(window, &a, &ragStreamState{}); len(got) != constants.HistoryTurns || got[0].Role != "user" {
		t.Fatal(got)
	}
}

func TestAnchorRequiresActualVisibleItem(t *testing.T) {
	for _, tc := range []struct {
		status, body string
		valid        bool
	}{
		{constants.ResultAnswered, "1. 甲\n2. **乙**[资料1]", true},
		{constants.ResultAnswered, "1. 乙\n2. 甲", false},
		{constants.ResultAnswered, "1. 甲", false},
		{constants.ResultRejected, "未作答", false},
	} {
		st := &ragStreamState{}
		a := rag.Assessment{ContextSufficient: true, RecommendedAction: rag.ActionRetrieve,
			Anchor: &rag.Anchor{Turn: 1, Item: 2, Quote: "乙"}}
		downstreamWindow([]*entity.Message{{Role: "user", Content: "列出两项"},
			{Role: "assistant", ResultCode: tc.status, Content: tc.body}}, &a, st)
		if (st.display != nil) != tc.valid || (a.Action() == rag.ActionClarify) == tc.valid {
			t.Fatalf("unverified target %+v", tc)
		}
	}
}

func TestStructuredDraftGuard(t *testing.T) {
	for _, tc := range []struct{ purpose, raw, reason string }{
		{"permission", `{"items":[{"state":"answered","claims":[{"text":"可以。","refs":[1]}]}]}`, constants.RejectReasonReviewRejected},
		{"permission", `{"items":[{"state":"conditional","claims":[{"text":"需先满足条件。","refs":[1]}]}]}`, ""},
		{"education", `{"items":[{"state":"answered","claims":[{"text":"没有引文","refs":[]}]}]}`, constants.RejectReasonReviewRejected},
		{"education", `{"items":[{"state":"unsupported","claims":[{"text":"猜测","refs":[]}]}]}`, constants.RejectReasonReviewRejected},
		{"education", `{"items":[{"state":"needs_context"}]}`, constants.RejectReasonClarify},
		{"repeat", `{"items":[{"state":"answered","claims":[{"text":"第一项并展开","refs":[1]}]}]}`, constants.RejectReasonReviewRejected},
		{"repeat", `{"items":[{"state":"answered","claims":[{"text":"第一项","refs":[3]}]}]}`, ""},
		{"education", `{"items":[{"state":"answered","claims":[{"text":"<think>泄漏","refs":[1]}]}]}`, constants.RejectReasonReviewRejected},
		{"education", `{"items":[{"state":"unsupported","state":"answered"}]}`, constants.RejectReasonReviewRejected},
	} {
		a := rag.Assessment{Requests: []rag.Request{{Purpose: tc.purpose}}, Anchor: &rag.Anchor{Quote: "第一项"}}
		draft, reason := assembleDraft(tc.raw, a, make([]rag.Chunk, 3))
		body := draft.body
		if reason != tc.reason || (body != "") != (reason == "") {
			t.Errorf("%s got %q %q", tc.raw, body, reason)
		}
	}
}

func TestPartialDraftAndGroupedDisplay(t *testing.T) {
	a := rag.Assessment{Requests: []rag.Request{{Purpose: "education"}, {Purpose: "education"}}}
	chunks := []rag.Chunk{{ArticleID: "2"}, {ArticleID: "1", Content: "乙", Index: 2},
		{ArticleID: "1", Content: "丙", Index: 3}, {ArticleID: "1", Content: "丁", Index: 4}}
	draft, reason := assembleDraft(`{"items":[{"state":"answered","claims":[{"text":"乙","refs":[2]},{"text":"丁","refs":[4]}]},{"state":"unsupported"}]}`, a, chunks)
	body := draft.body
	if reason != "" || !strings.Contains(body, "第2项") {
		t.Fatal(body, reason)
	}
	text, refs := displayCitations(body, draft.used)
	if len(refs) != 1 || !strings.Contains(text, "乙[资料1]\n丁[资料1]") ||
		refs[0].Content != "乙\n【原文不连续】\n丁" {
		t.Fatal(text, refs)
	}
}
