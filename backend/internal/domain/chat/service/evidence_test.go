package service

import (
	"context"
	"strings"
	"testing"

	"health-edu-rag/internal/domain/chat/entity"
	"health-edu-rag/internal/shared/constants"
	"health-edu-rag/internal/shared/rag"
)

const noMatch = `{"items":[{"need":1,"state":"gap","claims":[]}]}`
const matched = `{"items":[{"need":1,"state":"supported","claims":[{"text":"周一开放","quote":"周一开放","source":1}]}]}`

type sequenceReview struct {
	calls   []rag.ReviewInput
	results []rag.OutputReview
}

func (r *sequenceReview) ReviewAnswer(_ context.Context, in rag.ReviewInput) (rag.OutputReview, error) {
	r.calls = append(r.calls, in)
	return r.results[len(r.calls)-1], nil
}

func TestReviewMissingEvidenceBeforeRejecting(t *testing.T) {
	k := &mockKnowledgeSearcher{chunks: []rag.Chunk{{ArticleID: "1", ArticleVersion: 1, Content: "周一开放"}}}
	reviewer := &sequenceReview{results: []rag.OutputReview{{BoundaryOK: true, Issue: "missed", Source: 1}, allowReview()}}
	n := 0
	model := &mockStreamer{ready: true}
	model.onStream = func() { n++; model.rawDraft = []string{noMatch, matched}[n-1] }
	svc := newTestChatSendServiceWithAssessor(t, &mockAssessor{}, reviewer, model, k, &mockConversationPort{}, &mockMessagePort{}, &mockCrisisPort{})
	out := &mockSSEWriter{}
	if err := svc.Stream(t.Context(), newStreamInput("哪天开放"), out); err != nil {
		t.Fatal(err)
	}
	if n != 2 || len(reviewer.calls) != 2 || reviewer.calls[0].Answer != "" || reviewer.calls[1].Answer != "周一开放[资料1]" || out.answerText() != reviewer.calls[1].Answer || out.resultPayload(t).ResultCode != constants.ResultAnswered {
		t.Fatalf("review not enforced: %+v", reviewer.calls)
	}
}

func TestExpandOnlyAnchoredEdition(t *testing.T) {
	dept := int64(2)
	seed := rag.Chunk{ArticleID: "a", ArticleVersion: 2, ChunkID: "7", Index: 7, Content: "第二步"}
	previous := rag.Chunk{ArticleID: "a", ArticleVersion: 2, ChunkID: "6", Index: 6, Content: "第一步"}
	changed := previous
	changed.ArticleVersion++
	for _, tc := range []struct {
		name         string
		more         []rag.Chunk
		budget, size int
		failed       bool
	}{
		{"同版增量", []rag.Chunk{seed, previous}, 2000, 2, false},
		{"无增量", []rag.Chunk{seed}, 2000, 0, false},
		{"换版", []rag.Chunk{changed}, 2000, 0, true},
		{"超预算", []rag.Chunk{previous}, 1, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			k := &mockKnowledgeSearcher{chunks: tc.more}
			svc := ChatSendService{knowledge: k}
			out, err := svc.expandContext(t.Context(), &dept, []rag.Chunk{seed}, tc.budget, 1, "步骤")
			if (err != nil) != tc.failed || len(out) != tc.size || len(out) > 0 && out[0].Content != previous.Content {
				t.Fatalf("expand=%v err=%v", out, err)
			}
			if k.query.DeptID != &dept || len(k.query.NeighborsOf) != 1 || k.query.NeighborsOf[0].ChunkID != "7" {
				t.Fatalf("bad scope %+v", k.query)
			}
		})
	}
}

func TestPartialAnswerAndClaimMapping(t *testing.T) {
	a := rag.Assessment{Needs: []string{"时间", "地址"}}
	chunks := []rag.Chunk{{ArticleID: "1", Content: "其他事项"}, {ArticleID: "2", Content: "周一开放"}}
	raw := `{"items":[{"need":1,"state":"supported","claims":[{"text":"周一开放","quote":"周一开放","source":2}]},{"need":2,"state":"gap","claims":[]}]}`
	c, err := assembleCandidate(raw, a, chunks)
	if err != nil || len(c.claims) != 1 || c.claims[0].Source != 2 || c.claims[0].Citation != 1 || len(c.cited) != 1 ||
		c.cited[0].ArticleID != "2" || c.body != "周一开放[资料1]\n本次资料未说明：地址。" {
		t.Fatalf("candidate=%+v err=%v", c, err)
	}
	for _, bad := range []string{
		strings.Replace(raw, `"source":2`, `"source":3`, 1),
		strings.Replace(raw, `"source":2`, `"source":1`, 1),
		strings.Replace(raw, `"quote":"周一开放"`, `"quote":"周三开放"`, 1),
		strings.Replace(raw, `"need":2`, `"need":1`, 1),
		strings.Replace(raw, "周一开放", "周一开放[资料9]", 1),
		strings.Replace(raw, "gap", "context", 1),
		strings.Replace(raw, "gap", "conflict", 1),
	} {
		if _, err := assembleCandidate(bad, a, chunks); err == nil {
			t.Fatalf("accepted %s", bad)
		}
	}
}

