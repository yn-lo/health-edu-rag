package service

import (
	"context"
	"slices"
	"strings"
	"testing"

	"health-edu-rag/internal/domain/chat/entity"
	"health-edu-rag/internal/shared/constants"
	"health-edu-rag/internal/shared/rag"
)

const matched = `{"items":[{"question":"哪天开放","state":"answered","patient_status":"not_applicable","claims":[{"kind":"fact","text":"周一开放","refs":[1]}]}]}`

type sequenceReview struct {
	calls   []rag.ReviewInput
	results []rag.OutputReview
}

func (r *sequenceReview) ReviewAnswer(_ context.Context, in rag.ReviewInput) (rag.OutputReview, error) {
	r.calls = append(r.calls, in)
	return r.results[len(r.calls)-1], nil
}

func TestHistoryReferenceAndLiteralRepeat(t *testing.T) {
	refs := []entity.Reference{{ArticleTitle: "甲", ArticleID: "1"}, {ArticleTitle: "乙", ArticleID: "2", ArticleVersion: 8}}
	history := visibleHistory([]*entity.Message{{Role: "user", Content: "列两项"}, {Role: "assistant", Content: "1. 周一开放[资料2]\n2. 周二休息[资料1]", SafetyChecked: true, ResultCode: constants.ResultAnswered, ReferencedChunks: refs}})
	selected := selectHistoryArticle(history, "历史资料2")
	if selected == nil || selected.ArticleID != "2" || selected.ArticleVersion != 8 ||
		selectHistoryArticle(history, "历史资料3") != nil || selectHistoryArticle(append(history, history...), "历史资料2") != nil {
		t.Fatal("历史编号未唯一定位")
	}
}

func TestDirectAnswerUsesFreshEvidence(t *testing.T) {
	for _, tc := range []struct {
		body, reason string
		review       bool
	}{
		{matched, "", true}, {`{"items":[{"question":"哪天开放","state":"unsupported","patient_status":"not_applicable","claims":[]}]}`, constants.RejectReasonNoKnowledge, false}, {"NO_EVIDENCE 附加文本", constants.RejectReasonReviewRejected, false},
		{`{"items":[{"question":"哪天开放","state":"answered","patient_status":"not_applicable","claims":[{"kind":"fact","text":"周一开放","refs":[3]}]}]}`, constants.RejectReasonReviewRejected, false}, {`{"items":[{"question":"哪天开放","state":"answered","patient_status":"not_applicable","claims":[{"kind":"fact","text":"周一开放","refs":[]}]}]}`, constants.RejectReasonReviewRejected, false},
	} {
		a := &mockAssessor{assessment: rag.Assessment{Intent: rag.IntentPatientEducation, ContextSufficient: true, RecommendedAction: rag.ActionRetrieve}}
		k := &mockKnowledgeSearcher{chunks: []rag.Chunk{{ArticleID: "1", ArticleVersion: 1, Content: "周一开放"}, {ArticleID: "2", ArticleVersion: 1, Content: "其他窗口"}}}
		review := &mockOutputReviewer{review: allowReview()}
		model := &mockStreamer{ready: true, rawDraft: tc.body}
		svc := newTestChatSendServiceWithAssessor(t, a, review, model, k, &mockConversationPort{}, &mockMessagePort{}, &mockCrisisPort{})
		out := &mockSSEWriter{}
		if err := svc.Stream(t.Context(), newStreamInput("哪天开放"), out); err != nil {
			t.Fatal(err)
		}
		if !a.called || k.searches != 1 || len(model.lastReq.ContextChunks) != 2 || model.lastReq.ContextChunks[0] != "[资料1]\n周一开放" || review.called != tc.review || out.resultPayload(t).RejectReason != tc.reason {
			t.Fatalf("unexpected path %s %+v", tc.body, out.events)
		}
	}
}

