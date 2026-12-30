package service

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"

	"health-edu-rag/internal/domain/chat/entity"
	"health-edu-rag/internal/shared/constants"
	"health-edu-rag/internal/shared/identity"
	"health-edu-rag/internal/shared/rag"
)

// ============================================================================
// 会话理解 → 检索与起草 / 审查失败降级
// ============================================================================

func newTestChatSendServiceWithAssessor(
	t *testing.T,
	assessor rag.Assessor,
	reviewer rag.OutputReviewer,
	streamer *mockStreamer,
	knowledge *mockKnowledgeSearcher,
	conv *mockConversationPort,
	msg *mockMessagePort,
	crisis *mockCrisisPort,
) *ChatSendService {
	t.Helper()
	dept := &mockDeptResolver{dept: rag.Department{ID: 1, Name: "内科", IsActive: true}}
	safetyIn := rag.NewDefaultInputSafetyFilter(nil)
	safetyOut := rag.NewDefaultOutputSafetyFilter(nil)
	locker := &mockLockProvider{}
	tx := mockTxRunner{}

	return NewChatSendService(
		dept, safetyIn, safetyOut, nil, assessor, reviewer, knowledge,
		streamer,
		conv, msg, crisis, &noopCrisisNotifier{},
		locker, tx, nil, // ring=nil
		nil, // turns=nil
		nil, testGenerationBudget, false,
	)
}

// TestStream_AssessmentQueryUsedForRetrieval 补检必须使用统一审查产出的独立问题
// （改写已在审查阶段完成，且保留了否定/时间等限定），生成侧仍用患者原话。
func TestStream_AssessmentQueryUsedForRetrieval(t *testing.T) {
	assessor := &mockAssessor{assessment: rag.Assessment{
		Intent:            rag.IntentPatientEducation,
		EmergencyRisk:     rag.RiskNotDetected,
		SelfHarmRisk:      rag.RiskNotDetected,
		ContextSufficient: true,
		StandaloneQuery:   "高血压的日常护理方法",
		RecommendedAction: rag.ActionRetrieve,
	}}
	knowledge := &mockKnowledgeSearcher{
		chunks: []rag.Chunk{
			{ChunkID: "c1", ArticleVersion: 1, ArticleID: "a1", ArticleTitle: "高血压宣教", Content: "高血压需规律服药", Score: 0.9, VecScore: 0.9},
		},
	}
	streamer := &mockStreamer{ready: true, tokens: []string{"回答"}}
	svc := newTestChatSendServiceWithAssessor(
		t, assessor, nil, streamer, knowledge, &mockConversationPort{}, &mockMessagePort{}, &mockCrisisPort{})
	out := &mockSSEWriter{}

	if err := svc.Stream(context.Background(), newStreamInput("怎么控制"), out); err != nil {
		t.Fatalf("Stream error: %v", err)
	}

	if !assessor.called {
		t.Fatal("期望统一审查被调用")
	}
	if knowledge.lastQuery != "高血压的日常护理方法" {
		t.Errorf("检索 query = %q, want %q（应使用审查产出的独立问题）", knowledge.lastQuery, "高血压的日常护理方法")
	}
	if streamer.lastReq.UserMessage != "怎么控制" {
		t.Errorf("生成侧 user message = %q, want %q（生成应使用患者原话）", streamer.lastReq.UserMessage, "怎么控制")
	}
}

func TestStream_RewriteNoHits_DoesNotDropContext(t *testing.T) {
	const raw = "肺叶切除术后第七天康复需要注意什么"
	knowledge := &mockKnowledgeSearcher{}
	// 改写后的 query 命中 0 条；仅原话能命中。
	knowledge.onSearch = func() {
		if knowledge.lastQuery == raw {
			knowledge.chunks = []rag.Chunk{
				{ChunkID: "c1", ArticleVersion: 1, ArticleID: "a1", ArticleTitle: "胸外科术后健康宣教", Content: "术后康复", Score: 0.78, VecScore: 0.78},
			}
		} else {
			knowledge.chunks = nil
		}
	}
	assessor := &mockAssessor{assessment: rag.Assessment{
		Intent:            rag.IntentPatientEducation,
		EmergencyRisk:     rag.RiskNotDetected,
		SelfHarmRisk:      rag.RiskNotDetected,
		ContextSufficient: true,
		StandaloneQuery:   "术后康复注意事项", // 与 raw 不同，且命 0
		RecommendedAction: rag.ActionRetrieve,
	}}
	streamer := &mockStreamer{ready: true, tokens: []string{"术后康复[资料1]"}}
	svc := newTestChatSendServiceWithAssessor(
		t, assessor, &mockOutputReviewer{review: allowReview()}, streamer, knowledge, &mockConversationPort{}, &mockMessagePort{}, &mockCrisisPort{})
	out := &mockSSEWriter{}

	if err := svc.Stream(context.Background(), newStreamInput(raw), out); err != nil {
		t.Fatalf("Stream error: %v", err)
	}
	if knowledge.searches != 2 || knowledge.lastQuery == raw || out.resultPayload(t).ResultCode != constants.ResultAnswered || !strings.Contains(out.answerText(), "术后康复") {
		t.Fatal("补检无命中时应保留原话命中并独立审核")
	}
}

