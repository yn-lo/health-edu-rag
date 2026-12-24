package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"health-edu-rag/internal/domain/chat/entity"
	"health-edu-rag/internal/shared/constants"
	"health-edu-rag/internal/shared/identity"
	"health-edu-rag/internal/shared/rag"
)

func TestUnverifiedTextNeverLeavesService(t *testing.T) {
	pass := rag.OutputReview{BoundaryOK: true, EvidenceSupported: true}
	for _, tc := range []struct {
		name, draft               string
		review                    rag.OutputReview
		truncate, noDone, missing bool
	}{
		{"no citation", "周日开放。", pass, false, false, false},
		{"invalid citation", "周日开放。[资料1][资料9]", pass, false, false, false},
		{"wrong evidence", "周日开放。[资料1]", rag.OutputReview{BoundaryOK: true}, false, false, false},
		{"blocked before review", "建议立即停药。[资料1]", pass, false, false, false},
		{"missing reviewer", "周日开放。[资料1]", pass, false, false, true},
		{"truncated", "周日开放。[资料1]", pass, true, false, false},
		{"disconnect", "周日开放。[资料1]", pass, false, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mock := &mockOutputReviewer{review: tc.review}
			var reviewer rag.OutputReviewer = mock
			if tc.missing {
				reviewer = nil
			}
			k := &mockKnowledgeSearcher{chunks: []rag.Chunk{{ArticleVersion: 1, ArticleID: "11", Content: "周一开放。"}}}
			if tc.name == "blocked before review" {
				k.chunks[0].ContentRisk = "high"
			}
			m := &mockMessagePort{}
			svc := newTestChatSendServiceWithAssessor(t, &mockAssessor{}, reviewer, &mockStreamer{ready: true, tokens: []string{tc.draft}, truncated: tc.truncate, noDone: tc.noDone}, k, &mockConversationPort{}, m, &mockCrisisPort{})
			out := &mockSSEWriter{}
			err := svc.Stream(context.Background(), newStreamInput("什么时候开放"), out)
			if tc.truncate || tc.noDone {
				assertAppError(t, err, 503, "CHAT_LLM_UNAVAILABLE")
			} else if err != nil {
				t.Fatal(err)
			}
			if mock.called != (tc.name == "wrong evidence") {
				t.Fatalf("unexpected review call: %v", mock.called)
			}
			for _, e := range out.events {
				if strings.Contains(fmt.Sprint(e.data), tc.draft) {
					t.Fatalf("unsafe frame: %+v", e)
				}
			}
			last := lastAssistant(t, m)
			if strings.Contains(last.Content, tc.draft) || last.ResultCode == constants.ResultAnswered || out.hasEvent(EventReferences) {
				t.Fatalf("unsafe final: %+v", last)
			}
		})
	}
}

func TestRuleRiskSurvivesAssessorOutage(t *testing.T) {
	for q, wantCrisis := range map[string]bool{"我没有朋友，我想死": true, "我现在胸痛": false} {
		out := &mockSSEWriter{}
		svc := newTestChatSendServiceWithAssessor(t, &mockAssessor{err: errors.New("offline")}, nil, &mockStreamer{ready: true}, &mockKnowledgeSearcher{}, &mockConversationPort{}, &mockMessagePort{}, &mockCrisisPort{})
		if err := svc.Stream(context.Background(), newStreamInput(q), out); err != nil {
			t.Fatal(err)
		}
		if out.hasEvent(EventCrisis) != wantCrisis || (!wantCrisis && out.answerText() != rag.EmergencyGuidance()) {
			t.Errorf("lost safety guidance for %q", q)
		}
	}
}

func TestPatientHistoryChecksAllSourcesWithoutChangingStoredMessages(t *testing.T) {
	dept := int64(1)
	user := &entity.Message{Role: constants.MessageRoleUser, Content: "原问题"}
	stored := &entity.Message{Role: constants.MessageRoleAssistant, SafetyChecked: true, ResultCode: constants.ResultAnswered, Content: "旧文[资料1][资料2]", ReferencedChunks: []entity.Reference{{ArticleID: "1", ArticleVersion: 1}, {ArticleID: "2", ArticleVersion: 1}}}
	for _, tc := range []struct {
		name     string
		checked  bool
		code     string
		versions map[string]int
		visible  bool
	}{
		{"verified", true, constants.ResultAnswered, nil, true},
		{"legacy", false, constants.ResultAnswered, nil, false},
		{"partial", true, constants.ResultPartial, nil, false},
		{"withdrawn", true, constants.ResultAnswered, map[string]int{"1": 1}, false},
		{"revised", true, constants.ResultAnswered, map[string]int{"1": 1, "2": 2}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			original := *stored
			original.SafetyChecked, original.ResultCode = tc.checked, tc.code
			input := []*entity.Message{user, &original}
			out, err := patientMessages(context.Background(), &mockKnowledgeSearcher{current: tc.versions}, &dept, input)
			if err != nil {
				t.Fatal(err)
			}
			if out[0] != user || original.Content != stored.Content || len(original.ReferencedChunks) != 2 || input[1] != &original {
				t.Fatal("history modified in place")
			}
			if (out[1].Content == stored.Content) != tc.visible || (len(out[1].ReferencedChunks) > 0) != tc.visible {
				t.Fatalf("incorrect visibility: %+v", out[1])
			}
		})
	}
}