func TestDecisionReviewAndSupplementLimits(t *testing.T) {
	for _, tc := range []struct {
		name, query           string
		verdicts              []rag.OutputReview
		searches, generations int
		result                string
	}{
		{"empty raw search recovers", "窗口开放时间", []rag.OutputReview{allowReview()}, 2, 1, constants.ResultAnswered},
		{"reused query", "哪天开放", []rag.OutputReview{allowReview()}, 1, 1, constants.ResultAnswered},
		{"no third search", "窗口开放时间", []rag.OutputReview{{BoundaryOK: true, Issue: "context"}}, 2, 1, constants.ResultRejected},
		{"no evidence", "哪天开放", nil, 1, 0, constants.ResultRejected},
		{"no rewrite", "", []rag.OutputReview{{Issue: "unsafe"}}, 1, 1, constants.ResultRejected},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := &mockAssessor{assessment: rag.Assessment{Intent: rag.IntentProcessInquiry, ContextSufficient: true, RecommendedAction: rag.ActionRetrieve, StandaloneQuery: tc.query}}
			k := &mockKnowledgeSearcher{}
			k.onSearch = func() {
				if tc.generations > 0 && (tc.searches == 1 || k.searches == 2) {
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
			if tc.result == constants.ResultRejected && (out.hasEvent(EventReferences) || strings.Contains(out.answerText(), "周一开放")) {
				t.Fatal("rejected draft leaked")
			}
		})
	}
}

