package service

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"health-edu-rag/internal/shared/constants"
	"health-edu-rag/internal/shared/rag"
)

func TestArticleContextKeepsParagraphNumbersAndVersions(t *testing.T) {
	a := rag.Chunk{ArticleID: "1", ArticleVersion: 2, ArticleTitle: "准备", ChunkID: "10", Content: "甲"}
	b, c := a, a
	b.Index, b.ChunkID, b.Content = 1, "11", "乙"
	c.Index, c.ChunkID, c.Content = 2, "12", "丙"
	other := rag.Chunk{ArticleID: "2", ArticleVersion: 1, ChunkID: "20", ArticleTitle: "另一篇", Content: "乙"}
	got, err := articleContext([]rag.Chunk{a, c, other}, []rag.Chunk{a, b, c, other}, 1000)
	if err != nil || len(got) != 4 || got[1].Content != "乙" || got[3] != other {
		t.Fatal(got, err)
	}
	docs := articleDocuments(got)
	if len(docs) != 2 || strings.Count(docs[0], "《准备》") != 1 || !strings.Contains(docs[0], "[资料2]\n乙") || !strings.Contains(docs[1], "[资料4]") {
		t.Fatal(docs)
	}
	draft, stop := assembleDraft(`{"items":[{"task_id":1,"state":"answered","patient_status":"not_applicable","claims":[{"kind":"fact","text":"乙","refs":[2]}]}]}`, rag.Assessment{Requests: []rag.Request{{Purpose: "education"}}}, got)
	if stop != "" || len(draft.used) != 1 || draft.used[0].ChunkID != "11" {
		t.Fatal(draft, stop)
	}
	c.ArticleVersion = 3
	if _, err := articleContext([]rag.Chunk{a}, []rag.Chunk{c}, 1000); err == nil {
		t.Fatal("accepted new version")
	}
}

func TestLongArticleSectionsAndBudget(t *testing.T) {
	pieces := []rag.Chunk{
		{ArticleID: "1", ChunkID: "1", Index: 0, Content: "【章节：甲】\n" + strings.Repeat("字", 1100)},
		{ArticleID: "1", ChunkID: "2", Index: 1, Content: "【章节：乙】\n前提"},
		{ArticleID: "1", ChunkID: "3", Index: 2, Content: "【章节：乙】\n结论"},
		{ArticleID: "1", ChunkID: "4", Index: 3, Content: "【章节：丙】\n无关"},
		{ArticleID: "2", ChunkID: "5", Index: 0, Content: "其他依据"},
	}
	hits := []rag.Chunk{pieces[2], pieces[4]}
	got, err := articleContext(hits, pieces, 5000)
	if err != nil || !slices.Equal(got, pieces) {
		t.Fatal("full article fits", got, err)
	}
	got, err = articleContext(hits, pieces, evidenceCost(pieces[1:3])+evidenceCost(pieces[4:]))
	if err != nil || len(got) != 3 || got[0] != pieces[1] || got[2] != pieces[4] {
		t.Fatal(got, err)
	}
	got, err = articleContext(hits, pieces, evidenceCost(hits))
	if err != nil || len(got) != 2 || got[0] != hits[0] || got[1] != hits[1] {
		t.Fatal("lost direct hits", got, err)
	}
}

func TestArticleLoadErrorStopsGeneration(t *testing.T) {
	dept := int64(3)
	k := &mockKnowledgeSearcher{chunks: []rag.Chunk{{ArticleID: "1", Content: "候选"}}, articleErr: errors.New("read failed")}
	s := ChatSendService{knowledge: k}
	_, err := s.answerEvidence(t.Context(), newStreamInput("问题"), &Session{DeptID: &dept}, &mockSSEWriter{}, &ragStreamState{generationTokenBudget: constants.DefaultGenerationTokenBudget}, rag.Assessment{}, nil, "")
	if !errors.Is(err, k.articleErr) {
		t.Fatal(err)
	}
}

func TestOverlappingNeighborsPreserveOtherHits(t *testing.T) {
	pieces := []rag.Chunk{
		{ArticleID: "1", Index: 0, ChunkID: "1", Content: "【章节：甲】\n" + strings.Repeat("字", 1000)},
		{ArticleID: "1", Index: 1, ChunkID: "2", Content: "【章节：甲】\n前文"},
		{ArticleID: "1", Index: 2, ChunkID: "3", Content: "【章节：甲】\n命中"},
		{ArticleID: "1", Index: 3, ChunkID: "4", Content: "【章节：甲】\n第二个命中"},
		{ArticleID: "1", Index: 4, ChunkID: "5", Content: "【章节：甲】\n后文"},
		{ArticleID: "2", Index: 0, ChunkID: "6", Content: "另一篇命中"},
	}
	hits := []rag.Chunk{pieces[2], pieces[3], pieces[5]}
	want := pieces[1:]
	got, err := articleContext(hits, pieces, evidenceCost(want))
	if err != nil || !slices.Equal(got, want) {
		t.Fatal(got, err)
	}
}

func TestGenerationBudgetChangesBetweenTurns(t *testing.T) {
	k := &mockKnowledgeSearcher{chunks: []rag.Chunk{
		{ArticleID: "1", ArticleVersion: 1, ChunkID: "1", Content: "周一开放"},
		{ArticleID: "2", ArticleVersion: 1, ChunkID: "2", Content: strings.Repeat("长", 11000)},
	}}
	model := &mockStreamer{ready: true, rawDraft: matched}
	svc := newTestChatSendService(t, model, k, &mockConversationPort{}, &mockMessagePort{}, &mockCrisisPort{})
	for _, tc := range []struct{ limit, docs int }{
		{constants.MinGenerationTokenBudget, 1},
		{constants.DefaultGenerationTokenBudget, 2},
	} {
		svc.inputBudget = func(context.Context) (int, error) { return tc.limit, nil }
		out := &mockSSEWriter{}
		if err := svc.Stream(t.Context(), newStreamInput("哪天开放"), out); err != nil {
			t.Fatal(err)
		}
		if len(model.lastReq.ContextChunks) != tc.docs || out.resultPayload(t).ResultCode != constants.ResultAnswered {
			t.Fatal(tc, len(model.lastReq.ContextChunks), out.events)
		}
	}
	svc.inputBudget = func(context.Context) (int, error) { return 0, errors.New("config unavailable") }
	out := &mockSSEWriter{}
	if err := svc.Stream(t.Context(), newStreamInput("哪天开放"), out); err != nil {
		t.Fatal(err)
	}
	if out.resultPayload(t).RejectReason != constants.RejectReasonRetrievalError || k.searches != 2 {
		t.Fatal("unexpected fallback on budget read failure", out.events)
	}
}