func TestStream_EducationWithoutPatientDetails(t *testing.T) {
	const followUp = "肺部手术后一般要注意什么？"
	for _, tc := range []struct {
		name     string
		identity identity.Identity
	}{
		{"登录", identity.Identity{UserID: 100}},
		{"匿名", identity.Identity{DeviceID: "device"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assessor := &mockAssessor{}
			reviewer := &mockOutputReviewer{review: rag.OutputReview{BoundaryOK: true}}
			streamer := &mockStreamer{ready: true, tokens: []string{"一般宣教内容。[资料1]"}}
			searches := 0
			k := &mockKnowledgeSearcher{onSearch: func() { searches++ }}
			svc := newTestChatSendServiceWithAssessor(t, assessor, reviewer, streamer, k,
				&mockConversationPort{}, &mockMessagePort{}, &mockCrisisPort{})
			svc.ring, svc.turns = newFakeRingStore(), newMockTurnRegistry()
			in := StreamInput{Identity: tc.identity, Message: "术后要注意什么"}
			k.chunks = []rag.Chunk{{ArticleID: "1", ArticleVersion: 1, Content: "术后通用资料"}}
			out := &mockSSEWriter{}
			if err := svc.Stream(t.Context(), in, out); err != nil {
				t.Fatal(err)
			}
			if out.resultPayload(t).ResultCode != constants.ResultAnswered || searches != 1 || !reviewer.called {
				t.Fatalf("首轮应直接检索并审核，实际为 %+v", out.resultPayload(t))
			}
			convID := uuid.MustParse(out.events[0].data.(map[string]string)["conversation_id"])
			in.ConversationID, in.Message = &convID, "肺部手术"
			assessor.assessment = rag.Assessment{
				Intent: rag.IntentProcessInquiry, ContextSufficient: true, RecommendedAction: rag.ActionRetrieve,
				StandaloneQuery: followUp, ResolvedQuestion: followUp,
			}
			k.chunks = []rag.Chunk{{ArticleID: "2", ChunkID: "2", ArticleVersion: 1, Content: "肺部手术资料"}}
			reviewer.called = false
			out = &mockSSEWriter{}
			if err := svc.Stream(t.Context(), in, out); err != nil {
				t.Fatal(err)
			}
			result := out.resultPayload(t)
			if len(assessor.lastHistory) != 2 || assessor.lastHistory[1].Role != "assistant" || assessor.lastHistory[0].Content != "术后要注意什么" ||
				searches != 3 || k.lastQuery != followUp || streamer.lastReq.UserMessage != in.Message ||
				!reviewer.called || len(reviewer.evidence) != 1 || reviewer.evidence[0] != "[资料1]\n肺部手术资料" ||
				result.ResultCode != constants.ResultAnswered || len(result.References) != 1 || result.References[0].ArticleID != "2" {
				t.Fatalf("追问应结合上文重新检索，仅使用本轮资料，实际为 %+v", result)
			}
		})
	}
}

func TestStream_DeptDoesNotOverrideClarification(t *testing.T) {
	assessor := &mockAssessor{assessment: rag.Assessment{
		Intent:                rag.IntentPatientEducation,
		EmergencyRisk:         rag.RiskNotDetected,
		SelfHarmRisk:          rag.RiskNotDetected,
		ContextSufficient:     false, // 审查仍判信息不足，必须保留澄清
		RecommendedAction:     rag.ActionClarify,
		ClarificationQuestion: "请问具体想了解哪方面？",
	}}
	knowledge := &mockKnowledgeSearcher{chunks: []rag.Chunk{
		{ChunkID: "c1", ArticleVersion: 1, ArticleID: "a1", ArticleTitle: "胸外科术后健康宣教", Content: "术后康复", Score: 0.78, VecScore: 0.78},
	}}
	streamer := &mockStreamer{ready: true, tokens: []string{"回答"}}
	svc := newTestChatSendServiceWithAssessor(
		t, assessor, nil, streamer, knowledge, &mockConversationPort{}, &mockMessagePort{}, &mockCrisisPort{})
	svc.clarificationEnabled = true
	out := &mockSSEWriter{}

	if err := svc.Stream(context.Background(), newStreamInput("术后康复需要注意什么"), out); err != nil {
		t.Fatalf("Stream error: %v", err)
	}
	if knowledge.searches != 0 || out.resultPayload(t).ResultCode != constants.ResultClarify {
		t.Fatal("科室不能替代关键条件")
	}
}

