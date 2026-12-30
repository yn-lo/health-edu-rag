package service

import (
	"errors"
	"strings"
	"testing"

	"health-edu-rag/internal/domain/chat/entity"
	"health-edu-rag/internal/shared/constants"
	"health-edu-rag/internal/shared/rag"
)

func TestRecallVisibleSourcesAndCheckVersions(t *testing.T) {
	dept := int64(3)
	st := &ragStreamState{generationTokenBudget: constants.DefaultGenerationTokenBudget}
	a := rag.Assessment{SourceTurn: 1, RelatedTurns: []int{1}, StandaloneQuery: "办理地点", Requests: []rag.Request{{Purpose: "followup", Question: "办理地点"}}}
	ref := entity.Reference{ArticleID: "8", ArticleVersion: 2, Content: "已展示的引文"}
	h := downstreamWindow([]*entity.Message{{Role: "user", Content: "怎么预约"}, {Role: "assistant", Content: "旧答复", ResultCode: constants.ResultAnswered, ReferencedChunks: []entity.Reference{ref}}}, &a, st)
	k := &mockKnowledgeSearcher{recalled: []rag.Chunk{{ChunkID: "42", ArticleID: "8", ArticleVersion: 2, Content: "当前库原文"}}}
	svc := ChatSendService{knowledge: k}
	search := func() ([]rag.Chunk, error) {
		return svc.answerEvidence(t.Context(), newStreamInput("去哪儿"), &Session{DeptID: &dept}, &mockSSEWriter{}, st, a, h, "")
	}
	got, err := search()
	if err != nil || len(got) != 1 || got[0].Content != "当前库原文" || len(k.citations) != 1 || k.citations[0].Content != ref.Content || k.recallDept != 3 {
		t.Fatal(got, err, k.citations)
	}
	k.chunks = []rag.Chunk{{ArticleID: "8", ArticleVersion: 3, Content: "换版"}}
	if _, err = search(); err == nil {
		t.Fatal("mixed versions")
	}
	k.recallErr = errors.New("db")
	if _, err = search(); !errors.Is(err, k.recallErr) {
		t.Fatal("recall failure hidden", err)
	}
}
func TestOnlyRequestedTurnFeedsRecall(t *testing.T) {
	h := []*entity.Message{{Role: "user", Content: "甲"}, {Role: "assistant", Content: "答复", ResultCode: constants.ResultAnswered, ReferencedChunks: []entity.Reference{{ArticleID: "1"}}}, {Role: "user", Content: "乙"}, {Role: "assistant", ResultCode: constants.ResultRejected}}
	for _, turn := range []int{0, 2} {
		st := &ragStreamState{}
		downstreamWindow(h, &rag.Assessment{SourceTurn: turn, RelatedTurns: []int{1, 2}}, st)
		if len(st.recall) > 0 {
			t.Fatal("unrelated source selected")
		}
	}
}
func TestClaimBindingBeforeArticleGrouping(t *testing.T) {
	a := rag.Assessment{Requests: []rag.Request{{Purpose: "education"}}}
	chunks := []rag.Chunk{{ArticleID: "1", Content: "未引用"}, {ArticleID: "2", Index: 1, Content: "甲"}, {ArticleID: "2", Index: 3, Content: "乙"}}
	draft, reason := assembleDraft(`{"items":[{"task_id":1,"state":"answered","patient_status":"not_applicable","claims":[{"kind":"fact","text":"乙","refs":[3]},{"kind":"fact","text":"甲","refs":[2]}]}]}`, a, chunks)
	if reason != "" || len(draft.claims) != 2 || draft.claims[1].Refs[0] != 2 || len(draft.used) != 2 || draft.used[0].Content != "乙" {
		t.Fatal(draft, reason)
	}
	text, refs := displayCitations(draft.body, draft.used)
	if len(refs) != 1 || strings.Count(text, "[资料1]") != 2 || strings.Contains(refs[0].Content, "未引用") {
		t.Fatal(text, refs)
	}
}

func TestClaimInvalidSourcesRejectWholeAnswer(t *testing.T) {
	a := rag.Assessment{Requests: []rag.Request{{Purpose: "education"}}}
	for _, bad := range []string{
		`{"kind":"fact","text":"越界","refs":[2]}`,
		`{"kind":"fact","text":"零编号","refs":[0]}`,
		`{"kind":"fact","text":"重复","refs":[1,1]}`,
		`{"kind":"fact","text":"伪造[资料1]","refs":[1]}`,
		`{"kind":"fact","text":"正文","refs":[1],"refs":[1]}`,
		`{"kind":"fact","text":"无依据"}`,
	} {
		raw := `{"items":[{"task_id":1,"state":"answered","patient_status":"not_applicable","claims":[{"kind":"fact","refs":[1],"text":"甲"},` + bad + `]}]}`
		d, reason := assembleDraft(raw, a, []rag.Chunk{{Content: "甲"}})
		if reason != constants.RejectReasonReviewRejected || d.body != "" || len(d.used) != 0 {
			t.Errorf("bad claim accepted: %s", bad)
		}
	}
}

func TestNumberedFollowUpWithoutModelCopy(t *testing.T) {
	st := &ragStreamState{}
	a := rag.Assessment{Anchor: &rag.Anchor{Turn: 1, Item: -1}, StandaloneQuery: "还要带什么", Requests: []rag.Request{{Purpose: "followup"}}}
	h := []*entity.Message{
		{Role: "user", Content: "准备清单"},
		{Role: "assistant", ResultCode: constants.ResultAnswered, Content: "1. 登记[资料1]\n2. 核验身份[资料1]", ReferencedChunks: []entity.Reference{{ArticleID: "7", ArticleVersion: 2, Content: "原文"}}},
	}
	downstreamWindow(h, &a, st)
	if a.Anchor.Quote != "核验身份" || supplementaryQuery(a) != "核验身份 还要带什么" || len(st.recall) != 1 || st.recall[0].Content != "原文" {
		t.Fatal("未绑定实际显示项目与真实原文")
	}
}
