package service

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"health-edu-rag/internal/domain/chat/entity"
	"health-edu-rag/internal/shared/constants"
	apperrors "health-edu-rag/internal/shared/errors"
	"health-edu-rag/internal/shared/identity"
	"health-edu-rag/internal/shared/rag"
)

// ============================================================================
// 回归：会话生命周期（锁键 / 匿名会话身份 / 中断终态 / 前置输出审查）
// ============================================================================

// TestStream_LockKeyUsesResolvedConversationID 新会话首轮与后续请求必须使用同一锁 key。
// 修复前首轮用 "new" 占位、后续用真实会话 ID，两个请求可同时生成（同会话双流、消息乱序）。
func TestStream_LockKeyUsesResolvedConversationID(t *testing.T) {
	streamer := &mockStreamer{ready: true, tokens: []string{"回答"}}
	knowledge := &mockKnowledgeSearcher{
		chunks: []rag.Chunk{{ChunkID: "c1", ArticleVersion: 1, ArticleID: "a1", ArticleTitle: "t", Content: "c", Score: 0.9, VecScore: 0.9}},
	}
	conv := &mockConversationPort{}
	msg := &mockMessagePort{}
	crisis := &mockCrisisPort{}

	svc := newTestChatSendService(t, streamer, knowledge, conv, msg, crisis)
	locker := &mockLockProvider{}
	svc.locker = locker

	// 首轮：不带 conversation_id → 服务端创建会话
	if err := svc.Stream(context.Background(), newStreamInput("高血压怎么控制"), &mockSSEWriter{}); err != nil {
		t.Fatalf("首轮 Stream 返回错误: %v", err)
	}
	conv.mu.Lock()
	convID := conv.conv.ID
	conv.mu.Unlock()

	// 续聊：携带首轮下发的会话 ID
	in := newStreamInput("继续说说")
	in.ConversationID = &convID
	if err := svc.Stream(context.Background(), in, &mockSSEWriter{}); err != nil {
		t.Fatalf("续聊 Stream 返回错误: %v", err)
	}

	keys := locker.recordedKeys()
	if len(keys) != 2 {
		t.Fatalf("期望 2 次加锁，实际 %d", len(keys))
	}
	if keys[0] != keys[1] {
		t.Errorf("首轮与续聊锁 key 不一致（同会话互斥失效）: %q vs %q", keys[0], keys[1])
	}
	if !strings.Contains(keys[0], convID.String()) {
		t.Errorf("锁 key 应基于已解析会话 ID，实际 %q", keys[0])
	}
}

// TestStream_AnonSessionsAreIndependent 匿名"新对话"必须分配新会话，续聊才复用同一会话。
// 修复前会话 ID 由 device 稳定派生，新建对话会继续读到上一段的 Redis 历史。
func TestStream_AnonSessionsAreIndependent(t *testing.T) {
	streamer := &mockStreamer{ready: true, tokens: []string{"回答"}}
	knowledge := &mockKnowledgeSearcher{
		chunks: []rag.Chunk{{ChunkID: "c1", ArticleVersion: 1, ArticleID: "a1", ArticleTitle: "t", Content: "c", Score: 0.9, VecScore: 0.9}},
	}
	conv := &mockConversationPort{}
	msg := &mockMessagePort{}
	crisis := &mockCrisisPort{}
	ring := newFakeRingStore()

	svc := newTestChatSendService(t, streamer, knowledge, conv, msg, crisis)
	svc.ring = ring
	svc.turns = newMockTurnRegistry()

	anon := StreamInput{Identity: identity.Identity{DeviceID: "dev-1"}, Message: "入院如何办理"}
	out1 := &mockSSEWriter{}
	if err := svc.Stream(context.Background(), anon, out1); err != nil {
		t.Fatalf("首次匿名 Stream 返回错误: %v", err)
	}
	sid1 := conversationEventID(t, out1)

	// 再开一段"新对话"：会话标识必须不同
	out2 := &mockSSEWriter{}
	if err := svc.Stream(context.Background(), anon, out2); err != nil {
		t.Fatalf("第二次匿名 Stream 返回错误: %v", err)
	}
	sid2 := conversationEventID(t, out2)
	if sid1 == sid2 {
		t.Fatalf("新的匿名对话复用了会话标识 %q（会读到上一段上下文）", sid1)
	}

	// 续聊第一段：复用 sid1，且只带第一段的历史
	cont := anon
	contID, _ := uuid.Parse(sid1)
	cont.ConversationID = &contID
	out3 := &mockSSEWriter{}
	if err := svc.Stream(context.Background(), cont, out3); err != nil {
		t.Fatalf("匿名续聊 Stream 返回错误: %v", err)
	}
	if got := conversationEventID(t, out3); got != sid1 {
		t.Errorf("续聊会话标识 = %q, want %q", got, sid1)
	}
	if len(streamer.lastReq.History) == 0 {
		t.Error("匿名续聊应带上该会话历史")
	} else if !strings.HasSuffix(streamer.lastReq.History[0].Content, "患者原话：入院如何办理") {
		t.Errorf("匿名续聊历史首条 = %q, want %q", streamer.lastReq.History[0].Content, "入院如何办理")
	}
}