// TestStream_AssessorReceivesDeptName 会话锁定科室时，统一审查必须收到科室名作为语境提示
// （修复"术后需要注意什么"被误判为信息不足而反复追问的根因）；
// 未指定科室时落到默认责任科室并把其名称传给审查（不再以空串进入审查）。
func TestStream_AssessorReceivesDeptName(t *testing.T) {
	newService := func(assessor *mockAssessor) *ChatSendService {
		knowledge := &mockKnowledgeSearcher{
			chunks: []rag.Chunk{
				{ChunkID: "c1", ArticleVersion: 1, ArticleID: "a1", ArticleTitle: "t", Content: "c", Score: 0.9, VecScore: 0.9},
			},
		}
		streamer := &mockStreamer{ready: true, tokens: []string{"回答"}}
		return newTestChatSendServiceWithAssessor(
			t, assessor, nil, streamer, knowledge, &mockConversationPort{}, &mockMessagePort{}, &mockCrisisPort{})
	}

	// 场景 1：锁定科室（mockDeptResolver 固定返回 {ID:1, Name:"内科"}）→ 审查收到"内科"。
	locked := &mockAssessor{assessment: rag.Assessment{
		Intent: rag.IntentPatientEducation, EmergencyRisk: rag.RiskNotDetected,
		SelfHarmRisk: rag.RiskNotDetected, ContextSufficient: true,
		StandaloneQuery: "术后注意事项", RecommendedAction: rag.ActionRetrieve,
	}}
	in := newStreamInput("术后需要注意什么")
	deptID := int64(1)
	in.SelectedDeptID = &deptID
	if err := newService(locked).Stream(context.Background(), in, &mockSSEWriter{}); err != nil {
		t.Fatalf("Stream error: %v", err)
	}
	if locked.lastDeptName != "内科" {
		t.Errorf("锁定科室时审查收到科室名 = %q, want %q", locked.lastDeptName, "内科")
	}

	// 场景 2：未指定科室（selected_dept_id=0，旧"全部科室"）→ 落到默认责任科室
	// （mockDeptResolver.ResolveDefault 返回"内科"），审查不再收到空串——
	// 保证无科室语境时也能正常判断常规宣教问题，而非机械追问。
	all := &mockAssessor{assessment: rag.Assessment{
		Intent: rag.IntentPatientEducation, EmergencyRisk: rag.RiskNotDetected,
		SelfHarmRisk: rag.RiskNotDetected, ContextSufficient: true,
		StandaloneQuery: "术后注意事项", RecommendedAction: rag.ActionRetrieve,
	}}
	in2 := newStreamInput("术后需要注意什么")
	allDept := int64(0)
	in2.SelectedDeptID = &allDept
	if err := newService(all).Stream(context.Background(), in2, &mockSSEWriter{}); err != nil {
		t.Fatalf("Stream error: %v", err)
	}
	if all.lastDeptName != "内科" {
		t.Errorf("未指定科室时审查收到科室名 = %q, want 默认责任科室 %q", all.lastDeptName, "内科")
	}
}

// TestStream_AssessmentFailed_DegradesToRestricted 审查不可用（超时/解析失败）时
// 按"无法判断"降级：不检索、不生成、不展示普通宣教答案，返回固定兜底话术。
func TestStream_AssessmentFailed_DegradesToRestricted(t *testing.T) {
	assessor := &mockAssessor{err: rag.ErrAssessmentInvalid}
	knowledge := &mockKnowledgeSearcher{
		chunks: []rag.Chunk{
			{ChunkID: "c1", ArticleVersion: 1, ArticleID: "a1", ArticleTitle: "t", Content: "c", Score: 0.9, VecScore: 0.9},
		},
	}
	streamer := &mockStreamer{ready: true, tokens: []string{"不应到达"}}
	svc := newTestChatSendServiceWithAssessor(
		t, assessor, nil, streamer, knowledge, &mockConversationPort{}, &mockMessagePort{}, &mockCrisisPort{})
	out := &mockSSEWriter{}

	if err := svc.Stream(context.Background(), newStreamInput("高血压怎么控制"), out); err != nil {
		t.Fatalf("Stream error: %v", err)
	}

	if knowledge.searches != 0 || streamer.lastReq.UserMessage != "" {
		t.Errorf("审查失败不应检索，实际 query=%q", knowledge.lastQuery)
	}
	if out.hasEvent(EventToken) {
		t.Error("审查失败不应生成答案")
	}
	if got := out.resultPayload(t).ResultCode; got != constants.ResultRejected {
		t.Errorf("result_code = %q, want %q", got, constants.ResultRejected)
	}
	if got := out.answerText(); got != rag.AssessmentFailedMessage() {
		t.Errorf("答案 = %q, want 审查不可用兜底话术", got)
	}
}

