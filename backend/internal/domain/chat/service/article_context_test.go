package service

import (
	"errors"
	"strings"
	"testing"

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
	draft, stop := assembleDraft(`{"items":[{"state":"answered","patient_status":"not_applicable","claims":[{"kind":"fact","text":"乙","refs":[2]}]}]}`, rag.Assessment{Requests: []rag.Request{{Purpose: "education"}}}, got)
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
	_, err := s.answerEvidence(t.Context(), newStreamInput("问题"), &Session{DeptID: &dept}, &mockSSEWriter{}, &ragStreamState{}, rag.Assessment{}, nil, "")
	if !errors.Is(err, k.articleErr) {
		t.Fatal(err)
	}
}
