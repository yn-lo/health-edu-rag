package service

import (
	"testing"

	"health-edu-rag/internal/domain/chat/entity"
	"health-edu-rag/internal/shared/constants"
	"health-edu-rag/internal/shared/rag"
)

func TestGroundListFollowupUsesVisibleReply(t *testing.T) {
	for _, tc := range []struct {
		code, body, want string
	}{
		{constants.ResultRejected, "1. 甲\n2. 乙", ""},
		{constants.ResultClarify, "1. 甲\n2. 乙", ""},
		{constants.ResultAnswered, "只有一项[资料2]", ""},
		{constants.ResultAnswered, "1. 甲\n3. 乙", ""},
		{constants.ResultAnswered, "甲[资料1]\n乙[资料1]", "乙"},
		{constants.ResultAnswered, "1. 甲[资料2]\n2. 乙[资料1]", "乙"},
	} {
		h := visibleHistory([]*entity.Message{
			{Role: "user", Content: "列两项"},
			{Role: "assistant", Content: tc.body, SafetyChecked: true, ResultCode: tc.code,
				ReferencedChunks: []entity.Reference{{ArticleTitle: "标题甲"}, {ArticleTitle: "标题乙"}}},
		})
		input := rag.AssessInput{Message: "第二个怎么准备？", History: toAssessTurns(h, "known")}
		if tc.code == constants.ResultAnswered && tc.want == "" {
			input.Message = "刚才说的第二个怎么准备？"
		}
		a := rag.Assessment{ContextSufficient: true, StandaloneQuery: "模型猜测", Requests: []rag.Request{{Purpose: "followup", Topic: "猜测", Question: "猜测"}}}
		groundListFollowup(input, &a)
		st := &ragStreamState{}
		downstreamWindow(h, &a, st)
		if tc.want == "" {
			if a.Action() != rag.ActionClarify || st.display != nil || len(st.recall) > 0 || input.History[1].DisplayItems != 0 {
				t.Fatal(tc, a)
			}
		} else if a.Action() != rag.ActionRetrieve || st.display == nil || a.Anchor.Quote != tc.want ||
			supplementaryQuery(a) != tc.want+" "+input.Message || input.History[1].DisplayItems != 2 || a.Requests[0].Topic != "" {
			t.Fatal(tc, a)
		}
	}
}

func TestGroundListFollowupDoesNotUseUnrelatedHistory(t *testing.T) {
	in := rag.AssessInput{History: []rag.AssessTurn{
		{Turn: 1, Role: "assistant", Action: constants.ResultAnswered, DisplayItems: 2},
		{Turn: 2, Role: "assistant", Action: constants.ResultRejected},
	}}
	for _, question := range []string{"第一个月怎么安排", "第二天能走吗", "资料2说什么", "第一次需要预约吗", "第二个问题是费用"} {
		in.Message = question
		a := rag.Assessment{ContextSufficient: true}
		groundListFollowup(in, &a)
		if a.Anchor != nil || a.Action() != rag.ActionRetrieve {
			t.Fatal(question, a)
		}
	}
	in.Message = "刚才说的第2条呢"
	a := rag.Assessment{ContextSufficient: true, Anchor: &rag.Anchor{Item: 1, Turn: 1}}
	groundListFollowup(in, &a)
	if a.Action() != rag.ActionClarify {
		t.Fatal(a)
	}
	a.EmergencyRisk = rag.RiskSuspected
	groundListFollowup(in, &a)
	if a.Action() != rag.ActionEmergency {
		t.Fatal(a)
	}
}

func TestHistoryItemOnlyRecallsOwnSources(t *testing.T) {
	refs := []entity.Reference{{ArticleID: "1", ArticleTitle: "前一项"}, {ArticleID: "2", ArticleTitle: "另一项"}, {ArticleID: "3", ArticleTitle: "补充"}}
	body := "1. 甲[资料1]\n2. **乙**[资料2][资料3]"
	h := visibleHistory([]*entity.Message{
		{Role: "user", Content: "列两条"},
		{Role: "assistant", Content: body, ResultCode: constants.ResultAnswered, SafetyChecked: true, ReferencedChunks: refs},
	})
	turn := toAssessTurns(h, "known")[1]
	if h[1].Content != body || turn.Content != "1. 甲\n2. 乙" || len(turn.ReferenceTitles) != 3 || turn.ReferenceTitles[1] != "另一项" {
		t.Fatal("文章元数据不应成为可复述的历史正文")
	}
	for _, n := range []int{2, -1} {
		a := rag.Assessment{ContextSufficient: true, Anchor: &rag.Anchor{Turn: 1, Item: n}}
		st := &ragStreamState{}
		downstreamWindow(h, &a, st)
		if a.Anchor.Quote != "乙" || len(st.recall) != 2 || st.recall[0].ArticleID != "2" || st.recall[1].ArticleID != "3" {
			t.Fatal(a.Anchor, st.recall)
		}
	}
}

func TestReferenceNumberIsScopedToSourceTurn(t *testing.T) {
	h := []*entity.Message{{Role: "user"}, {Role: "assistant", ResultCode: constants.ResultAnswered, ReferencedChunks: []entity.Reference{{ArticleID: "1", ArticleTitle: "甲"}}},
		{Role: "user"}, {Role: "assistant", ResultCode: constants.ResultAnswered, ReferencedChunks: []entity.Reference{{ArticleID: "2", ArticleTitle: "乙"}}}}
	for _, turn := range []int{0, 1, 2, 3} {
		a := rag.Assessment{ContextSufficient: true, RelatedTurns: []int{1, 2}, SourceTurn: turn, Target: "历史资料1"}
		st := &ragStreamState{}
		downstreamWindow(h, &a, st)
		switch turn {
		case 1, 2:
			if st.selectedSource == nil || st.selectedSource.ArticleID != h[2*turn-1].ReferencedChunks[0].ArticleID || len(st.recall) != 1 {
				t.Fatal(turn, st.recall)
			}
		default:
			if a.Action() != rag.ActionClarify || st.selectedSource != nil {
				t.Fatal(turn, a)
			}
		}
	}
}

func TestSessionPositionOmittedAfterHistoryCut(t *testing.T) {
	h := []*entity.Message{{Role: "user", Content: "第一问"}, {Role: "user", Content: "第二问"}}
	for _, tc := range []struct{ budget, first int }{{100, 1}, {5, 0}} {
		state := buildConversation(h, tc.budget)
		window, start := state.messages, state.start
		turns := toAssessTurns(window, start)
		if len(turns) == 0 || turns[0].Turn != 1 || turns[0].SessionTurn != tc.first {
			t.Fatal(start, turns)
		}
	}
}