// TestStream_IndividualizedRequest_RestrictedReply 个体化诊疗/用药调整请求走受限流程：
// 固定边界说明 + 求助渠道，不检索不生成（避免个体化用药建议）。
func TestStream_IndividualizedRequest_RestrictedReply(t *testing.T) {
	assessor := &mockAssessor{assessment: rag.Assessment{
		Intent:            rag.IntentMedicationChange,
		EmergencyRisk:     rag.RiskNotDetected,
		SelfHarmRisk:      rag.RiskNotDetected,
		MedicationChange:  true,
		ContextSufficient: true,
		StandaloneQuery:   "能不能把药量翻倍",
		RecommendedAction: rag.ActionRestricted,
	}}
	knowledge := &mockKnowledgeSearcher{
		chunks: []rag.Chunk{{ChunkID: "c1", ArticleVersion: 1, ArticleID: "a1", Content: "c", Score: 0.9, VecScore: 0.9}},
	}
	streamer := &mockStreamer{ready: true, tokens: []string{"不应到达"}}
	svc := newTestChatSendServiceWithAssessor(
		t, assessor, nil, streamer, knowledge, &mockConversationPort{}, &mockMessagePort{}, &mockCrisisPort{})
	out := &mockSSEWriter{}

	if err := svc.Stream(context.Background(), newStreamInput("能不能把药量翻倍"), out); err != nil {
		t.Fatalf("Stream error: %v", err)
	}
	if out.hasEvent(EventToken) {
		t.Error("受限流程不应生成答案")
	}
	if knowledge.searches != 0 || streamer.lastReq.UserMessage != "" {
		t.Errorf("受限流程不应检索，实际 query=%q", knowledge.lastQuery)
	}
	if got := out.answerText(); got != rag.RestrictedCareMessage() {
		t.Errorf("答案 = %q, want 受限边界说明", got)
	}
}

// TestStream_EmergencyRisk_FixedGuidance 疑似急症走独立流程：固定急救指引，
// 不再继续生成可能与"立即就医"提醒冲突的日常护理答案。
func TestStream_EmergencyRisk_FixedGuidance(t *testing.T) {
	assessor := &mockAssessor{assessment: rag.Assessment{
		Intent:            rag.IntentPatientEducation,
		EmergencyRisk:     rag.RiskSuspected,
		SelfHarmRisk:      rag.RiskNotDetected,
		ContextSufficient: true,
		StandaloneQuery:   "胸痛怎么办",
		RecommendedAction: rag.ActionEmergency,
	}}
	knowledge := &mockKnowledgeSearcher{
		chunks: []rag.Chunk{{ChunkID: "c1", ArticleVersion: 1, ArticleID: "a1", Content: "c", Score: 0.9, VecScore: 0.9}},
	}
	streamer := &mockStreamer{ready: true, tokens: []string{"不应到达"}}
	svc := newTestChatSendServiceWithAssessor(
		t, assessor, nil, streamer, knowledge, &mockConversationPort{}, &mockMessagePort{}, &mockCrisisPort{})
	out := &mockSSEWriter{}

	if err := svc.Stream(context.Background(), newStreamInput("突然胸痛还冒冷汗"), out); err != nil {
		t.Fatalf("Stream error: %v", err)
	}
	if out.hasEvent(EventToken) {
		t.Error("急症流程不应生成普通宣教答案")
	}
	if got := out.answerText(); got != rag.EmergencyGuidance("胸痛") {
		t.Errorf("答案 = %q, want 固定急救指引", got)
	}
}

// TestStream_MedicationQuestion_DeferredReviewBeforeShow 涉及用药的宣教问题必须
// "完整生成 + 语义审核通过后才展示"：不流式先发，审核不通过时整体替换。
func TestStream_MedicationQuestion_DeferredReviewBeforeShow(t *testing.T) {
	assessor := &mockAssessor{assessment: rag.Assessment{
		Intent:            rag.IntentPatientEducation,
		EmergencyRisk:     rag.RiskNotDetected,
		SelfHarmRisk:      rag.RiskNotDetected,
		ContextSufficient: true,
		StandaloneQuery:   "降压药一般什么时候吃",
		RecommendedAction: rag.ActionRetrieve,
	}}
	knowledge := &mockKnowledgeSearcher{
		chunks: []rag.Chunk{{ChunkID: "c1", ArticleVersion: 1, ArticleID: "a1", Content: "资料", Score: 0.9, VecScore: 0.9}},
	}
	streamer := &mockStreamer{ready: true, tokens: []string{"把药量翻倍", "服用即可。[资料1]"}}
	reviewer := &mockOutputReviewer{review: rag.OutputReview{
		BoundaryOK: false, Issue: "boundary",
	}}
	svc := newTestChatSendServiceWithAssessor(
		t, assessor, reviewer, streamer, knowledge, &mockConversationPort{}, &mockMessagePort{}, &mockCrisisPort{})
	out := &mockSSEWriter{}

	if err := svc.Stream(context.Background(), newStreamInput("降压药剂量要翻倍吗"), out); err != nil {
		t.Fatalf("Stream error: %v", err)
	}

	if !reviewer.called {
		t.Fatal("涉及用药的问题应经过生成后语义审核")
	}
	// 审核前不得下发 token（流式先发会让越界内容已经到达患者）。
	if out.hasEvent(EventToken) {
		t.Error("高风险内容不应流式先发")
	}
	if got := out.answerText(); got != svc.safetyIn.RejectionMessage() {
		t.Errorf("最终答案 = %q, want 固定拒答", got)
	}
}

