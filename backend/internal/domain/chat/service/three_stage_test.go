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
	state := buildConversation(h, 1000)
	window, start := state.messages, state.start
	if start != "known" || len(window) != constants.HistoryTurns*2+1 || window[1].Role != "user" {
		t.Fatal(start, len(window))
	}
	if got := buildConversation(append(h, h...), 1000); got.start != "truncated" {
		t.Fatal(got.start)
	}
	if got := buildConversation(h[:2], 1); got.start != "truncated" {
		t.Fatal(got.start)
	}
	a := rag.Assessment{ContextSufficient: true, RecommendedAction: rag.ActionRetrieve}
	if got := downstreamWindow(window, &a, &ragStreamState{}); len(got) != constants.HistoryTurns+1 || got[0].Role != "user" {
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
		window := downstreamWindow([]*entity.Message{{Role: "user", Content: "列出两项"},
			{Role: "assistant", ResultCode: tc.status, Content: tc.body}}, &a, st)
		review := reviewContext("第二项", st, a.Anchor, window)
		if (review.Selection != nil) != tc.valid || (review.Target != nil) != tc.valid || len(review.PatientFacts) != 1 || review.PatientFacts[0] != "列出两项" {
			t.Fatal("复审只能使用可核验的定位及患者原话", review)
		}
		if !tc.valid && a.ClarificationQuestion != "display" {
			t.Fatal(a)
		}
		if (st.display != nil) != tc.valid || (a.Action() == rag.ActionClarify) == tc.valid {
			t.Fatalf("unverified target %+v", tc)
		}
	}
}