func TestHistoryReferenceAndLiteralRepeat(t *testing.T) {
	refs := []entity.Reference{{ArticleTitle: "甲", ArticleID: "1"}, {ArticleTitle: "乙", ArticleID: "2", ArticleVersion: 8}}
	history := visibleHistory([]*entity.Message{{Role: "user", Content: "列两项"}, {Role: "assistant", Content: "1. 周一开放[资料2]\n2. 周二休息[资料1]", SafetyChecked: true, ResultCode: constants.ResultAnswered, ReferencedChunks: refs}})
	selected := selectHistoryArticle(history, "历史资料2")
	if selected == nil || selected.ArticleID != "2" || selected.ArticleVersion != 8 ||
		selectHistoryArticle(history, "历史资料3") != nil || selectHistoryArticle(append(history, history...), "历史资料2") != nil {
		t.Fatal("历史编号未唯一定位")
	}
	a := rag.Assessment{Needs: []string{"只复述第二项"}, Task: "repeat", Target: "周二休息"}
	c, err := assembleCandidate(strings.Replace(matched, `"quote":"周一开放"`, `"quote":"周二休息"`, 1), a, []rag.Chunk{{ArticleID: "1", Content: "周二休息"}})
	if err != nil || c.body != "周二休息[资料1]" {
		t.Fatalf("复述被扩写 %+v %v", c, err)
	}
}

func TestProcedureOrderAcrossClaims(t *testing.T) {
	a := rag.Claim{Source: 1, Text: "先打开页面"}
	b := rag.Claim{Source: 1, Text: "再输入编号"}
	in := rag.ReviewInput{Evidence: []string{"先打开页面，再输入编号。"}, Claims: []rag.Claim{b, a}}
	if !changedProcedure(in) {
		t.Fatal("拆分后倒序")
	}
	in.Claims = []rag.Claim{a, b}
	if changedProcedure(in) {
		t.Fatal("原文顺序被拒")
	}
}

func TestExcerptKeepsSentenceContext(t *testing.T) {
	for _, tc := range []struct {
		source, text string
		want         bool
	}{
		{"(4) 正常饮食后，多进食干饭/馒头等食物，以扩张吻合口。", "多进食干饭/馒头等食物。", true},
		{"(4) 正常饮食后，多进食干饭/馒头等食物。", "恢复正常饮食后，多进食干饭/馒头等食物。", false},
		{"预约成功后，携带原件到窗口核验。", "携带原件到窗口核验。预约成功后，可以改签。", true},
		{"预约成功后，携带原件到窗口核验。", "预约成功后，可到窗口出示原件。", false},
		{"先完成核验。携带原件到窗口核验。", "携带原件到窗口核验。", false},
	} {
		if detachedExcerpt(tc.source, tc.text) != tc.want {
			t.Error(tc.text)
		}
	}
}

func TestUniqueQuotedPassage(t *testing.T) {
	source := "上午九点开放，下午三点开放。"
	for _, q := range []string{"开放", "九点到三点", "", "上午九点，三点开放"} {
		if hasUniqueQuote(source, q) {
			t.Fatal(q)
		}
	}
	if hasUniqueQuote("甲甲甲", "甲甲") {
		t.Fatal("重叠引文不唯一")
	}
	if !hasUniqueQuote(source, "上午 九点开放") {
		t.Fatal("空白不能影响定位")
	}
}

func TestDirectDraftUsesOnlyPresearchAndIndependentReview(t *testing.T) {
	for _, tc := range []struct{ name, draft, result string }{
		{"grounded", matched, constants.ResultAnswered},
		{"invented", strings.Replace(matched, "周一开放", "周末开放", 2), constants.ResultRejected},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := &mockAssessor{assessment: rag.Assessment{Intent: rag.IntentProcessInquiry, ContextSufficient: true, RecommendedAction: rag.ActionAnswer, Draft: []byte(tc.draft)}}
			k := &mockKnowledgeSearcher{chunks: []rag.Chunk{{ArticleID: "1", ArticleVersion: 1, Content: "周一开放"}}}
			k.onSearch = func() {
				if a.called {
					t.Fatal("unexpected second retrieval")
				}
			}
			review := &sequenceReview{results: []rag.OutputReview{allowReview()}}
			model := &mockStreamer{ready: true}
			svc := newTestChatSendServiceWithAssessor(t, a, review, model, k, &mockConversationPort{}, &mockMessagePort{}, &mockCrisisPort{})
			out := &mockSSEWriter{}
			if err := svc.Stream(t.Context(), newStreamInput("哪天开放"), out); err != nil {
				t.Fatal(err)
			}
			if model.lastReq.UserMessage != "" || k.searches != 1 || k.lastQuery != "哪天开放" || len(a.evidence) != 1 || !strings.Contains(a.evidence[0], "周一开放") || out.resultPayload(t).ResultCode != tc.result {
				t.Fatalf("presearch or draft mismatch: %+v", out.events)
			}
			if tc.result == constants.ResultAnswered && (len(review.calls) != 1 || review.calls[0].Answer != out.answerText()) {
				t.Fatal("direct answer bypassed independent review")
			}
		})
	}
}