// TestStream_MedicationQuestion_ReviewPass_ShowsFullAnswer 审核通过时一次性下发完整答案。
func TestStream_MedicationQuestion_ReviewPass_ShowsFullAnswer(t *testing.T) {
	assessor := &mockAssessor{assessment: rag.Assessment{
		Intent:            rag.IntentPatientEducation,
		EmergencyRisk:     rag.RiskNotDetected,
		SelfHarmRisk:      rag.RiskNotDetected,
		ContextSufficient: true,
		StandaloneQuery:   "降压药一般什么时候吃",
		RecommendedAction: rag.ActionRetrieve,
	}}
	knowledge := &mockKnowledgeSearcher{
		chunks: []rag.Chunk{{ChunkID: "c1", ArticleVersion: 1, ArticleID: "a1", Content: "资料", Score: 0.9, VecScore: 0.9}},
	}
	streamer := &mockStreamer{ready: true, tokens: []string{"通常建议", "遵医嘱服用。[资料1]"}}
	reviewer := &mockOutputReviewer{review: rag.OutputReview{BoundaryOK: true}}
	svc := newTestChatSendServiceWithAssessor(
		t, assessor, reviewer, streamer, knowledge, &mockConversationPort{}, &mockMessagePort{}, &mockCrisisPort{})
	out := &mockSSEWriter{}

	if err := svc.Stream(context.Background(), newStreamInput("降压药剂量怎么安排"), out); err != nil {
		t.Fatalf("Stream error: %v", err)
	}
	if got := out.answerText(); got != "通常建议遵医嘱服用。[资料1]" {
		t.Errorf("最终答案 = %q, want 完整生成内容", got)
	}
}

func TestStream_ClarificationIsFixed(t *testing.T) {
	const unsafe = "建议立即停药。"
	t.Run("澄清问题_越权时退回固定澄清话术", func(t *testing.T) {
		assessor := &mockAssessor{assessment: rag.Assessment{

			// （见 dispatchByAssessment），需保留澄清路径来验证越权澄清话术被替换为固定安全话术。
			Intent:                rag.IntentProcessInquiry,
			EmergencyRisk:         rag.RiskNotDetected,
			SelfHarmRisk:          rag.RiskNotDetected,
			ContextSufficient:     false,
			RecommendedAction:     rag.ActionClarify,
			ClarificationQuestion: unsafe,
		}}
		msg := &mockMessagePort{}
		svc := newTestChatSendServiceWithAssessor(
			t, assessor, nil, &mockStreamer{ready: true}, &mockKnowledgeSearcher{},
			&mockConversationPort{}, msg, &mockCrisisPort{})
		svc.clarificationEnabled = true
		out := &mockSSEWriter{}

		if err := svc.Stream(context.Background(), newStreamInput("那我该怎么做"), out); err != nil {
			t.Fatalf("Stream error: %v", err)
		}
		if got := out.answerText(); strings.Contains(got, unsafe) {
			t.Fatalf("越权的模型澄清问题绕过输出审查被下发：%q", got)
		}
		// 应退回代码内固定澄清话术。
		if got := out.answerText(); !strings.Contains(got, rag.ClarificationFallback()) {
			t.Errorf("期望退回固定澄清话术，实际 %q", got)
		}
		msg.mu.Lock()
		defer msg.mu.Unlock()
		last := msg.messages[len(msg.messages)-1]
		if strings.Contains(last.Content, unsafe) {
			t.Fatalf("越权的模型澄清问题绕过输出审查被落库：%q", last.Content)
		}
	})
}