// TestAnonRing_IsBounded 匿名消息环必须有容量上限（连续使用不会无限增长）。
func TestAnonRing_IsBounded(t *testing.T) {
	streamer := &mockStreamer{ready: true, tokens: []string{"回答"}}
	knowledge := &mockKnowledgeSearcher{
		chunks: []rag.Chunk{{ChunkID: "c1", ArticleVersion: 1, ArticleID: "a1", ArticleTitle: "t", Content: "c", Score: 0.9, VecScore: 0.9}},
	}
	ring := newFakeRingStore()
	svc := newTestChatSendService(t, streamer, knowledge, &mockConversationPort{}, &mockMessagePort{}, &mockCrisisPort{})
	svc.ring = ring
	svc.turns = newMockTurnRegistry()

	anon := StreamInput{Identity: identity.Identity{DeviceID: "dev-bound"}, Message: "问题"}
	var convID uuid.UUID
	// 每轮写入 1 条 user + 1 条 assistant；跑满上限的两倍，验证列表被裁剪。
	for i := 0; i < anonymousMaxMessages; i++ {
		in := anon
		if convID != uuid.Nil {
			cid := convID
			in.ConversationID = &cid
		}
		out := &mockSSEWriter{}
		if err := svc.Stream(context.Background(), in, out); err != nil {
			t.Fatalf("第 %d 轮 Stream 返回错误: %v", i+1, err)
		}
		if convID == uuid.Nil {
			id, _ := uuid.Parse(conversationEventID(t, out))
			convID = id
		}
	}

	if got := ring.length(anonRingKey("dev-bound", convID.String())); got > anonymousMaxMessages {
		t.Errorf("匿名环长度 = %d，超过上限 %d", got, anonymousMaxMessages)
	}
}

// TestStream_PurgeAnonSession 匿名删除会话应清除服务端瞬态上下文。
func TestStream_PurgeAnonSession(t *testing.T) {
	streamer := &mockStreamer{ready: true, tokens: []string{"回答"}}
	knowledge := &mockKnowledgeSearcher{
		chunks: []rag.Chunk{{ChunkID: "c1", ArticleVersion: 1, ArticleID: "a1", ArticleTitle: "t", Content: "c", Score: 0.9, VecScore: 0.9}},
	}
	ring := newFakeRingStore()
	svc := newTestChatSendService(t, streamer, knowledge, &mockConversationPort{}, &mockMessagePort{}, &mockCrisisPort{})
	svc.ring = ring
	svc.turns = newMockTurnRegistry()

	anon := StreamInput{Identity: identity.Identity{DeviceID: "dev-del"}, Message: "问题"}
	out := &mockSSEWriter{}
	if err := svc.Stream(context.Background(), anon, out); err != nil {
		t.Fatalf("Stream 返回错误: %v", err)
	}
	sid := conversationEventID(t, out)
	if ring.length(anonRingKey("dev-del", sid)) == 0 {
		t.Fatal("前置条件失败：匿名声明的环应有内容")
	}

	if err := svc.PurgeAnonSession(context.Background(), "dev-del", sid); err != nil {
		t.Fatalf("PurgeAnonSession 返回错误: %v", err)
	}
	if got := ring.length(anonRingKey("dev-del", sid)); got != 0 {
		t.Errorf("删除后环长度 = %d，want 0", got)
	}
}

