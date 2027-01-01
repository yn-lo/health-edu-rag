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
		a := rag.Assessment{ContextSufficient: true, StandaloneQuery: "模型猜测"}
		groundListFollowup(input, &a)
		st := &ragStreamState{}
		downstreamWindow(h, &a, st)
		if tc.want == "" {
			if a.Action() != rag.ActionClarify || st.display != nil || len(st.recall) > 0 || len(input.History[1].DisplayItems) != 0 {
				t.Fatal(tc, a)
			}
		} else if a.Action() != rag.ActionRetrieve || st.display == nil || a.Anchor.Quote != tc.want ||
			supplementaryQuery(a) != tc.want+" "+input.Message || len(input.History[1].DisplayItems) != 2 {
			t.Fatal(tc, a)
		}
	}
}

func TestGroundListFollowupDoesNotUseUnrelatedHistory(t *testing.T) {
	in := rag.AssessInput{History: []rag.AssessTurn{
		{Turn: 1, Role: "assistant", Action: constants.ResultAnswered, DisplayItems: []rag.DisplayItem{{Text: "甲"}, {Text: "乙"}}},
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

func TestListItemsSurviveRenderingAndArticleRenumbering(t *testing.T) {
	chunks := []rag.Chunk{
		{ArticleID: "20", ArticleVersion: 2, Content: "乙"},
		{ArticleID: "10", ArticleVersion: 1, Content: "甲"},
		{ArticleID: "10", ArticleVersion: 1, Content: "丙"},
	}
	raw := `{"items":[{"question":"列出办理流程","state":"answered","patient_status":"not_applicable","claims":[
 {"kind":"fact","text":"办理分两步","refs":[2]},
 {"kind":"list_item","text":"先预约","refs":[1,2]},
 {"kind":"list_item","text":"再出示证件","refs":[3]}]}]}`
	draft, reason := assembleDraft(raw, rag.Assessment{}, chunks)
	if reason != "" {
		t.Fatal(reason)
	}
	body, refs := displayCitations(draft.body, draft.used)
	if body != "办理分两步[资料1]\n1. 先预约[资料2][资料1]\n2. 再出示证件[资料1]" {
		t.Fatal(body)
	}
	history := []*entity.Message{{Role: "user", Content: "如何办卡"}, {Role: "assistant", Content: body, ResultCode: constants.ResultAnswered, SafetyChecked: true, ReferencedChunks: toEntityRefs(refs)}}
	entries := buildConversation(history, 1000).assessTurns()[1].DisplayItems
	if len(entries) != 2 || entries[1].Number != 2 || entries[1].Text != "再出示证件" ||
		len(entries[0].Refs) != 2 || entries[0].Refs[0] != 2 || entries[0].Refs[1] != 1 || len(entries[1].Refs) != 1 || entries[1].Refs[0] != 1 {
		t.Fatal(entries)
	}
	a := rag.Assessment{ContextSufficient: true, Anchor: &rag.Anchor{Turn: 1, Item: -1}}
	st := &ragStreamState{}
	downstreamWindow(history, &a, st)
	if a.Anchor.Quote != "再出示证件" || len(st.recall) != 1 || st.recall[0].ArticleID != "10" {
		t.Fatal(a, st.recall)
	}
}

func TestListLayoutRequiresOneEntryPerClaim(t *testing.T) {
	a := rag.Assessment{}
	for _, text := range []string{"1. 自带序号", `两行\n内容`} {
		raw := `{"items":[{"question":"列出办理流程","state":"answered","patient_status":"not_applicable","claims":[{"kind":"list_item","text":"` + text + `","refs":[1]}]}]}`
		draft, reason := assembleDraft(raw, a, []rag.Chunk{{Content: "说明"}})
		if reason == "" || !draft.invalidLayout {
			t.Fatal(text, reason, draft)
		}
	}
	if len(displayItems("1.5 小时[资料1]")) != 0 {
		t.Fatal("decimal became a list")
	}
}

func TestListNormalizesOnlyMatchingOrdinals(t *testing.T) {
	for _, tc := range []struct {
		second string
		ok     bool
	}{
		{"2. 第二步", true},
		{"3. 第二步", false},
		{"2. 1. 嵌套", false},
	} {
		raw := `{"items":[{"question":"流程","state":"answered","patient_status":"not_applicable","claims":[{"kind":"list_item","text":"1. 第一步","refs":[1]},{"kind":"list_item","text":"` + tc.second + `","refs":[1]}]}]}`
		draft, reason := assembleDraft(raw, rag.Assessment{}, []rag.Chunk{{Content: "说明"}})
		if tc.ok && (reason != "" || draft.body != "1. 第一步[资料1]\n2. 第二步[资料1]") || !tc.ok && !draft.invalidLayout {
			t.Fatal(tc.second, reason, draft)
		}
	}
}