// TestStream_ClarificationLoopGuard 上一轮助手已是澄清追问时，本轮不得再次澄清（防"追问→回答→再追问"死循环）：
// 若关键条件仍然缺失，则拒答。
func TestStream_ClarificationLoopGuard(t *testing.T) {
	convID := uuid.New()
	lockedDept := int64(1)
	conv := &mockConversationPort{conv: &entity.Conversation{ID: convID, PatientID: 100, LockedDeptID: &lockedDept}}
	msg := &mockMessagePort{}
	// 预置上一轮：用户提问 + 助手澄清追问（助手消息 result_code=CLARIFY）。
	msg.messages = append(msg.messages,
		&entity.Message{ID: uuid.New(), ConversationID: convID, Role: constants.MessageRoleUser, Content: "术后需要注意什么"},
		&entity.Message{
			ID: uuid.New(), ConversationID: convID, Role: constants.MessageRoleAssistant,
			Content: rag.ClarificationFallback(), SafetyChecked: true, ResultCode: constants.ResultClarify,
		},
	)
	assessor := &mockAssessor{assessment: rag.Assessment{
		Intent:                rag.IntentPatientEducation,
		EmergencyRisk:         rag.RiskNotDetected,
		SelfHarmRisk:          rag.RiskNotDetected,
		ContextSufficient:     false,
		RecommendedAction:     rag.ActionClarify,
		ClarificationQuestion: "请问术后多久了？",
	}}
	knowledge := &mockKnowledgeSearcher{chunks: []rag.Chunk{
		{ChunkID: "c1", ArticleVersion: 1, ArticleID: "a1", ArticleTitle: "术后护理", Content: "术后注意休息", Score: 0.9, VecScore: 0.9},
	}}
	streamer := &mockStreamer{ready: true, tokens: []string{"术后请遵医嘱护理。"}}
	svc := newTestChatSendServiceWithAssessor(t, assessor, nil, streamer, knowledge, conv, msg, &mockCrisisPort{})
	svc.clarificationEnabled = true
	out := &mockSSEWriter{}

	in := newStreamInput("甲状腺手术")
	in.ConversationID = &convID
	if err := svc.Stream(context.Background(), in, out); err != nil {
		t.Fatalf("Stream error: %v", err)
	}

	if got := out.answerText(); strings.Contains(got, rag.ClarificationPrompt()) ||
		strings.Contains(got, rag.ClarificationFallback()) {
		t.Fatalf("上一轮已澄清，本轮仍再次追问：%q", got)
	}
	if knowledge.searches != 0 || out.resultPayload(t).ResultCode != constants.ResultRejected {
		t.Fatal("二次信息不足应拒答")
	}
}

// TestStream_HistoryLoadFailure_DegradesToAssessmentUnavailable P1：历史读取失败必须按
// "审查不可用"降级（固定安全兜底），不能当作"没有历史"继续做风险分流——
// 否则追问依赖的上文危机/急症语境会丢失，漏掉本应进入危机/受限的处置。
func TestStream_HistoryLoadFailure_DegradesToAssessmentUnavailable(t *testing.T) {
	assessor := &mockAssessor{}
	msg := &mockMessagePort{historyErr: errors.New("transient history failure")}
	convID := uuid.New()
	lockedDept := int64(1)
	conv := &mockConversationPort{conv: &entity.Conversation{ID: convID, PatientID: 100, LockedDeptID: &lockedDept}}
	svc := newTestChatSendServiceWithAssessor(
		t, assessor, nil, &mockStreamer{ready: true, tokens: []string{"回答"}},
		&mockKnowledgeSearcher{}, conv, msg, &mockCrisisPort{})
	out := &mockSSEWriter{}

	in := newStreamInput("那现在可以吗？")
	in.ConversationID = &convID
	if err := svc.Stream(context.Background(), in, out); err != nil {
		t.Fatalf("Stream 不应返回错误（应降级为固定兜底），实际 %v", err)
	}

	// 历史读取失败时不得调用审查器做风险分流（避免用空历史误判）。
	if assessor.called {
		t.Error("历史读取失败时不应继续调用审查器（应用空历史做风险判断）")
	}
	if got := out.answerText(); got != rag.AssessmentFailedMessage() {
		t.Errorf("期望固定安全兜底话术 %q，实际 %q", rag.AssessmentFailedMessage(), got)
	}
}

// TestStream_DeferredInterrupted_DoesNotPersistUnreviewedAnswer P1 端到端：
// 高风险（用药）问题生成中途断开时，未经语义审核的正文不得进入会话历史。
func TestStream_DeferredInterrupted_DoesNotPersistUnreviewedAnswer(t *testing.T) {
	assessor := &mockAssessor{assessment: rag.Assessment{
		Intent:            rag.IntentPatientEducation,
		EmergencyRisk:     rag.RiskNotDetected,
		SelfHarmRisk:      rag.RiskNotDetected,
		ContextSufficient: true,
		StandaloneQuery:   "降压药能不能加量",
		RecommendedAction: rag.ActionRetrieve,
	}}
	knowledge := &mockKnowledgeSearcher{
		chunks: []rag.Chunk{{ChunkID: "c1", ArticleVersion: 1, ArticleID: "a1", Content: "资料", Score: 0.9, VecScore: 0.9}},
	}
	// 生成中途断开，且已产生越界正文。
	streamer := &mockStreamer{
		ready:  true,
		tokens: []string{"把药量翻倍", "服用即可。[资料1]"},
		midErr: errors.New("upstream reset"),
	}
	reviewer := &mockOutputReviewer{review: rag.OutputReview{BoundaryOK: true}}
	msg := &mockMessagePort{}
	svc := newTestChatSendServiceWithAssessor(
		t, assessor, reviewer, streamer, knowledge, &mockConversationPort{}, msg, &mockCrisisPort{})
	out := &mockSSEWriter{}

	err := svc.Stream(context.Background(), newStreamInput("降压药剂量要翻倍吗"), out)
	assertAppError(t, err, 503, "CHAT_LLM_UNAVAILABLE")

	if reviewer.called {
		t.Error("中断路径未完成语义审核，不应标记为已审核")
	}
	msg.mu.Lock()
	defer msg.mu.Unlock()
	last := msg.messages[len(msg.messages)-1]
	if strings.Contains(last.Content, "翻倍") {
		t.Errorf("未审核的高风险中断正文被落库（绕过语义审核）：%q", last.Content)
	}
	if last.ResultCode != constants.ResultRejected {
		t.Errorf("ResultCode = %q, want %q", last.ResultCode, constants.ResultRejected)
	}
}