func TestRevisionDuringGenerationRejectsDraft(t *testing.T) {
	knowledge := &mockKnowledgeSearcher{chunks: []rag.Chunk{{ArticleID: "22", ArticleVersion: 1, ArticleTitle: "窗口", Content: "周一开放"}}, current: map[string]int{"22": 2}}
	msg := &mockMessagePort{}
	svc := newTestChatSendService(t, &mockStreamer{ready: true, tokens: []string{"周一开放[资料1]"}}, knowledge, &mockConversationPort{}, msg, &mockCrisisPort{})
	out := &mockSSEWriter{}
	if err := svc.Stream(context.Background(), newStreamInput("何时开放"), out); err != nil {
		t.Fatal(err)
	}
	if out.hasEvent(EventReferences) || strings.Contains(out.answerText(), "周一开放") || lastAssistant(t, msg).ResultCode != constants.ResultRejected {
		t.Fatal("stale answer exposed")
	}
}

func TestAnonymousContinuationRequiresOriginalDepartment(t *testing.T) {
	svc := newTestChatSendService(t, &mockStreamer{ready: true}, &mockKnowledgeSearcher{}, &mockConversationPort{}, &mockMessagePort{}, &mockCrisisPort{})
	svc.turns = newMockTurnRegistry()
	id := uuid.New()
	in := StreamInput{ConversationID: &id, Identity: identity.Identity{DeviceID: "test"}, Message: "那现在呢"}
	err := svc.Stream(context.Background(), in, &mockSSEWriter{})
	assertAppError(t, err, 409, "CHAT_SESSION_EXPIRED")
}

func TestGenerationAndReviewSharePopulationAndSeventhSource(t *testing.T) {
	chunks := make([]rag.Chunk, 7)
	for i := range chunks {
		chunks[i] = rag.Chunk{ArticleID: fmt.Sprint(i + 1), ArticleVersion: 3, Content: fmt.Sprintf("窗口%d周一开放", i+1),
			ArticleTitle: "服务时间", ApplicablePopulation: "仅限成人"}
	}
	convID, dept := uuid.New(), int64(1)
	conv := &mockConversationPort{conv: &entity.Conversation{ID: convID, PatientID: 100, LockedDeptID: &dept}}
	old := &entity.Message{Role: "assistant", Content: "失效内容[资料1]", ResultCode: constants.ResultAnswered,
		SafetyChecked: true, ReferencedChunks: []entity.Reference{{ArticleID: "88", ArticleVersion: 1}}}
	msg := &mockMessagePort{messages: []*entity.Message{{Role: "user", Content: "前一个问题"}, old}}
	knowledge := &mockKnowledgeSearcher{chunks: chunks, current: map[string]int{"88": 2, "7": 3}}
	assessor := &mockAssessor{}
	reviewer := &mockOutputReviewer{review: rag.OutputReview{BoundaryOK: true, EvidenceSupported: true}}
	streamer := &mockStreamer{ready: true, tokens: []string{"窗口7周一开放[资料7]"}}
	svc := newTestChatSendServiceWithAssessor(t, assessor, reviewer, streamer, knowledge, conv, msg, &mockCrisisPort{})
	out := &mockSSEWriter{}
	in := newStreamInput("第七个窗口呢")
	in.ConversationID = &convID
	if err := svc.Stream(context.Background(), in, out); err != nil {
		t.Fatal(err)
	}
	var request struct {
		Dept, Question string
		History        []rag.AssessTurn
	}
	if err := json.Unmarshal([]byte(reviewer.question), &request); err != nil {
		t.Fatal(err)
	}
	if request.Dept != "内科" || request.Question != in.Message || len(request.History) == 0 ||
		request.History[0].Content != "前一个问题" || !slices.Equal(request.History, assessor.lastHistory) {
		t.Fatalf("审核上下文缺失或不一致: %+v", request)
	}
	if strings.Contains(reviewer.question, "失效内容") || strings.Contains(fmt.Sprint(streamer.lastReq.History), "失效内容") ||
		old.Content != "失效内容[资料1]" {
		t.Fatal("失效回答进入模型上下文或原记录被改写")
	}
	if len(reviewer.evidence) != 7 || len(streamer.lastReq.ContextChunks) != 7 {
		t.Fatalf("资料数量不同: review=%d generation=%d", len(reviewer.evidence), len(streamer.lastReq.ContextChunks))
	}
	for i, evidence := range reviewer.evidence {
		want := fmt.Sprintf("《服务时间》\n适用人群：仅限成人\n窗口%d周一开放", i+1)
		if evidence != want || streamer.lastReq.ContextChunks[i] != fmt.Sprintf("[资料%d]\n%s", i+1, want) {
			t.Fatalf("资料 %d 丢失或错序: %s", i+1, evidence)
		}
	}
	if !strings.Contains(reviewer.answer, "窗口7周一开放[资料7]") ||
		strings.ReplaceAll(reviewer.answer, "[资料7]", "[资料1]") != out.answerText() {
		t.Fatalf("审核原文与最终引用不一致: %s -> %s", reviewer.answer, out.answerText())
	}
	result, last := out.resultPayload(t), lastAssistant(t, msg)
	if result.ResultCode != constants.ResultAnswered || len(result.References) != 1 ||
		result.References[0].ArticleID != "7" || result.References[0].ArticleVersion != 3 ||
		!slices.Equal(result.References, last.ReferencedChunks) || last.Content != out.answerText() ||
		knowledge.versionDept != dept || !slices.Equal(knowledge.versionIDs, []string{"7"}) {
		t.Fatalf("引用、科室或落库不一致: %+v", result)
	}
}