// TestStream_OutputSafetyReplacedBeforeEmit 输出审查必须在内容推送前生效：
// 违规语句（停药 / 诊断 / 延误就医）都不得以原文出现在任何 token 事件里，且多类违规全部被替换。
func TestStream_OutputSafetyReplacedBeforeEmit(t *testing.T) {
	streamer := &mockStreamer{ready: true, tokens: []string{
		"建议立即停药。",
		"你被确诊为高血压，另外不需要就医。",
	}}
	knowledge := &mockKnowledgeSearcher{
		chunks: []rag.Chunk{{ChunkID: "c1", ArticleVersion: 1, ArticleID: "a1", ArticleTitle: "t", Content: "c", Score: 0.9, VecScore: 0.9}},
	}
	conv := &mockConversationPort{}
	msg := &mockMessagePort{}
	crisis := &mockCrisisPort{}

	svc := newTestChatSendService(t, streamer, knowledge, conv, msg, crisis)
	out := &mockSSEWriter{}

	if err := svc.Stream(context.Background(), newStreamInput("高血压怎么控制"), out); err != nil {
		t.Fatalf("Stream 返回错误: %v", err)
	}

	streamed := out.answerText()
	for _, banned := range []string{"建议立即停药", "确诊为高血压", "不需要就医"} {
		if strings.Contains(streamed, banned) {
			t.Errorf("违规内容 %q 已被推送给客户端: %q", banned, streamed)
		}
	}

	msg.mu.Lock()
	defer msg.mu.Unlock()
	last := msg.messages[len(msg.messages)-1]
	if last.ResultCode != constants.ResultRejected {
		t.Errorf("resultCode = %q, want %q", last.ResultCode, constants.ResultRejected)
	}
	if last.Content != streamed {
		t.Errorf("落库内容与客户端所见不一致: %q vs %q", last.Content, streamed)
	}
}

// 通过理解后，成对写入用户消息与占位再检索。处理结束后用户消息与终态必须成对出现。
func TestStream_SearchAfterTurnCreation(t *testing.T) {
	streamer := &mockStreamer{ready: true, tokens: []string{"回答"}}
	conv := &mockConversationPort{}
	msg := &mockMessagePort{}
	crisis := &mockCrisisPort{}

	var msgsAtSearch int
	knowledge := &mockKnowledgeSearcher{
		onSearch: func() {
			msg.mu.Lock()
			defer msg.mu.Unlock()
			msgsAtSearch = len(msg.messages)
		},
		chunks: []rag.Chunk{{ChunkID: "c1", ArticleVersion: 1, ArticleID: "a1", ArticleTitle: "t", Content: "c", Score: 0.9, VecScore: 0.9}},
	}

	svc := newTestChatSendService(t, streamer, knowledge, conv, msg, crisis)
	if err := svc.Stream(context.Background(), newStreamInput("高血压怎么控制"), &mockSSEWriter{}); err != nil {
		t.Fatalf("Stream 返回错误: %v", err)
	}

	if msgsAtSearch != 2 || knowledge.searches != 1 {
		t.Errorf("检索时本轮消息数 = %d，want 2（用户消息及占位）", msgsAtSearch)
	}
	msg.mu.Lock()
	defer msg.mu.Unlock()
	if len(msg.messages) != 2 {
		t.Errorf("本轮应恰好产生 2 条消息（user + assistant 终态），实际 %d", len(msg.messages))
	}
}

// TestStream_RejectionFillsPlaceholder 检索失败降级为拒答时，本轮仍是一对 user + assistant，
// 且 assistant 为拒答终态（占位被就地更新，不留空占位）。
func TestStream_RejectionFillsPlaceholder(t *testing.T) {
	streamer := &mockStreamer{ready: true, tokens: []string{"不应到达"}}
	knowledge := &mockKnowledgeSearcher{err: errors.New("vector db down")}
	conv := &mockConversationPort{}
	msg := &mockMessagePort{}
	crisis := &mockCrisisPort{}

	svc := newTestChatSendService(t, streamer, knowledge, conv, msg, crisis)
	out := &mockSSEWriter{}

	if err := svc.Stream(context.Background(), newStreamInput("高血压怎么控制"), out); err != nil {
		t.Fatalf("Stream 返回错误: %v", err)
	}

	msg.mu.Lock()
	defer msg.mu.Unlock()
	if len(msg.messages) != 2 {
		t.Fatalf("本轮消息数 = %d，want 2（user + assistant）", len(msg.messages))
	}
	last := msg.messages[1]
	if last.Role != constants.MessageRoleAssistant || last.ResultCode != constants.ResultRejected {
		t.Errorf("assistant 终态 = (%s, %s)，want (assistant, %s)", last.Role, last.ResultCode, constants.ResultRejected)
	}
	if strings.TrimSpace(last.Content) == "" {
		t.Error("assistant 拒答消息内容不应为空")
	}
}