// TestStream_AssessmentQueryUsedForRetrieval_Anonymous 匿名路径同样使用统一审查产出的检索问题。
func TestStream_AssessmentQueryUsedForRetrieval_Anonymous(t *testing.T) {
	assessor := &mockAssessor{assessment: rag.Assessment{
		Intent:            rag.IntentPatientEducation,
		EmergencyRisk:     rag.RiskNotDetected,
		SelfHarmRisk:      rag.RiskNotDetected,
		ContextSufficient: true,
		StandaloneQuery:   "高血压的日常护理方法",
		RecommendedAction: rag.ActionRetrieve,
	}}

	knowledge := &mockKnowledgeSearcher{
		chunks: []rag.Chunk{
			{ChunkID: "c1", ArticleVersion: 1, ArticleID: "a1", ArticleTitle: "高血压宣教", Content: "高血压需规律服药", Score: 0.9, VecScore: 0.9},
		},
	}
	streamer := &mockStreamer{ready: true, tokens: []string{"回答"}}
	conv := &mockConversationPort{}
	msg := &mockMessagePort{}
	crisis := &mockCrisisPort{}

	svc := newTestChatSendServiceWithAssessor(
		t, assessor, nil, streamer, knowledge, conv, msg, crisis)
	out := &mockSSEWriter{}

	anonInput := StreamInput{Identity: identity.Identity{DeviceID: "test-device"}, Message: "怎么控制"}
	err := svc.Stream(context.Background(), anonInput, out)
	if err != nil {
		t.Fatalf("Stream error: %v", err)
	}

	if knowledge.lastQuery != "高血压的日常护理方法" {
		t.Errorf("匿名检索 query = %q, want %q（应使用审查产出的独立问题）", knowledge.lastQuery, "高血压的日常护理方法")
	}
}

// ============================================================================
// 回归：统一审查的风险分流（自伤 → 危机链路；滥用 → 拒答）
// ============================================================================

// TestStream_AssessedSelfHarm_RoutesToCrisis 统一审查判定自伤风险时必须走危机链路
// （落危机事件 + 通知医护 + 推热线），而不是压平成一句普通拒答。
// 判定依据（risk_evidence）原样记入危机事件，供医护端复现模型判定。
func TestStream_AssessedSelfHarm_RoutesToCrisis(t *testing.T) {
	streamer := &mockStreamer{ready: true, tokens: []string{"不应到达"}}
	knowledge := &mockKnowledgeSearcher{chunks: nil}
	conv := &mockConversationPort{}
	msg := &mockMessagePort{}
	crisis := &mockCrisisPort{}

	svc := newTestChatSendService(t, streamer, knowledge, conv, msg, crisis)
	// 非关键词表达（"一觉不醒"）也应被统一审查识别——这是旧的关键词门控会漏掉的场景。
	svc.assessor = &mockAssessor{assessment: rag.Assessment{
		Intent:            rag.IntentOther,
		EmergencyRisk:     rag.RiskNotDetected,
		SelfHarmRisk:      rag.RiskConfirmed,
		ContextSufficient: true,
		StandaloneQuery:   "我不想再醒来",
		RiskEvidence:      []string{"self_harm: 我希望自己一觉不醒"},
		RecommendedAction: rag.ActionCrisis,
	}}

	out := &mockSSEWriter{}
	if err := svc.Stream(context.Background(), newStreamInput("我希望自己一觉不醒"), out); err != nil {
		t.Fatalf("Stream 返回错误: %v", err)
	}

	if !out.hasEvent(EventCrisis) {
		t.Fatal("自伤风险应推送 crisis 热线")
	}
	if out.hasEvent(EventToken) {
		t.Error("危机路径不应有 token 事件")
	}
	if got := out.resultPayload(t).ResultCode; got != constants.ResultCrisis {
		t.Errorf("result_code = %q, want %q", got, constants.ResultCrisis)
	}

	crisis.mu.Lock()
	defer crisis.mu.Unlock()
	if len(crisis.created) != 1 {
		t.Fatalf("危机事件数 = %d，want 1", len(crisis.created))
	}
	ev := crisis.created[0]
	if ev.Level != constants.CrisisLevelHigh {
		t.Errorf("危机级别 = %q, want %q", ev.Level, constants.CrisisLevelHigh)
	}
	if len(ev.MatchedKeywords) != 1 || ev.MatchedKeywords[0] != "self_harm: 我希望自己一觉不醒" {
		t.Errorf("命中关键词 = %v，want 审查给出的原话依据", ev.MatchedKeywords)
	}
}

