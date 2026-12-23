package service

import (
	"context"
	"errors"
	"fmt"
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
			var reviewer rag.OutputReviewer = &mockOutputReviewer{review: tc.review}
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
	for _, q := range []string{"我没有朋友，我想死", "我现在胸痛"} {
		out := &mockSSEWriter{}
		svc := newTestChatSendServiceWithAssessor(t, &mockAssessor{err: errors.New("offline")}, nil, &mockStreamer{ready: true}, &mockKnowledgeSearcher{}, &mockConversationPort{}, &mockMessagePort{}, &mockCrisisPort{})
		if err := svc.Stream(context.Background(), newStreamInput(q), out); err != nil {
			t.Fatal(err)
		}
		if !out.hasEvent(EventCrisis) && out.answerText() != rag.EmergencyGuidance() {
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
		chunks[i] = rag.Chunk{ArticleID: fmt.Sprint(i + 1), ArticleVersion: 3, Content: "周一开放", ArticleTitle: "窗口", ApplicablePopulation: "仅限成人"}
	}
	docs, review := chunkContentsForLLM(chunks), chunkContents(chunks)
	if len(docs) != 7 || len(review) != 7 || docs[6] != "[资料7]\n"+review[6] || !strings.Contains(review[6], "仅限成人") {
		t.Fatalf("different evidence %v %v", docs, review)
	}
	text, refs := normalizeCitations("结论[资料7]", chunks)
	if text != "结论[资料1]" || len(refs) != 1 || refs[0].ArticleID != "7" || refs[0].ArticleVersion != 3 {
		t.Fatal("wrong article or version")
	}
}