func TestStructuredDraftGuard(t *testing.T) {
	for _, tc := range []struct{ purpose, raw, reason string }{
		{"permission", `{"items":[{"task_id":1,"state":"answered","patient_status":"not_applicable","claims":[{"kind":"fact","text":"可以。","refs":[1]}]}]}`, constants.RejectReasonReviewRejected},
		{"permission", `{"items":[{"task_id":1,"state":"conditional","patient_status":"unknown","claims":[{"kind":"prerequisite","text":"需先满足条件。","refs":[1]}]}]}`, ""},
		{"education", `{"items":[{"task_id":1,"state":"answered","patient_status":"not_applicable","claims":[{"kind":"fact","text":"没有引文","refs":[]}]}]}`, constants.RejectReasonReviewRejected},
		{"education", `{"items":[{"task_id":1,"state":"unsupported","patient_status":"not_applicable","claims":[{"kind":"fact","text":"猜测","refs":[]}]}]}`, constants.RejectReasonReviewRejected},
		{"education", `{"items":[{"task_id":1,"state":"needs_context","missing":"stage","progress":false}]}`, constants.RejectReasonClarify},
		{"education", `{"items":[{"task_id":1,"state":"needs_context","missing":"subject","progress":false}]}`, constants.RejectReasonReviewRejected},
		{"education", `{"items":[{"task_id":1,"state":"needs_context","missing":"患者原话","progress":false}]}`, constants.RejectReasonReviewRejected},
		{"education", `{"items":[{"task_id":1,"state":"needs_context","missing":"stage","progress":false,"claims":[]}]}`, constants.RejectReasonReviewRejected},
		{"repeat", `{"items":[{"task_id":1,"state":"answered","patient_status":"not_applicable","claims":[{"kind":"fact","text":"第一项并展开","refs":[1]}]}]}`, constants.RejectReasonReviewRejected},
		{"repeat", `{"items":[{"task_id":1,"state":"answered","patient_status":"not_applicable","claims":[{"kind":"fact","text":"第一项","refs":[3]}]}]}`, ""},
		{"education", `{"items":[{"task_id":1,"state":"answered","patient_status":"not_applicable","claims":[{"kind":"fact","text":"<think>泄漏","refs":[1]}]}]}`, constants.RejectReasonReviewRejected},
		{"education", `{"items":[{"task_id":1,"state":"unsupported","state":"answered","patient_status":"not_applicable","claims":[]}]}`, constants.RejectReasonReviewRejected},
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
	draft, reason := assembleDraft(`{"items":[{"task_id":1,"state":"answered","patient_status":"not_applicable","claims":[{"kind":"fact","text":"乙","refs":[2]},{"kind":"fact","text":"丁","refs":[4]}]},{"task_id":2,"state":"unsupported","patient_status":"not_applicable","claims":[]}]}`, a, chunks)
	if len(draft.tasks) != 2 || draft.tasks[0].ID != 1 || draft.tasks[0].Purpose != "education" ||
		draft.tasks[1].ID != 2 || draft.tasks[1].State != "unsupported" || len(draft.claims) != 2 ||
		draft.claims[0].TaskID != 1 || draft.claims[1].TaskID != 1 {
		t.Fatal("任务和陈述对应错误", draft)
	}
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

func TestDraftPrerequisite(t *testing.T) {
	a := rag.Assessment{Requests: []rag.Request{{Purpose: "permission"}}}
	const raw = `{"items":[{"task_id":1,"state":"conditional","patient_status":"unknown","claims":[{"kind":"prerequisite","refs":[1],"text":"须先完成登记。"}]}]}`
	chunks := []rag.Chunk{{Content: "须先完成登记。"}}
	got, reason := assembleDraft(raw, a, chunks)
	if reason != "" || !strings.HasPrefix(got.body, "须先完成登记。[资料1]") || !strings.Contains(got.body, "确认") || len(got.claims) != 1 {
		t.Fatal(got, reason)
	}
	for _, bad := range []string{
		strings.Replace(raw, "prerequisite", "fact", 1),
		strings.Replace(raw, "unknown", "not_applicable", 1),
		strings.Replace(raw, `"patient_status":"unknown",`, "", 1),
		strings.Replace(raw, `"}]}`, `"},{"kind":"fact","refs":[1],"text":"直接办理。"}]}`, 1),
		strings.Replace(raw, "conditional", "answered", 1),
		strings.Replace(raw, `"unknown"`, `"met","patient_status":"unknown"`, 1),
	} {
		if out, stop := assembleDraft(bad, a, chunks); stop != constants.RejectReasonReviewRejected || out.body != "" {
			t.Fatal(bad, out, stop)
		}
	}
}

func TestClarifyAfterEvidence(t *testing.T) {
	for _, tc := range []struct {
		name, raw, code, reason string
		enabled                 bool
	}{
		{"missing stage", `{"items":[{"task_id":1,"state":"needs_context","missing":"stage","progress":false}]}`, constants.ResultClarify, constants.RejectReasonClarify, true},
		{"no evidence", `{"items":[{"task_id":1,"state":"unsupported","patient_status":"not_applicable","claims":[]}]}`, constants.ResultRejected, constants.RejectReasonNoKnowledge, true},
		{"disabled", `{"items":[{"task_id":1,"state":"needs_context","missing":"stage","progress":false}]}`, constants.ResultRejected, constants.RejectReasonClarify, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			k := &mockKnowledgeSearcher{chunks: []rag.Chunk{{ArticleID: "1", ArticleVersion: 1, Content: "不同阶段的要求不同"}}}
			model := &mockStreamer{ready: true, rawDraft: tc.raw}
			reviewer := &mockOutputReviewer{review: allowReview()}
			svc := newTestChatSendServiceWithAssessor(t, &mockAssessor{}, reviewer, model, k, &mockConversationPort{}, &mockMessagePort{}, &mockCrisisPort{})
			svc.clarificationEnabled = tc.enabled
			out := &mockSSEWriter{}
			if err := svc.Stream(t.Context(), newStreamInput("办理的时间呢"), out); err != nil {
				t.Fatal(err)
			}
			r := out.resultPayload(t)
			if k.searches != 1 || model.lastReq.UserMessage == "" || reviewer.called || r.ResultCode != tc.code || r.RejectReason != tc.reason || out.hasEvent(EventReferences) {
				t.Fatal(k.searches, r)
			}
			if (out.answerText() == clarificationFor("stage")) != (tc.code == constants.ResultClarify) {
				t.Fatal(out.answerText())
			}
		})
	}
}

func TestClarificationProgressAfterRetrieval(t *testing.T) {
	svc := newTestChatSendServiceWithAssessor(t, &mockAssessor{}, &mockOutputReviewer{}, &mockStreamer{}, &mockKnowledgeSearcher{}, &mockConversationPort{}, &mockMessagePort{}, &mockCrisisPort{})
	svc.clarificationEnabled = true
	answer, code := svc.clarificationReply(clarificationFor("display"), "display", false)
	if code != constants.ResultRejected || rag.IsClarificationReply(answer) || !strings.Contains(answer, "原文") {
		t.Fatal(code, answer)
	}
	for _, tc := range []struct {
		slot           string
		progress, want bool
	}{{"stage", true, true}, {"procedure", true, false}, {"stage", false, false}} {
		answer, code := svc.clarificationReply(clarificationFor("procedure"), tc.slot, tc.progress)
		if (code == constants.ResultClarify) != tc.want || rag.IsClarificationReply(answer) != tc.want {
			t.Fatal(tc, code, answer)
		}
	}
}

func TestConversationRebuildsOnlyDeliveredTaskStates(t *testing.T) {
	clarification := &entity.Message{Role: "assistant", Content: clarificationFor("stage"), ResultCode: constants.ResultClarify, SafetyChecked: true}
	h := []*entity.Message{
		{Role: "user", Content: "第一个问题"}, clarification,
		{Role: "user", Content: "第二个问题"}, {Role: "assistant", ResultCode: constants.ResultIntercepted, SafetyChecked: true},
		{Role: "user", Content: "第三个问题"}, {Role: "assistant", ResultCode: constants.ResultRejected, RejectReason: constants.RejectReasonNoKnowledge, SafetyChecked: true},
		{Role: "user", Content: "第四个问题"}, clarification,
	}
	c := buildConversation(h, 1000)
	turns := c.assessTurns()
	if len(turns) != 8 || c.pending != clarification.Content {
		t.Fatal(turns, c.pending)
	}
	for i, want := range []string{"closed", "blocked", "unsupported", rag.TaskWaiting} {
		if turns[i*2].TaskStatus != want || turns[i*2+1].TaskStatus != "" {
			t.Fatal(turns)
		}
	}
	h[7] = &entity.Message{Role: "user", Content: "未完成"}
	c = buildConversation(h, 1000)
	if c.pending != "" || c.tasks[5].status != "unanswered" || c.tasks[4].status != "unanswered" {
		t.Fatal(c)
	}
}

func TestReanswerMaintainsOriginalQuestionThroughReview(t *testing.T) {
	const question = "代办时要出示什么？"
	a := rag.Assessment{Requests: []rag.Request{{QuestionTurn: 2, Purpose: "education", Question: question}}, StandaloneQuery: question}
	plan, err := planForDraft(a, nil)
	if err != nil || !strings.Contains(plan, `"question_turn":2`) || !strings.Contains(plan, question) || supplementaryQuery(a) != question {
		t.Fatal(plan, err)
	}
	raw := `{"items":[{"task_id":1,"state":"answered","patient_status":"not_applicable","claims":[{"kind":"fact","text":"需出示证件。","refs":[1]}]}]}`
	d, reason := assembleDraft(raw, a, []rag.Chunk{{Content: "出示证件"}})
	if reason != "" || len(d.tasks) != 1 || d.tasks[0].QuestionTurn != 2 || d.tasks[0].Purpose != "education" {
		t.Fatal(d, reason)
	}
}
