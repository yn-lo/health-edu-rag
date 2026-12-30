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
		input := rag.AssessInput{Message: "第二个怎么准备？", History: toAssessTurns(h)}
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