// conversationEventID 读取 conversation 事件中的会话 ID。
func conversationEventID(t *testing.T, out *mockSSEWriter) string {
	t.Helper()
	out.mu.Lock()
	defer out.mu.Unlock()
	for _, e := range out.events {
		if e.event != EventConversation {
			continue
		}
		if data, ok := e.data.(map[string]string); ok {
			return data["conversation_id"]
		}
	}
	t.Fatal("未找到 conversation 事件")
	return ""
}

// TestStream_DuplicateRequest_ReplaysResult 同一 request_id 重复提交必须回放本轮结果，
// 不重复生成、不重复落库（网络重试不应产生第二轮）。
func TestStream_DuplicateRequest_ReplaysResult(t *testing.T) {
	streamer := &mockStreamer{ready: true, tokens: []string{"高血压", "需要", "规律", "服药[资料1]"}}
	knowledge := &mockKnowledgeSearcher{
		chunks: []rag.Chunk{{ChunkID: "c1", ArticleVersion: 1, ArticleID: "a1", ArticleTitle: "t", Content: "c", Score: 0.9, VecScore: 0.9}},
	}
	conv := &mockConversationPort{}
	msg := &mockMessagePort{}
	crisis := &mockCrisisPort{}

	svc := newTestChatSendService(t, streamer, knowledge, conv, msg, crisis)
	svc.turns = newMockTurnRegistry()

	requestID := uuid.NewString()
	in := newStreamInput("高血压怎么控制")
	in.RequestID = requestID

	first := &mockSSEWriter{}
	if err := svc.Stream(context.Background(), in, first); err != nil {
		t.Fatalf("首次 Stream 返回错误: %v", err)
	}
	msg.mu.Lock()
	msgsAfterFirst := len(msg.messages)
	msg.mu.Unlock()

	second := &mockSSEWriter{}
	if err := svc.Stream(context.Background(), in, second); err != nil {
		t.Fatalf("重复提交 Stream 返回错误: %v", err)
	}

	// 回放：内容一致、结果一致、无新增消息
	if got, want := second.answerText(), first.answerText(); got != want {
		t.Errorf("回放内容 = %q, want %q", got, want)
	}
	if got, want := second.resultPayload(t).AssistantMessageID, first.resultPayload(t).AssistantMessageID; got != want {
		t.Errorf("回放 assistant_message_id = %q, want %q", got, want)
	}
	if first.resultPayload(t).ResultCode != constants.ResultAnswered {
		t.Fatal("expected a verified answer")
	}
	knowledge.current = map[string]int{"a1": 2}
	stale := &mockSSEWriter{}
	if err := svc.Stream(context.Background(), in, stale); err != nil {
		t.Fatal(err)
	}
	result := stale.resultPayload(t)
	if result.ResultCode != constants.ResultRejected || len(result.References) != 0 || stale.answerText() == first.answerText() {
		t.Fatalf("stale replay: %+v", result)
	}
	if !second.hasEvent(EventDone) {
		t.Error("回放应推送 done 事件终结流")
	}
	msg.mu.Lock()
	defer msg.mu.Unlock()
	if len(msg.messages) != msgsAfterFirst {
		t.Errorf("重复提交产生了新消息：%d → %d", msgsAfterFirst, len(msg.messages))
	}
}

