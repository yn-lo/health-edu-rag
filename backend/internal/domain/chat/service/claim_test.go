package service

import (
	"errors"
	"testing"

	"health-edu-rag/internal/domain/chat/entity"
	"health-edu-rag/internal/shared/constants"
	"health-edu-rag/internal/shared/rag"
)

func TestRecallVisibleSourcesAndCheckVersions(t *testing.T) {
	dept := int64(3)
	st := &ragStreamState{}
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