func TestPatientHistoryVisibilityAtAPI(t *testing.T) {
	id, dept := uuid.New(), int64(27)
	for _, tc := range []struct {
		name      string
		dept      *int64
		version   int
		refs      bool
		current   map[string]int
		lookupErr error
		visible   bool
	}{
		{"current", &dept, 2, true, map[string]int{"19": 2}, nil, true},
		{"revised", &dept, 2, true, map[string]int{"19": 3}, nil, false},
		{"withdrawn", &dept, 2, true, map[string]int{}, nil, false},
		{"no department", nil, 2, true, nil, nil, false},
		{"no version", &dept, 0, true, map[string]int{}, nil, false},
		{"no sources", &dept, 0, false, nil, nil, false},
		{"lookup failed", &dept, 2, true, nil, errors.New("lookup failed"), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stored := &entity.Message{ID: uuid.New(), Role: "assistant", Content: "旧文[资料1]", SafetyChecked: true, ResultCode: constants.ResultAnswered}
			if tc.refs {
				stored.ReferencedChunks = []entity.Reference{{ArticleID: "19", ArticleVersion: tc.version}}
			}
			checker := &mockKnowledgeSearcher{current: tc.current, versionErr: tc.lookupErr}
			svc := NewConversationService(checker, &mockConvRepo{items: map[uuid.UUID]*entity.Conversation{id: {ID: id, LockedDeptID: tc.dept}}},
				&mockMsgRepo{msgs: []*entity.Message{stored}})
			items, err := svc.ListMessages(context.Background(), id, 1, nil, 50)
			if tc.lookupErr != nil {
				if !errors.Is(err, tc.lookupErr) || len(items) != 0 {
					t.Fatal("核验失败仍返回历史")
				}
				return
			}
			if err != nil || len(items) != 1 {
				t.Fatalf("history: %v, %v", items, err)
			}
			if tc.dept != nil && tc.refs && checker.versionDept != dept {
				t.Fatalf("wrong department: %d", checker.versionDept)
			}
			m := items[0]
			if (strings.Contains(m.Content, "旧文") != tc.visible) || (len(m.References) != 0) != tc.visible ||
				m.ResultCode == nil || (*m.ResultCode == constants.ResultAnswered) != tc.visible || stored.Content != "旧文[资料1]" {
				t.Fatalf("incorrect history: %+v", m)
			}
		})
	}
}

func TestFinalSourceLookupFailsClosed(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
	}{
		{"withdrawn", nil}, {"unavailable", errors.New("offline")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			k := &mockKnowledgeSearcher{chunks: []rag.Chunk{{ArticleID: "7", ArticleVersion: 3, Content: "标记正文", ArticleTitle: "窗口"}},
				current: map[string]int{}, versionErr: tc.err}
			msg, out := &mockMessagePort{}, &mockSSEWriter{}
			svc := newTestChatSendService(t, &mockStreamer{ready: true, tokens: []string{"标记正文[资料1]"}}, k, &mockConversationPort{}, msg, &mockCrisisPort{})
			if err := svc.Stream(context.Background(), newStreamInput("开放时间"), out); err != nil {
				t.Fatal(err)
			}
			last := lastAssistant(t, msg)
			if k.versionDept != 1 || !slices.Equal(k.versionIDs, []string{"7"}) || out.hasEvent(EventReferences) ||
				strings.Contains(fmt.Sprint(out.events), "标记正文") || strings.Contains(last.Content, "标记正文") ||
				last.ResultCode != constants.ResultRejected || len(last.ReferencedChunks) != 0 || len(out.resultPayload(t).References) != 0 {
				t.Fatal("核验失败时错误放行")
			}
		})
	}
}