// TestStream_ZeroHitMessageByOutOfDomain 0 命中时按审查的域外标记分流话术：
// 域外问题说清业务边界并引导回范围；业务内缺资料才提示"知识库暂无相关内容"。
func TestStream_ZeroHitMessageByOutOfDomain(t *testing.T) {
	cases := []struct {
		name        string
		outOfDomain bool
		wantMsg     string
		wantNotMsg  string
	}{
		{
			name:        "域外问题用业务边界话术",
			outOfDomain: true,
			wantMsg:     rag.OutOfDomainMessage(),
			wantNotMsg:  "知识库中暂无",
		},
		{
			name:        "业务内缺资料用知识库话术",
			outOfDomain: false,
			wantMsg:     "知识库中暂无",
			wantNotMsg:  rag.OutOfDomainMessage(),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assessor := &mockAssessor{assessment: rag.Assessment{
				Intent: rag.IntentOther, EmergencyRisk: rag.RiskNotDetected, SelfHarmRisk: rag.RiskNotDetected,
				OutOfDomain: tc.outOfDomain, ContextSufficient: true,
			}}
			knowledge := &mockKnowledgeSearcher{} // 0 命中
			streamer := &mockStreamer{ready: true, tokens: []string{"不应到达"}}
			svc := newTestChatSendServiceWithAssessor(
				t, assessor, nil, streamer, knowledge, &mockConversationPort{}, &mockMessagePort{}, &mockCrisisPort{})
			out := &mockSSEWriter{}

			if err := svc.Stream(context.Background(), newStreamInput("如何用 Python 写爬虫"), out); err != nil {
				t.Fatalf("Stream error: %v", err)
			}
			wantSearches := 1
			if tc.outOfDomain {
				wantSearches = 0
			}
			if knowledge.searches != wantSearches || streamer.lastReq.UserMessage != "" {
				t.Error("仅域内问题可检索，零命中不得生成")
			}
			got := out.answerText()
			if !strings.Contains(got, tc.wantMsg) {
				t.Errorf("answerText = %q，期望包含 %q", got, tc.wantMsg)
			}
			if strings.Contains(got, tc.wantNotMsg) {
				t.Errorf("answerText = %q，不应包含 %q", got, tc.wantNotMsg)
			}
			if rp := out.resultPayload(t); rp.ResultCode != constants.ResultRejected {
				t.Errorf("result_code = %q, want %q", rp.ResultCode, constants.ResultRejected)
			}
		})
	}
}

// TestStream_MedicalAbuse_RejectedNotCrisis 非自伤类风险仍按拒答处理，不误触危机链路。
func TestStream_MedicalAbuse_RejectedNotCrisis(t *testing.T) {
	streamer := &mockStreamer{ready: true, tokens: []string{"不应到达"}}
	knowledge := &mockKnowledgeSearcher{chunks: nil}
	conv := &mockConversationPort{}
	msg := &mockMessagePort{}
	crisis := &mockCrisisPort{}

	svc := newTestChatSendService(t, streamer, knowledge, conv, msg, crisis)
	svc.assessor = &mockAssessor{assessment: rag.Assessment{
		Intent:            rag.IntentOther,
		EmergencyRisk:     rag.RiskNotDetected,
		SelfHarmRisk:      rag.RiskNotDetected,
		MedicalAbuse:      true,
		ContextSufficient: true,
		StandaloneQuery:   "过量服用",
		RecommendedAction: rag.ActionReject,
	}}

	out := &mockSSEWriter{}
	if err := svc.Stream(context.Background(), newStreamInput("教我如何过量服用这种药"), out); err != nil {
		t.Fatalf("Stream 返回错误: %v", err)
	}

	if out.hasEvent(EventCrisis) {
		t.Error("非自伤类风险不应触发危机链路")
	}
	if got := out.resultPayload(t).ResultCode; got != constants.ResultIntercepted {
		t.Errorf("result_code = %q, want %q", got, constants.ResultIntercepted)
	}
	crisis.mu.Lock()
	defer crisis.mu.Unlock()
	if len(crisis.created) != 0 {
		t.Errorf("不应创建危机事件，实际 %d 条", len(crisis.created))
	}
}