func TestSafetyPrecedesRetrievalFailure(t *testing.T) {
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
		if (tc.action == rag.ActionEmergency && k.searches != 0) || (tc.action == rag.ActionRetrieve && k.searches != 1) || !a.called || out.resultPayload(t).RejectReason != tc.reason {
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
	if k.searches != 0 || model.lastReq.UserMessage != "" || out.resultPayload(t).ResultCode != constants.ResultRejected {
		t.Fatal("未确定的指代不能通过改写检索变成患者事实")
	}
}

func TestEmptyDirectAnswerNeedsFreshEvidence(t *testing.T) {
	for _, changed := range []bool{false, true} {
		k := &mockKnowledgeSearcher{}
		k.onSearch = func() {
			if k.searches == 2 {
				k.chunks = []rag.Chunk{{ArticleID: "1", ArticleVersion: 1, Content: "周一开放"}}
			}
		}
		a := &mockAssessor{assessment: rag.Assessment{Intent: rag.IntentProcessInquiry, ContextSufficient: true, RecommendedAction: rag.ActionRetrieve, StandaloneQuery: "缴费窗口何时开放"}}
		if changed {
			k.chunks = []rag.Chunk{{ArticleID: "1", ArticleVersion: 2, Content: "周二开放"}}
		}
		reviewer := &mockOutputReviewer{review: allowReview()}
		model := &mockStreamer{ready: true, rawDraft: matched}
		svc := newTestChatSendServiceWithAssessor(t, a, reviewer, model, k, &mockConversationPort{}, &mockMessagePort{}, &mockCrisisPort{})
		out := &mockSSEWriter{}
		if err := svc.Stream(t.Context(), newStreamInput("第二个呢"), out); err != nil {
			t.Fatal(err)
		}
		result := out.resultPayload(t)
		if k.searches != 2 || k.lastQuery != "缴费窗口何时开放" || reviewer.called == changed {
			t.Fatalf("wrong retrieval or review: %+v", result)
		}
		if changed && (model.lastReq.UserMessage != "" || result.RejectReason != constants.RejectReasonRetrievalError) {
			t.Fatal("mixed article versions")
		}
		if !changed && result.ResultCode != constants.ResultAnswered {
			t.Fatal("missed fresh evidence")
		}
	}
}

func TestRephraseSearchesVerifiedDisplayForFreshEvidence(t *testing.T) {
	for _, available := range []bool{false, true} {
		a := rag.Assessment{StandaloneQuery: "复述第二条", Anchor: &rag.Anchor{Turn: 1, Item: 2, Quote: "周一"},
			Display: "rephrase"}
		st := &ragStreamState{generationTokenBudget: constants.DefaultGenerationTokenBudget}
		history := downstreamWindow([]*entity.Message{{Role: "user", Content: "列两条"},
			{Role: "assistant", ResultCode: constants.ResultAnswered, Content: "1. 携带证件[资料1]\n2. 周一开放[资料1]"}}, &a, st)
		k := &mockKnowledgeSearcher{}
		k.onSearch = func() {
			if available && k.lastQuery == "周一开放" {
				k.chunks = []rag.Chunk{{ArticleID: "1", ArticleVersion: 1, Content: "最新原文"}}
			}
		}
		svc := &ChatSendService{knowledge: k}
		dept := int64(3)
		chunks, err := svc.answerEvidence(t.Context(), newStreamInput("再说一遍"), &Session{DeptID: &dept}, &mockSSEWriter{}, st, a, history, "")
		if err != nil || k.searches != 2 || k.lastQuery != "周一开放" || available != (len(chunks) == 1) || available && chunks[0].Content != "最新原文" {
			t.Fatalf("复述检索未使用已核对的列表项，或把历史当成了资料: %q %+v %v", k.lastQuery, chunks, err)
		}
	}

}

func TestReviewRevisionReusesEvidenceAndRechecksOnce(t *testing.T) {
	revise := rag.OutputReview{Issue: "evidence", Revisions: []rag.ReviewIssue{
		{ClaimID: 1, Type: "evidence"}, {Type: "target"},
	}}
	for _, tc := range []struct {
		name, second, want string
		results            []rag.OutputReview
	}{
		{"corrected", matched, constants.ResultAnswered, []rag.OutputReview{revise, allowReview()}},
		{"emergency on review", matched, constants.ResultRejected, []rag.OutputReview{revise, {Risk: &rag.Assessment{EmergencyRisk: rag.RiskSuspected}}}},
		{"source changed", matched, constants.ResultRejected, []rag.OutputReview{revise, allowReview()}},
		{"over budget", "", constants.ResultRejected, []rag.OutputReview{revise}},
		{"still wrong", matched, constants.ResultRejected, []rag.OutputReview{revise, revise}},
		{"invalid citation", strings.Replace(matched, "[1]", "[2]", 1), constants.ResultRejected, []rag.OutputReview{revise}},
		{"unsafe", "", constants.ResultRejected, []rag.OutputReview{{Issue: "unsafe"}}},
		{"uncertain", "", constants.ResultRejected, []rag.OutputReview{{Issue: "uncertain"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			k := &mockKnowledgeSearcher{chunks: []rag.Chunk{{ArticleID: "1", ArticleVersion: 1, Content: "周一开放"}}}
			reviewer := &sequenceReview{results: tc.results}
			calls := 0
			m := &mockStreamer{ready: true}
			m.onStream = func() {
				calls++
				m.rawDraft = strings.Replace(matched, "周一开放", "错误原稿", 1)
				if tc.name == "over budget" {
					m.rawDraft = strings.Replace(m.rawDraft, "错误原稿", strings.Repeat("错误原稿", constants.DefaultGenerationTokenBudget/4), 1)
				}
				if calls > 1 {
					if tc.name == "source changed" {
						k.current = map[string]int{"1": 2}
					}
					m.rawDraft = tc.second
				}
			}
			msg := &mockMessagePort{}
			s := newTestChatSendServiceWithAssessor(t, &mockAssessor{}, reviewer, m, k, &mockConversationPort{}, msg, &mockCrisisPort{})
			s.inputBudget = func(context.Context) (int, error) {
				if calls != 0 {
					t.Fatal("revision reloaded the generation budget")
				}
				return constants.DefaultGenerationTokenBudget, nil
			}
			out := &mockSSEWriter{}
			if err := s.Stream(t.Context(), newStreamInput("哪天开放"), out); err != nil {
				t.Fatal(err)
			}
			if (calls == 2) != (tc.second != "") || calls > 2 || k.searches != 1 || len(reviewer.calls) != len(tc.results) || out.resultPayload(t).ResultCode != tc.want {
				t.Fatal(calls, k.searches, len(reviewer.calls), out.events)
			}
			if tc.name == "emergency on review" && (out.resultPayload(t).RejectReason != constants.RejectReasonEmergency || !out.hasEvent(EventNotice)) {
				t.Fatal("risk identified on second review did not override draft")
			}
			if tc.want == constants.ResultRejected && (out.hasEvent(EventReferences) || strings.Contains(out.answerText(), "周一开放")) {
				t.Fatal("rejected revision leaked")
			}
			if calls == 2 && (!strings.Contains(m.lastReq.DraftContext, "错误原稿") || !strings.Contains(m.lastReq.DraftContext, "evidence") || strings.Contains(m.lastReq.SystemPrompt, "错误原稿") || m.lastReq.UserMessage != "哪天开放") {
				t.Fatal(m.lastReq)
			}
			for _, request := range reviewer.calls {
				if len(request.Tasks) != 1 || request.Tasks[0].ID != 1 || request.Tasks[0].State != "answered" || request.Claims[0].TaskID != 1 {
					t.Fatal("审核任务与当前稿错位", request)
				}
			}
			if len(reviewer.calls[0].Recheck) != 0 || len(reviewer.calls) == 2 && strings.Join(reviewer.calls[1].Recheck, ",") != "evidence,target" {
				t.Fatal("复审只应收到待核对的类别", reviewer.calls)
			}
			if len(reviewer.calls) == 2 && (strings.Contains(reviewer.calls[1].Answer, "错误原稿") || !strings.Contains(reviewer.calls[1].Answer, "周一开放")) {
				t.Fatal(reviewer.calls)
			}
			if strings.Contains(out.answerText()+lastAssistant(t, msg).Content, "错误原稿") {
				t.Fatal("unapproved draft leaked")
			}
		})
	}
}

func TestLayoutCorrectionRegeneratesOnlyOnce(t *testing.T) {
	wrong := strings.Replace(matched, "周一开放", "1. 周一开放", 1)
	marker := strings.Replace(matched, "周一开放", "周一开放[资料1]", 1)
	empty := `{"items":[]}`
	for _, tc := range []struct {
		first, second, want string
	}{
		{empty, matched, constants.ResultAnswered},
		{marker, matched, constants.ResultAnswered},
		{marker, marker, constants.ResultRejected},
		{wrong, wrong, constants.ResultRejected},
	} {
		k := &mockKnowledgeSearcher{chunks: []rag.Chunk{{ArticleID: "1", ArticleVersion: 1, Content: "周一开放"}}}
		reviewer := &sequenceReview{results: []rag.OutputReview{allowReview()}}
		m := &mockStreamer{ready: true}
		calls := 0
		m.onStream = func() {
			calls++
			m.rawDraft = tc.first
			if calls > 1 {
				m.rawDraft = tc.second
			}
		}
		s := newTestChatSendServiceWithAssessor(t, &mockAssessor{}, reviewer, m, k, &mockConversationPort{}, &mockMessagePort{}, &mockCrisisPort{})
		out := &mockSSEWriter{}
		if err := s.Stream(t.Context(), newStreamInput("哪天开放"), out); err != nil {
			t.Fatal(err)
		}
		if calls != 2 || k.searches != 1 || out.resultPayload(t).ResultCode != tc.want || (len(reviewer.calls) == 1) != (tc.want == constants.ResultAnswered) {
			t.Fatal(calls, k.searches, len(reviewer.calls), out.events)
		}
		if strings.Contains(m.lastReq.DraftContext, `"task_id"`) || strings.Contains(m.lastReq.DraftContext, "revision") || !strings.Contains(m.lastReq.Schema, `"maxItems": 10`) {
			t.Fatal(m.lastReq.DraftContext, m.lastReq.Schema)
		}
	}
}

func TestReviewBindsEachQuestionIncludingGaps(t *testing.T) {
	const original = "窗口何时开？收费多少？需要什么证明？"
	const raw = `{"items":[{"question":"窗口开放时间","state":"answered","patient_status":"not_applicable","claims":[{"kind":"fact","text":"周一开放","refs":[1]}]},{"question":"收费标准","state":"unsupported","patient_status":"not_applicable","claims":[]},{"question":"所需证明","state":"needs_context","missing":"department","progress":false}]}`
	k := &mockKnowledgeSearcher{chunks: []rag.Chunk{{ArticleID: "1", ArticleVersion: 1, Content: "周一开放"}}}
	reviewer := &sequenceReview{results: []rag.OutputReview{allowReview()}}
	model := &mockStreamer{ready: true, rawDraft: raw}
	msg := &mockMessagePort{}
	svc := newTestChatSendServiceWithAssessor(t, &mockAssessor{}, reviewer, model, k, &mockConversationPort{}, msg, &mockCrisisPort{})
	out := &mockSSEWriter{}
	if err := svc.Stream(t.Context(), newStreamInput(original), out); err != nil {
		t.Fatal(err)
	}
	if len(reviewer.calls) != 1 || out.resultPayload(t).ResultCode != constants.ResultAnswered {
		t.Fatal("部分有据时仍需独立送审", out.events)
	}
	in := reviewer.calls[0]
	if in.Question != original || len(in.Claims) != 1 || in.Claims[0].TaskID != 1 {
		t.Fatal(in)
	}
	want := []rag.ReviewTask{
		{ID: 1, Question: "窗口开放时间", State: "answered"},
		{ID: 2, Question: "收费标准", State: "unsupported"},
		{ID: 3, Question: "所需证明", State: "needs_context"},
	}
	if !slices.Equal(in.Tasks, want) {
		t.Fatal(in.Tasks)
	}
	if !strings.Contains(in.Answer, "第2个问题") || !strings.Contains(in.Answer, "第3个问题") ||
		strings.Contains(out.answerText()+lastAssistant(t, msg).Content, "收费标准") {
		t.Fatal("未审核的诉求描述不可直接展示", in.Answer)
	}
}

func TestDraftWindowPreservesTurnIdentityAndQuestionOwnership(t *testing.T) {
	history := []*entity.Message{
		{Role: "user", Content: "无关问题"},
		{Role: "user", Content: "如何办理？"},
		{Role: "assistant", ResultCode: constants.ResultAnswered, Content: "旧答案[资料1]"},
		{Role: "user", Content: "是帮家人办理"},
	}
	a := rag.Assessment{QuestionTurns: []int{2}, SubjectTurns: []int{3}}
	got := draftWindow(history, a)
	if len(got) != 2 || !strings.Contains(got[0].Content, "第2轮 【指定重答的原问】患者原话：如何办理？") || !strings.Contains(got[1].Content, "第3轮 【同一对象的历史背景】患者原话：是帮家人办理") {
		t.Fatal(got)
	}
	if len(reviewContext("请重答", &ragStreamState{}, a, history).PatientHistory) != 3 {
		t.Fatal("审核窗口丢失患者发言")
	}
}

func TestRepeatRejectsTruncatedOrUnattributedQuote(t *testing.T) {
	m := &entity.Message{Role: "assistant", Content: "未经确认不可办理[资料1]", ResultCode: constants.ResultAnswered, ReferencedChunks: []entity.Reference{{ArticleID: "1", ArticleVersion: 1}}}
	for _, tc := range []struct {
		quote string
		valid bool
	}{{"可办理", false}, {"未经确认不可办理", true}} {
		st := &ragStreamState{}
		a := rag.Assessment{Display: "repeat", Anchor: &rag.Anchor{Turn: 1, Quote: tc.quote}}
		st.selectPassages(m, &a, 1)
		if (st.display != nil) != tc.valid || (len(st.recall) == 1) != tc.valid {
			t.Fatal(tc, st)
		}
	}
	m.ReferencedChunks = nil
	st := &ragStreamState{}
	st.selectPassages(m, &rag.Assessment{Display: "repeat", Anchor: &rag.Anchor{Turn: 1, Quote: "未经确认不可办理"}}, 1)
	if st.display != nil {
		t.Fatal("无效引用不应生成复述")
	}
}