// TestStream_InFlightRequest_Conflicts 登记存在但本轮尚无终态 → 409（生成中），不重复生成。
func TestStream_InFlightRequest_Conflicts(t *testing.T) {
	streamer := &mockStreamer{ready: true, tokens: []string{"不应到达"}}
	knowledge := &mockKnowledgeSearcher{
		chunks: []rag.Chunk{{ChunkID: "c1", ArticleVersion: 1, ArticleID: "a1", ArticleTitle: "t", Content: "c", Score: 0.9, VecScore: 0.9}},
	}
	convID := uuid.New()
	lockedDept := int64(1)
	conv := &mockConversationPort{conv: &entity.Conversation{ID: convID, PatientID: 100, LockedDeptID: &lockedDept}}
	turnID := uuid.New()
	// 仅落 user 消息（本轮尚无 assistant 终态）→ 视为仍在生成中
	msg := &mockMessagePort{messages: []*entity.Message{
		{ID: uuid.New(), ConversationID: convID, TurnID: turnID, Role: constants.MessageRoleUser, Content: "进行中的问题"},
	}}
	crisis := &mockCrisisPort{}

	svc := newTestChatSendService(t, streamer, knowledge, conv, msg, crisis)
	registry := newMockTurnRegistry()
	svc.turns = registry

	requestID := uuid.NewString()
	in := newStreamInput("进行中的问题")
	in.RequestID = requestID
	if err := registry.Put(context.Background(), idempotencyKey(in, requestID),
		`{"sid":"`+convID.String()+`","turn_id":"`+turnID.String()+`"}`, time.Minute); err != nil {
		t.Fatalf("预置登记失败: %v", err)
	}

	out := &mockSSEWriter{}
	err := svc.Stream(context.Background(), in, out)
	assertAppError(t, err, 409, "CHAT_TURN_IN_PROGRESS")

	msg.mu.Lock()
	defer msg.mu.Unlock()
	if len(msg.messages) != 1 {
		t.Errorf("生成中的重复提交不应落库新消息，实际 %d 条", len(msg.messages))
	}
}

// TestStream_ConcurrentSameRequestID_OnlyOneWins 并发同一 request_id 提交，只允许一个进入生成链路，
// 另一个必须 409——原实现"先查后写（普通 SET）"存在竞态，两个请求都会通过首次查询各自创建会话（P2）。
func TestStream_ConcurrentSameRequestID_OnlyOneWins(t *testing.T) {
	// 生成阶段阻塞，确保两个请求真正并发重叠（否则第一个已登记完成、第二个走回放路径）。
	gate := make(chan struct{})
	started := make(chan struct{}, 1)
	streamer := &mockStreamer{
		ready:  true,
		tokens: []string{"高血压", "需", "规律", "服药[资料1]"},
		onStream: func() {
			select {
			case started <- struct{}{}:
			default:
			}
			<-gate
		},
	}
	knowledge := &mockKnowledgeSearcher{
		chunks: []rag.Chunk{{ChunkID: "c1", ArticleVersion: 1, ArticleID: "a1", ArticleTitle: "t", Content: "c", Score: 0.9, VecScore: 0.9}},
	}
	conv := &mockConversationPort{}
	msg := &mockMessagePort{}
	crisis := &mockCrisisPort{}

	svc := newTestChatSendService(t, streamer, knowledge, conv, msg, crisis)
	svc.turns = newMockTurnRegistry()

	requestID := uuid.NewString()
	in := newStreamInput("高血压怎么控制")
	in.RequestID = requestID

	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i := range errs {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			errs[idx] = svc.Stream(context.Background(), in, &mockSSEWriter{})
		}(i)
	}
	// 等第一个请求进入生成阶段，再放行——此时两个请求必然已并发。
	<-started
	close(gate)
	wg.Wait()

	// 核心不变量：只有一个请求真正创建会话并生成。
	// 另一请求的出口取决于时序——并发重叠时被原子占位挡下（409），
	// 若在完成后才到达则走幂等回放（nil）。两者都不允许重复生成。
	for _, err := range errs {
		if err == nil {
			continue
		}
		if appErr, ok := err.(*apperrors.AppError); ok && appErr.HTTP == 409 {
			continue
		}
		t.Fatalf("非预期错误: %v", err)
	}

	// 只落一对消息（未重复生成），且仅创建一个会话。
	msg.mu.Lock()
	msgCount := len(msg.messages)
	msg.mu.Unlock()
	if msgCount != 2 {
		t.Errorf("并发同 request_id 应只生成一轮（user+assistant 共 2 条），实际 %d 条: %v", msgCount, errs)
	}
	conv.mu.Lock()
	createCount := conv.createCalls
	conv.mu.Unlock()
	if createCount != 1 {
		t.Errorf("并发同 request_id 应只创建一个会话，实际 %d 个", createCount)
	}
}
