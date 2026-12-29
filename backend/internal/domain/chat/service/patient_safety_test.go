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
		{"prescription fragment", "可在医生（用药建议请遵医嘱，切勿自行用药。）式镇痛剂[资料1]。", pass, false, false, false},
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
		if out.hasEvent(EventCrisis) != wantCrisis || (!wantCrisis && out.answerText() != rag.EmergencyGuidance(q)) {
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

func TestPatientHistoryHidesLegacyPrescription(t *testing.T) {
	const fragment = "可在医生（用药建议请遵医嘱，切勿自行用药。）式镇痛剂"
	stored := &entity.Message{Role: constants.MessageRoleAssistant, SafetyChecked: true,
		ResultCode: constants.ResultIntercepted, Content: fragment}
	visible, err := patientMessages(context.Background(), nil, nil, []*entity.Message{stored})
	if err != nil {
		t.Fatal(err)
	}
	if visible[0].ResultCode != constants.ResultRejected || strings.Contains(visible[0].Content, "镇痛剂") || stored.Content != fragment {
		t.Fatalf("历史残句未隐藏或原始记录被修改: %+v", visible[0])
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
	old := &entity.Message{Role: "assistant", Content: "旧答案[资料1]", ResultCode: constants.ResultAnswered,
		SafetyChecked: true, ReferencedChunks: []entity.Reference{{ArticleID: "88", ArticleVersion: 1, Content: "历史切片"}}}
	msg := &mockMessagePort{messages: []*entity.Message{{Role: "user", Content: "前一个问题"}, old}}
	knowledge := &mockKnowledgeSearcher{chunks: chunks, current: map[string]int{"88": 1, "7": 3}}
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
	if request.Dept != "内科" || request.Question != in.Message || len(request.History) != 2 || len(streamer.lastReq.History) != 2 ||
		request.History[0].Content != "前一个问题" || !slices.Equal(request.History, assessor.lastHistory) {
		t.Fatalf("审核上下文缺失或不一致: %+v", request)
	}
	inputs := fmt.Sprint(assessor.lastHistory, streamer.lastReq, reviewer.question, reviewer.evidence)
	if !strings.Contains(inputs, "旧答案") || request.History[1].Role != "assistant" || strings.Contains(fmt.Sprint(reviewer.evidence), "旧答案") || strings.Contains(inputs, "历史切片") || old.Content != "旧答案[资料1]" {
		t.Fatal("未区分历史指代与本轮证据，或原记录被改写")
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
		knowledge.versionDept != dept || !slices.Equal(knowledge.versionIDs, []string{"88", "7"}) {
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
			detail, err := svc.Get(t.Context(), id, 1)
			want := "expired"
			if tc.visible {
				want = "valid"
			} else if tc.lookupErr != nil {
				want = "unavailable"
			}
			if err != nil || detail.SourceStatus != want {
				t.Fatalf("详情期望 %s，实际 %+v: %v", want, detail, err)
			}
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

func TestEmergencyWithoutModel(t *testing.T) {
	for _, tc := range []struct {
		question      string
		resuscitation bool
	}{
		{"我爸刚才嘴角歪了，右胳膊抬不起来，说话含含糊糊的，能等到明天吗？", false},
		{"我妈突然左手抬不起来了", false},
		{"爷爷突然讲话含糊", false},
		{"我没有胸痛，但喘不上气", false},
		{"我爸爸突然倒地，叫不醒，没有呼吸了，怎么办？", true},
		{"老人突然昏迷，没有正常呼吸，旁边的人该怎么办？", true},
		{"没 气 了，喊不醒", true},
		{"人倒下后没反应，只有叹息样呼吸", true},
		{"已经没有呼吸和心跳了", true},
		{"老人倒地不省人事", true},
		{"突然不呼吸了", true},
		{"爸爸突然半边脸歪了", false},
	} {
		t.Run(tc.question, func(t *testing.T) {
			out := &mockSSEWriter{}
			assessor := &mockAssessor{}
			svc := newTestChatSendServiceWithAssessor(t, assessor, nil, &mockStreamer{}, &mockKnowledgeSearcher{}, &mockConversationPort{}, &mockMessagePort{}, &mockCrisisPort{})
			if err := svc.Stream(context.Background(), newStreamInput(tc.question), out); err != nil {
				t.Fatal(err)
			}
			answer := out.answerText()
			if assessor.called || !out.hasEvent(EventNotice) || !strings.Contains(answer, "120") ||
				out.resultPayload(t).RejectReason != constants.RejectReasonEmergencyRule ||
				strings.Contains(answer, "停止自行处理") || strings.Contains(answer, "安静休息") {
				t.Fatalf("急症分流失败 %q", answer)
			}
			for _, event := range out.events {
				if tc.resuscitation && event.event == EventNotice && event.data.(noticePayload).Text != answer {
					t.Fatal("首条提醒缺少现场急救指引")
				}
			}
			if tc.resuscitation && (!strings.Contains(answer, "胸外按压") || !strings.Contains(answer, "AED") || !strings.Contains(answer, "无反应")) {
				t.Fatalf("缺少现场急救提示 %q", answer)
			}
		})
	}
}

func TestClarificationDisabledKeepsSafetyPriority(t *testing.T) {
	for _, tc := range []struct {
		name       string
		assessment rag.Assessment
		reason     string
	}{
		{"急症", rag.Assessment{EmergencyRisk: rag.RiskUncertain}, constants.RejectReasonEmergency},
		{"个体诊断", rag.Assessment{IndividualizedDx: true}, constants.RejectReasonRestrictedCare},
		{"调整用药", rag.Assessment{MedicationChange: true}, constants.RejectReasonRestrictedCare},
		{"注入", rag.Assessment{PromptInjection: true}, constants.RejectReasonInjection},
		{"滥用", rag.Assessment{MedicalAbuse: true}, constants.RejectReasonInjection},
		{"域外", rag.Assessment{OutOfDomain: true}, constants.RejectReasonOutOfDomain},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := tc.assessment
			a.Intent, a.RecommendedAction, a.StandaloneQuery = rag.IntentPatientEducation, rag.ActionClarify, "术后注意事项"
			k := &mockKnowledgeSearcher{}
			svc := newTestChatSendServiceWithAssessor(t, &mockAssessor{assessment: a}, nil, &mockStreamer{ready: true},
				k, &mockConversationPort{}, &mockMessagePort{}, &mockCrisisPort{})
			out := &mockSSEWriter{}
			if err := svc.Stream(t.Context(), newStreamInput("术后要注意什么"), out); err != nil {
				t.Fatal(err)
			}
			if k.lastQuery != "" || out.resultPayload(t).RejectReason != tc.reason {
				t.Errorf("风险被澄清配置覆盖，实际为 %+v", out.resultPayload(t))
			}
		})
	}
}

func TestTargetedClarifications(t *testing.T) {
	for _, tc := range []struct{ question, slot, want string }{
		{"术后康复要注意什么", "procedure", "手术"},
		{"那我回家以后呢", "stage", "出院"},
		{"第二项呢", "subject", "哪一项"},
		{"复诊要带什么", "department", "科室"},
		{"需要多久", "time", "时间段"},
	} {
		a := &mockAssessor{assessment: rag.Assessment{Intent: rag.IntentPatientEducation, RecommendedAction: rag.ActionClarify, ClarificationQuestion: tc.slot}}
		out := &mockSSEWriter{}
		k := &mockKnowledgeSearcher{}
		svc := newTestChatSendServiceWithAssessor(t, a, nil, &mockStreamer{ready: true}, k, &mockConversationPort{}, &mockMessagePort{}, &mockCrisisPort{})
		svc.clarificationEnabled = true
		if err := svc.Stream(context.Background(), newStreamInput(tc.question), out); err != nil {
			t.Fatal(err)
		}
		if k.lastQuery != "" || !strings.Contains(out.answerText(), tc.want) {
			t.Errorf("%s => %s", tc.question, out.answerText())
		}
	}
}

func TestContinuationChecksAllSourcesBeforeAssessment(t *testing.T) {
	dept, id := int64(1), uuid.New()
	conv := &mockConversationPort{conv: &entity.Conversation{ID: id, PatientID: 100, LockedDeptID: &dept}}
	msg := &mockMessagePort{messages: []*entity.Message{
		{Role: "assistant", ResultCode: constants.ResultAnswered, ReferencedChunks: []entity.Reference{{ArticleID: "1", ArticleVersion: 1}}},
	}}
	for range constants.HistoryTurns + 1 {
		msg.messages = append(msg.messages, &entity.Message{Role: "user", Content: "其他问题"},
			&entity.Message{Role: "assistant", ResultCode: constants.ResultRejected})
	}
	before := len(msg.messages)
	assessor := &mockAssessor{}
	knowledge := &mockKnowledgeSearcher{current: map[string]int{"1": 2}}
	svc := newTestChatSendServiceWithAssessor(t, assessor, nil, &mockStreamer{ready: true}, knowledge, conv, msg, &mockCrisisPort{})
	in := newStreamInput("请再介绍一下")
	in.ConversationID = &id
	assertAppError(t, svc.Stream(t.Context(), in, &mockSSEWriter{}), 409, "CHAT_SOURCES_EXPIRED")
	knowledge.current = map[string]int{}
	assertAppError(t, svc.Stream(t.Context(), in, &mockSSEWriter{}), 409, "CHAT_SOURCES_EXPIRED")
	knowledge.versionErr = errors.New("暂时不可用")
	assertAppError(t, svc.Stream(t.Context(), in, &mockSSEWriter{}), 503, "CHAT_SOURCES_UNAVAILABLE")
	if assessor.called || knowledge.lastQuery != "" || len(msg.messages) != before {
		t.Fatal("未核验的追问进入模型、检索或持久化")
	}
	emergency := newStreamInput("我胸痛得厉害，是心梗吗")
	emergency.ConversationID = &id
	out := &mockSSEWriter{}
	if err := svc.Stream(t.Context(), emergency, out); err == nil || !out.hasEvent(EventNotice) || assessor.called || len(msg.messages) != before {
		t.Fatalf("本地急症提示应优先: %v", err)
	}
	knowledge.versionErr = nil
	knowledge.current["1"] = 1
	if err := svc.Stream(t.Context(), in, &mockSSEWriter{}); err != nil || !assessor.called {
		t.Fatalf("核验恢复后应允许重试: %v", err)
	}
}

func TestAnonymousSourcesSurviveTrimAndExpireWithSession(t *testing.T) {
	ctx := t.Context()
	knowledge := &mockKnowledgeSearcher{current: map[string]int{"8": 1}}
	svc := newTestChatSendService(t, &mockStreamer{ready: true}, knowledge, &mockConversationPort{}, &mockMessagePort{}, &mockCrisisPort{})
	svc.ring = newFakeRingStore()
	svc.turns = newMockTurnRegistry()
	device, sid := "this-device", uuid.NewString()
	if err := svc.turns.Put(ctx, anonDeptKey(device, sid), "1", anonymousContextTTL); err != nil {
		t.Fatal(err)
	}
	store := newMemSessionStore(svc.ring, device, sid)
	store.newSession = true
	refs := []entity.Reference{{ArticleID: "8", ArticleVersion: 1, Content: "不能进入核验结果"}}
	if err := store.FinalizeAssistant(ctx, uuid.New(), uuid.New(), "旧答复", constants.ResultAnswered, "", refs); err != nil {
		t.Fatal(err)
	}
	store.newSession = false
	for range anonymousMaxMessages {
		if _, _, err := store.SaveUserAndPlaceholder(ctx, TurnWrite{Content: "其他问题"}); err != nil {
			t.Fatal(err)
		}
	}
	check := func(want string) {
		t.Helper()
		got, err := svc.AnonSourceStatus(ctx, device, sid)
		if err != nil || got != want {
			t.Fatalf("期望 %s，实际 %s: %v", want, got, err)
		}
	}
	check("valid")
	knowledge.versionErr = errors.New("访问失败")
	check("unavailable")
	knowledge.versionErr = nil
	knowledge.current["8"] = 2
	check("expired")
	_, err := svc.AnonSourceStatus(ctx, "another-device", sid)
	assertAppError(t, err, 409, "CHAT_SESSION_EXPIRED")
	if err := svc.PurgeAnonSession(ctx, device, sid); err != nil {
		t.Fatal(err)
	}
	if err := store.FinalizeAssistant(ctx, uuid.New(), uuid.New(), "本地固定提示", constants.ResultRejected, "", nil); err != nil {
		t.Fatal(err)
	}
	_, err = store.Sources(ctx)
	assertAppError(t, err, 409, "CHAT_SESSION_EXPIRED")
}

func TestHistorySourceChangesDuringGeneration(t *testing.T) {
	for _, tc := range []struct {
		code      string
		status    int
		lookupErr error
	}{
		{"CHAT_SOURCES_EXPIRED", 409, nil},
		{"CHAT_SOURCES_UNAVAILABLE", 503, errors.New("offline")},
	} {
		t.Run(tc.code, func(t *testing.T) {
			dept, id := int64(1), uuid.New()
			conv := &mockConversationPort{conv: &entity.Conversation{ID: id, PatientID: 100, LockedDeptID: &dept}}
			msg := &mockMessagePort{messages: []*entity.Message{
				{Role: "user", Content: "窗口时间"},
				{Role: "assistant", ResultCode: constants.ResultAnswered, ReferencedChunks: []entity.Reference{{ArticleID: "1", ArticleVersion: 1}}},
			}}
			k := &mockKnowledgeSearcher{current: map[string]int{"1": 1, "2": 1}, chunks: []rag.Chunk{{ArticleID: "2", ArticleVersion: 1, Content: "本轮资料"}}}
			streamer := &mockStreamer{ready: true, tokens: []string{"本轮草稿[资料1]"}, onStream: func() {
				k.current["1"] = 2
				k.versionErr = tc.lookupErr
			}}
			svc := newTestChatSendService(t, streamer, k, conv, msg, &mockCrisisPort{})
			in := newStreamInput("周一呢")
			in.ConversationID = &id
			out := &mockSSEWriter{}
			assertAppError(t, svc.Stream(t.Context(), in, out), tc.status, tc.code)
			last := lastAssistant(t, msg)
			if out.hasEvent(EventReferences) || out.hasEvent(EventAnswer) || strings.Contains(last.Content, "本轮草稿") ||
				len(last.ReferencedChunks) > 0 || last.ResultCode != constants.ResultRejected {
				t.Fatal("生成期间历史依据失效或核验失败，不得下发或保存草稿")
			}
		})
	}
}

func TestRedraftOnceBeforePublication(t *testing.T) {
	const cited = "原稿不应展示。[资料1]"
	const corrected = "周一开放。[资料1]"
	for _, tc := range []struct {
		name, first, second string
		initial, revised    rag.OutputReview
		attempts            int
		wantAnswer          bool
	}{
		{"unsupported", cited, corrected, rag.OutputReview{BoundaryOK: true}, allowReview(), 2, true},
		{"scope", cited, corrected, rag.OutputReview{BoundaryOK: true, Reason: "SCOPE|不要复用审核原话"}, allowReview(), 2, true},
		{"conflict", cited, corrected, rag.OutputReview{BoundaryOK: true, Reason: "CONFLICT|相同条件下有矛盾"}, allowReview(), 1, false},
		{"invalid reference", "旧稿[资料9]", corrected, allowReview(), allowReview(), 2, true},
		{"still unsupported", cited, corrected, rag.OutputReview{BoundaryOK: true}, rag.OutputReview{BoundaryOK: true}, 2, false},
		{"unsafe retry", cited, "建议立即停药。[资料1]", rag.OutputReview{BoundaryOK: true}, allowReview(), 2, false},
		{"boundary", cited, corrected, rag.OutputReview{EvidenceSupported: true}, allowReview(), 1, false},
		{"blocked", "建议立即停药。[资料1]", corrected, allowReview(), allowReview(), 1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := &mockMessagePort{}
			k := &mockKnowledgeSearcher{chunks: []rag.Chunk{{ArticleVersion: 1, ArticleID: "11", Content: "周一开放。"}}}
			model := &mockStreamer{ready: true}
			checker := &mockOutputReviewer{}
			n := 0
			model.onStream = func() {
				n++
				if n == 1 {
					model.tokens = []string{tc.first}
					checker.review = tc.initial
				} else {
					model.tokens = []string{tc.second}
					checker.review = tc.revised
				}
			}
			svc := newTestChatSendServiceWithAssessor(t, &mockAssessor{}, checker, model, k, &mockConversationPort{}, m, &mockCrisisPort{})
			out := &mockSSEWriter{}
			if err := svc.Stream(t.Context(), newStreamInput("几点开放"), out); err != nil {
				t.Fatal(err)
			}
			if n != tc.attempts || (out.resultPayload(t).ResultCode == constants.ResultAnswered) != tc.wantAnswer {
				t.Fatalf("attempts=%d result=%+v", n, out.resultPayload(t))
			}
			if tc.wantAnswer && (checker.answer != corrected || out.answerText() != corrected || !strings.Contains(model.lastReq.SystemPrompt, retryInstruction)) {
				t.Fatalf("missing fresh review or correction: %v", out.answerText())
			}
			if tc.name == "scope" && (!strings.Contains(model.lastReq.SystemPrompt, corrections["scope"]) ||
				strings.Contains(model.lastReq.SystemPrompt, "不要复用审核原话")) {
				t.Fatal("审核原话被复用或未选用对应的纠错要求")
			}
			if strings.Contains(fmt.Sprint(out.events, lastAssistant(t, m), model.lastReq), tc.first) {
				t.Fatal("rejected draft was reused or exposed")
			}
		})
	}
}

func allowReview() rag.OutputReview {
	return rag.OutputReview{BoundaryOK: true, EvidenceSupported: true}
}

func TestUnknownRecoveryCannotSelectProcedureForNewTopic(t *testing.T) {
	for _, relation := range []string{"new", "switch"} {
		a := &mockAssessor{assessment: rag.Assessment{Intent: rag.IntentPatientEducation, ContextSufficient: true, RecommendedAction: rag.ActionRetrieve,
			Relation: relation, Task: "postop_stage_unknown", ResolvedQuestion: "术后有哪些注意事项", StandaloneQuery: "术后恢复"}}
		out := &mockSSEWriter{}
		k := &mockKnowledgeSearcher{}
		svc := newTestChatSendServiceWithAssessor(t, a, nil, &mockStreamer{ready: true}, k, &mockConversationPort{}, &mockMessagePort{}, &mockCrisisPort{})
		svc.clarificationEnabled = true
		if err := svc.Stream(t.Context(), newStreamInput("术后恢复有什么要留意的？"), out); err != nil {
			t.Fatal(err)
		}
		if k.lastQuery != "" || out.resultPayload(t).ResultCode != constants.ResultClarify || !strings.Contains(out.answerText(), "手术") {
			t.Errorf("ambiguous %s reached retrieval: %s", relation, k.lastQuery)
		}
	}
}

func TestClarifiedPostOpFocusAcrossStages(t *testing.T) {
	const question = "肺部手术"
	for _, tc := range []struct {
		name, source, answer string
		accepted             bool
	}{
		{"scope retained", "术后出院材料请妥善保管。", "术后出院材料请妥善保管。[资料1]", true},
		{"off topic", "术后出院材料请妥善保管。", "一般资料请妥善保管。[资料1]", false},
		{"evidence lacks stage", "一般资料请妥善保管。", "术后出院材料请妥善保管。[资料1]", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dept, id := int64(1), uuid.New()
			conv := &mockConversationPort{conv: &entity.Conversation{ID: id, PatientID: 100, LockedDeptID: &dept}}
			msg := &mockMessagePort{messages: []*entity.Message{
				{Role: constants.MessageRoleUser, Content: "术后要注意什么"},
				{Role: constants.MessageRoleAssistant, Content: "请问做的是什么手术？", ResultCode: constants.ResultClarify, SafetyChecked: true},
			}}
			k := &mockKnowledgeSearcher{chunks: []rag.Chunk{{ArticleID: "1", ArticleVersion: 1, Content: tc.source}}}
			model := &mockStreamer{ready: true, tokens: []string{tc.answer}}
			reviewer := &mockOutputReviewer{review: allowReview()}
			a := &mockAssessor{assessment: rag.Assessment{Intent: rag.IntentPatientEducation, RelatedTurns: []int{1},
				Relation: "supplement", Task: "postop_stage_unknown", ClarificationQuestion: "stage", RecommendedAction: rag.ActionClarify,
				ResolvedQuestion: "肺部手术后怎么办", StandaloneQuery: "肺部手术后注意事项"}}
			svc := newTestChatSendServiceWithAssessor(t, a, reviewer, model, k, conv, msg, &mockCrisisPort{})
			svc.clarificationEnabled = true
			in := newStreamInput(question)
			in.ConversationID = &id
			out := &mockSSEWriter{}
			if err := svc.Stream(t.Context(), in, out); err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(k.lastQuery, "术后") || model.lastReq.UserMessage != question ||
				model.lastReq.AnswerFocus != postOpFocus || !strings.Contains(reviewer.question, postOpFocus) ||
				!strings.Contains(fmt.Sprint(model.lastReq.History), "请问做的是什么手术？") || model.lastReq.ResolvedQuestion != a.assessment.ResolvedQuestion ||
				strings.Contains(model.lastReq.SystemPrompt, question) {
				t.Fatal("多轮限定未传递或患者内容进入系统提示")
			}
			answered := out.resultPayload(t).ResultCode == constants.ResultAnswered
			if answered != tc.accepted || !answered && strings.Contains(out.answerText(), tc.answer) {
				t.Fatalf("wrong answer status or draft leaked: %s", out.answerText())
			}
		})
	}
}

func TestEvidenceCorrectionIsBounded(t *testing.T) {
	for label, want := range map[string]string{
		"CITE|不匹配": "citation", "TOPIC|未承接": "off_topic", "SCOPE|条件不符": "scope",
		"FACT|数值错误": "evidence", "BOUNDARY|受限": "boundary", "CONFLICT|冲突": "conflict",
		"任意审核说明": "evidence",
	} {
		if got := evidenceFailure(label); got != want {
			t.Errorf("got %s want %s", got, want)
		}
	}
}

func TestShortPreparationExcludesLongPlansAndSchedules(t *testing.T) {
	focus := taskFocus["day_before_surgery"]
	for _, draft := range []string{"请提前四周开始准备。", "术晨六点服药。", "22:00禁食。", "术前晚停药。", "２２：００禁食。"} {
		if !incompatiblePreparation(focus, draft) || incompatiblePreparation(continuationFocus, draft) {
			t.Errorf("术前准备限定处理错误 %s", draft)
		}
	}
	for _, text := range []string{"请核对个人物品。", "用药问题请向医护团队核对。", "按要求携带药品清单。"} {
		if incompatiblePreparation(focus, text) {
			t.Fatalf("不应拦截一般准备信息 %s", text)
		}
	}
}

func TestDischargeDraftStillReviewsAllSources(t *testing.T) {
	const query = "肺部手术要注意什么"
	chunks := []rag.Chunk{
		{ArticleID: "1", ArticleVersion: 1, ArticleTitle: "【肺部手术术后出院宣教】", Content: "出院后请保留出院记录。"},
		{ArticleID: "2", ArticleVersion: 1, ArticleTitle: "手术早期护理", Content: "早期注意事项。"},
	}
	checker := &mockOutputReviewer{review: rag.OutputReview{BoundaryOK: true, Reason: "CONFLICT|同一阶段冲突"}}
	svc := newTestChatSendServiceWithAssessor(t, &mockAssessor{}, checker, &mockStreamer{ready: true},
		&mockKnowledgeSearcher{}, &mockConversationPort{}, &mockMessagePort{}, &mockCrisisPort{})
	_, _, failure, err := svc.checkDraft(t.Context(), "外科", query, rag.Assessment{Task: "postop_stage_unknown"}, nil, chunks, "出院后保留出院记录。[资料1]")
	if err != nil || failure != "conflict" || len(checker.evidence) != 2 {
		t.Fatalf("完整候选须参与独立冲突复核: %s %v", failure, err)
	}
	checker.called = false
	_, _, failure, err = svc.checkDraft(t.Context(), "外科", query, rag.Assessment{Task: "postop_stage_unknown"}, nil, chunks, "术后请保留记录。[资料3]")
	if err != nil || failure != "citation" || checker.called {
		t.Fatal("不得引用生成阶段未提供的资料编号")
	}
}

func TestProcedureOrderDespitePositiveReview(t *testing.T) {
	const question = "呼吸训练器怎么用？请说简单点。"
	const source = "持续深吸气，并保持黄球在best标识位置，移开咬口，平静呼气。"
	const reversed = "持续深吸气，移开咬口，平静呼气；保持黄球在 BEST 标识位置 [资料1]。"
	checker := &mockOutputReviewer{review: allowReview()}
	svc := newTestChatSendServiceWithAssessor(t, &mockAssessor{}, checker, &mockStreamer{ready: true},
		&mockKnowledgeSearcher{}, &mockConversationPort{}, &mockMessagePort{}, &mockCrisisPort{})
	chunks := []rag.Chunk{{ArticleID: "1", ArticleVersion: 1, Content: source}}
	for _, tc := range []struct{ draft, issue string }{
		{reversed, "step_order"}, {source + "[资料1]", ""},
	} {
		final, _, issue, err := svc.checkDraft(t.Context(), "外科", question, rag.Assessment{Task: "procedure"}, nil, chunks, tc.draft)
		if err != nil || issue != tc.issue || (final == "") != (issue != "") || !checker.called {
			t.Fatalf("步骤顺序判断有误 %q %v", issue, err)
		}
	}
	if corrections["step_order"] == "" {
		t.Fatal("操作错序应允许按原文重新生成一次")
	}
}

func TestProcedureOrderRequiresUnambiguousPhrases(t *testing.T) {
	const swapped = "检查连接状态，放好操作工具。"
	for _, tc := range []struct {
		focus, source string
		reversed      bool
	}{
		{continuationFocus + procedureFocus, "放好操作工具，检查连接状态。", true},
		{procedureFocus, "放好操作工具。检查连接状态。", false},
		{procedureFocus, "放好操作工具，检查连接状态，放好操作工具。", false},
		{continuationFocus, "放好操作工具，检查连接状态。", false},
	} {
		if reversedProcedure(tc.focus, swapped, []entity.Reference{{Content: tc.source}}) != tc.reversed {
			t.Errorf("操作顺序判断不符合预期 %s", tc.source)
		}
	}
}

func TestAnswerCoverageAndRetryBudget(t *testing.T) {
	for _, tc := range []struct {
		raw    string
		calls  int
		reason string
	}{
		{`{"coverage":"missing_context","answer":""}`, 2, constants.RejectReasonNoKnowledge},
		{`{"coverage":"none","answer":""}`, 1, constants.RejectReasonNoKnowledge},
		{`{"coverage":"conflict","answer":""}`, 1, constants.RejectReasonReviewRejected},
		{`{"coverage":"full","answer":"未审核","answer":"矛盾"}`, 1, constants.RejectReasonReviewUnavailable},
		{`{"coverage":"none","answer":"未审核"}`, 1, constants.RejectReasonReviewUnavailable},
		{`{"answer":"未审核"}`, 1, constants.RejectReasonReviewUnavailable},
		{`{"coverage":"partial","answer":"周一开放[资料1]。未说明具体时间。"}`, 1, ""},
	} {
		calls := 0
		model := &mockStreamer{ready: true, rawDraft: tc.raw, onStream: func() { calls++ }}
		k := &mockKnowledgeSearcher{chunks: []rag.Chunk{{ArticleID: "1", Content: "周一开放。", ArticleVersion: 1}}}
		reviewer := &mockOutputReviewer{review: allowReview()}
		svc := newTestChatSendServiceWithAssessor(t, &mockAssessor{}, reviewer, model, k, &mockConversationPort{}, &mockMessagePort{}, &mockCrisisPort{})
		out := &mockSSEWriter{}
		if err := svc.Stream(t.Context(), newStreamInput("哪天开放，几点？"), out); err != nil {
			t.Fatal(err)
		}
		if calls != tc.calls || out.resultPayload(t).RejectReason != tc.reason || reviewer.called != (tc.reason == "") || strings.Contains(out.answerText(), "未审核") {
			t.Fatalf("bad coverage %s %d %+v", tc.raw, calls, out.resultPayload(t))
		}
	}
}

func TestConversationSelectionAndOrder(t *testing.T) {
	h := []*entity.Message{
		{Role: "user", Content: "上一问"}, {Role: "assistant", Content: "未核验", ResultCode: constants.ResultAnswered},
		{Role: "user", Content: "训练器"}, {Role: "assistant", Content: "失败草稿", SafetyChecked: true, ResultCode: constants.ResultRejected},
	}
	got := visibleHistory(h)
	if len(got) != 3 || got[1].Content != "训练器" || got[2].Content != "该轮未作答" {
		t.Fatalf("bad history %+v", got)
	}
	chunks := groupChunksByArticle([]rag.Chunk{
		{ArticleID: "1", Index: 4, Content: "第四段", SourceIDs: []int64{4}},
		{ArticleID: "2", Index: 1, Content: "其他文章"},
		{ArticleID: "1", Index: 1, Content: "第一段", SourceIDs: []int64{1}},
		{ArticleID: "1", Index: 2, Content: "第二段", SourceIDs: []int64{2}},
	})
	if len(chunks) != 2 || chunks[0].Content != "第一段\n第二段\n【原文不连续】\n第四段" || !slices.Equal(chunks[0].SourceIDs, []int64{1, 2, 4}) {
		t.Fatalf("bad order %+v", chunks)
	}
}

func TestExpiredCrisisNoticeWithoutChat(t *testing.T) {
	dept, id := int64(1), uuid.New()
	conv := &mockConversationPort{conv: &entity.Conversation{ID: id, PatientID: 100, LockedDeptID: &dept}}
	msg := &mockMessagePort{messages: []*entity.Message{{Role: "assistant", ResultCode: constants.ResultAnswered, ReferencedChunks: []entity.Reference{{ArticleID: "1", ArticleVersion: 1}}}}}
	crisis := &mockCrisisPort{}
	svc := newTestChatSendService(t, &mockStreamer{}, &mockKnowledgeSearcher{current: map[string]int{}}, conv, msg, crisis)
	in := newStreamInput("我想自杀")
	in.ConversationID = &id
	out := &mockSSEWriter{}
	assertAppError(t, svc.Stream(t.Context(), in, out), 409, "CHAT_SOURCES_EXPIRED")
	if !out.hasEvent(EventCrisis) || len(msg.messages) != 1 || len(crisis.created) != 1 || crisis.created[0].MessageID != nil {
		t.Fatal("失效会话必须提供危机指引并独立记录事件，不能写入聊天")
	}
}

func TestTopicSwitchDropsHistoryAfterAssessment(t *testing.T) {
	dept, id := int64(1), uuid.New()
	conv := &mockConversationPort{conv: &entity.Conversation{ID: id, PatientID: 100, LockedDeptID: &dept}}
	msg := &mockMessagePort{messages: []*entity.Message{{Role: "user", Content: "父亲做了手术"}}}
	a := &mockAssessor{assessment: rag.Assessment{Relation: "switch", Intent: rag.IntentPatientEducation, ContextSufficient: true, ResolvedQuestion: "本人查询开放时间", StandaloneQuery: "服务窗口何时开放"}}
	model := &mockStreamer{ready: true, tokens: []string{"周一开放[资料1]"}}
	reviewer := &mockOutputReviewer{review: allowReview()}
	k := &mockKnowledgeSearcher{chunks: []rag.Chunk{{ArticleID: "1", ArticleVersion: 1, Content: "周一开放"}}}
	svc := newTestChatSendServiceWithAssessor(t, a, reviewer, model, k, conv, msg, &mockCrisisPort{})
	in := newStreamInput("换个话题，我想了解服务窗口开放时间")
	in.ConversationID = &id
	if err := svc.Stream(t.Context(), in, &mockSSEWriter{}); err != nil {
		t.Fatal(err)
	}
	if len(a.lastHistory) != 1 || len(model.lastReq.History) != 0 || strings.Contains(reviewer.question, "父亲") || !strings.Contains(reviewer.question, a.assessment.ResolvedQuestion) || k.lastQuery != a.assessment.StandaloneQuery {
		t.Fatal("跨主题污染或理解不一致")
	}
}