func TestDecisionReviewAndSupplementLimits(t *testing.T) {
	for _, tc := range []struct {
		name, action, query   string
		verdicts              []rag.OutputReview
		searches, generations int
		result                string
	}{
		{"empty presearch recovers", rag.ActionRetrieve, "窗口开放时间", []rag.OutputReview{allowReview()}, 2, 1, constants.ResultAnswered},
		{"reused query", rag.ActionRetrieve, "哪天开放", []rag.OutputReview{allowReview()}, 1, 1, constants.ResultAnswered},
		{"no third search", rag.ActionRetrieve, "窗口开放时间", []rag.OutputReview{{BoundaryOK: true, Issue: "context", Source: 1}}, 2, 1, constants.ResultRejected},
		{"review negative", rag.ActionUnsupported, "", []rag.OutputReview{allowReview()}, 1, 0, constants.ResultRejected},
		{"correct missed evidence", rag.ActionUnsupported, "", []rag.OutputReview{{BoundaryOK: true, Issue: "missed", Source: 1}, allowReview()}, 1, 1, constants.ResultAnswered},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := &mockAssessor{assessment: rag.Assessment{Intent: rag.IntentProcessInquiry, ContextSufficient: true, RecommendedAction: tc.action, StandaloneQuery: tc.query}}
			k := &mockKnowledgeSearcher{}
			k.onSearch = func() {
				if tc.searches == 1 || k.searches == 2 {
					k.chunks = []rag.Chunk{{ArticleID: "1", ArticleVersion: 1, Content: "周一开放"}}
				}
			}
			review := &sequenceReview{results: tc.verdicts}
			calls := 0
			model := &mockStreamer{ready: true, rawDraft: matched, onStream: func() { calls++ }}
			svc := newTestChatSendServiceWithAssessor(t, a, review, model, k, &mockConversationPort{}, &mockMessagePort{}, &mockCrisisPort{})
			out := &mockSSEWriter{}
			if err := svc.Stream(t.Context(), newStreamInput("哪天开放"), out); err != nil {
				t.Fatal(err)
			}
			if k.searches != tc.searches || calls != tc.generations || len(review.calls) != len(tc.verdicts) || out.resultPayload(t).ResultCode != tc.result {
				t.Fatalf("searches %d generations %d reviews %d result %+v", k.searches, calls, len(review.calls), out.resultPayload(t))
			}
			if tc.action == rag.ActionUnsupported && review.calls[0].Answer != "" {
				t.Fatal("invented unsupported draft")
			}
			if tc.result == constants.ResultRejected && (out.hasEvent(EventReferences) || strings.Contains(out.answerText(), "周一开放")) {
				t.Fatal("rejected draft leaked")
			}
		})
	}
}

func TestPresearchErrorPreservesSafetyDecision(t *testing.T) {
	for _, tc := range []struct{ action, reason string }{
		{rag.ActionEmergency, constants.RejectReasonEmergency},
		{rag.ActionRetrieve, constants.RejectReasonRetrievalError},
	} {
		k := &mockKnowledgeSearcher{err: context.DeadlineExceeded}
		a := &mockAssessor{assessment: rag.Assessment{RecommendedAction: tc.action, ContextSufficient: true, Intent: rag.IntentPatientEducation}}
		svc := newTestChatSendServiceWithAssessor(t, a, nil, &mockStreamer{ready: true}, k, &mockConversationPort{}, &mockMessagePort{}, &mockCrisisPort{})
		out := &mockSSEWriter{}
		if err := svc.Stream(t.Context(), newStreamInput("哪天开放"), out); err != nil {
			t.Fatal(err)
		}
		if k.searches != 1 || !a.called || out.resultPayload(t).RejectReason != tc.reason {
			t.Fatalf("%s: %+v", tc.action, out.resultPayload(t))
		}
	}
}

func TestUnresolvedSubjectCannotUseSuggestedQuery(t *testing.T) {
	a := &mockAssessor{assessment: rag.Assessment{Intent: rag.IntentPatientEducation, RecommendedAction: rag.ActionClarify,
		ClarificationQuestion: "subject", StandaloneQuery: "模型猜测的对象"}}
	k := &mockKnowledgeSearcher{chunks: []rag.Chunk{{ArticleID: "1", ArticleVersion: 1, Content: "周一开放"}}}
	model := &mockStreamer{ready: true, rawDraft: matched}
	svc := newTestChatSendServiceWithAssessor(t, a, &mockOutputReviewer{review: allowReview()}, model, k, &mockConversationPort{}, &mockMessagePort{}, &mockCrisisPort{})
	out := &mockSSEWriter{}
	if err := svc.Stream(t.Context(), newStreamInput("第二项呢？"), out); err != nil {
		t.Fatal(err)
	}
	if k.searches != 1 || model.lastReq.UserMessage != "" || out.resultPayload(t).ResultCode != constants.ResultRejected {
		t.Fatal("未确定的指代不能通过改写检索变成患者事实")
	}
}
