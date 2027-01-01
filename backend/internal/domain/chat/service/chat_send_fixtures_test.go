package service

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"health-edu-rag/internal/domain/chat/entity"
	"health-edu-rag/internal/platform/llm"
	"health-edu-rag/internal/shared/constants"
	apperrors "health-edu-rag/internal/shared/errors"
	"health-edu-rag/internal/shared/identity"
	"health-edu-rag/internal/shared/rag"
)

// ============================================================================
// Mock 实现
// ============================================================================

// 旧版草稿事件，安全回归测试必须确认它从未发出。
const EventToken = "token"

// --- mockDeptResolver ---

type mockDeptResolver struct {
	dept rag.Department
	err  error
}

func (m *mockDeptResolver) ResolveForPatient(_ context.Context, _ int64, _ *int64) (rag.Department, error) {
	return m.dept, m.err
}

// ResolveForAnonymous 匿名科室解析：mock 返回预设 dept（ID<=0 视为"全部科室"）。
func (m *mockDeptResolver) ResolveForAnonymous(_ context.Context, _ *int64) (rag.Department, error) {
	return m.dept, m.err
}

// ResolveByID 按 id 取名：mock 仅持有单科室，忽略 id 直接返回预设 dept。
func (m *mockDeptResolver) ResolveByID(_ context.Context, _ int64) (rag.Department, error) {
	return m.dept, m.err
}

// ResolveDefault 默认责任科室：mock 与其它方法一致返回预设 dept（零值表示无可用科室）。
func (m *mockDeptResolver) ResolveDefault(_ context.Context) (rag.Department, error) {
	return m.dept, m.err
}

// --- mockKnowledgeSearcher ---

type mockKnowledgeSearcher struct {
	articleErr  error
	citations   []rag.Citation
	recallDept  int64
	recalled    []rag.Chunk
	recallErr   error
	query       rag.SearchQuery
	current     map[string]int
	versionErr  error
	versionDept int64
	versionIDs  []string
	chunks      []rag.Chunk
	err         error
	lastQuery   string
	searches    int
	onSearch    func() // 检索被调用时的钩子（用于断言调用时序）
}

func (m *mockKnowledgeSearcher) ReadArticles(_ context.Context, _ int64, hits []rag.Chunk) ([]rag.Chunk, error) {
	return hits, m.articleErr
}

func (m *mockKnowledgeSearcher) ReadCitations(_ context.Context, dept int64, refs []rag.Citation) ([]rag.Chunk, error) {
	m.recallDept, m.citations = dept, refs
	return m.recalled, m.recallErr
}

func (m *mockKnowledgeSearcher) CurrentVersions(_ context.Context, ids []string, dept int64) (map[string]int, error) {
	m.versionDept, m.versionIDs = dept, ids
	if m.versionErr != nil {
		return nil, m.versionErr
	}
	if m.current != nil {
		return m.current, nil
	}
	versions := map[string]int{}
	for _, id := range ids {
		versions[id] = 1
	}
	return versions, nil
}

func (m *mockKnowledgeSearcher) SearchSimilarChunks(_ context.Context, q rag.SearchQuery) ([]rag.Chunk, error) {
	m.searches++
	m.query = q
	m.lastQuery = q.Query
	if m.onSearch != nil {
		m.onSearch()
	}
	return m.chunks, m.err
}

// --- mockAssessor ---

// mockAssessor 固定返回预设的统一审查结果。
// assessment 为零值时按"普通宣教、信息充足、检索改写=用户原话"返回——与真实审查器
// 在正常宣教场景下的行为一致，便于既有用例聚焦各自关注点。
type mockAssessor struct {
	assessment   rag.Assessment
	err          error
	called       bool
	lastMessage  string
	lastDeptName string
	lastHistory  []rag.AssessTurn
}

func (m *mockAssessor) Decide(_ context.Context, input rag.AssessInput) (rag.Assessment, error) {
	message, deptName, history := input.Message, input.Department, input.History
	m.called = true
	m.lastMessage = message
	m.lastDeptName = deptName
	m.lastHistory = history
	if m.err != nil {
		return rag.Assessment{}, m.err
	}
	a := m.assessment
	if a.Intent == "" {
		a = rag.Assessment{
			Intent:            rag.IntentPatientEducation,
			EmergencyRisk:     rag.RiskNotDetected,
			SelfHarmRisk:      rag.RiskNotDetected,
			ContextSufficient: true,
			StandaloneQuery:   message,
			RecommendedAction: rag.ActionRetrieve,
		}
	}
	if a.RelatedTurns == nil && len(history) > 0 {
		a.RelatedTurns = []int{1}
	}
	if a.StandaloneQuery == "" {
		a.StandaloneQuery = message
	}
	a.HistoryStart = input.HistoryStart
	return a, nil
}

// --- mockOutputReviewer ---

// mockOutputReviewer 固定返回预设的生成后语义审核结果（零值拒答）。
type mockOutputReviewer struct {
	review           rag.OutputReview
	question, answer string
	evidence         []string
	err              error
	called           bool
}

func (m *mockOutputReviewer) ReviewAnswer(
	_ context.Context, in rag.ReviewInput,
) (rag.OutputReview, error) {
	data, err := json.Marshal(in)
	if err != nil {
		return rag.OutputReview{}, err
	}
	m.question, m.answer, m.evidence = string(data), in.Answer, in.Evidence
	m.called = true
	if m.err != nil {
		return rag.OutputReview{}, m.err
	}
	return m.review, nil
}

// --- mockStreamer ---

type mockStreamer struct {
	rawDraft  string
	ready     bool
	tokens    []string // 按顺序投递的 token
	streamErr error    // 非 nil 时 StreamChat 返回此错误
	midErr    error    // 非 nil 时在 tokens 之后投递 Err chunk（模拟流中途中断）
	truncated bool     // true 时 Done 片段标记 Truncated（模拟 LLM 因长度限制截断）
	// noDone true 时投递完 tokens 后**直接关闭 channel 且不发 Done**
	// （模拟上游提前断流：代理/网络在 finish_reason 之前关闭连接）。
	noDone         bool
	lastReq        llm.ChatRequest
	lastExpression llm.ChatRequest
	// onStream 非 nil 时在投递 token 前调用（并发用例用于阻塞生成阶段制造重叠）。
	onStream func()
}

func (m *mockStreamer) IsReady() bool { return m.ready }

func (m *mockStreamer) InputBudget(limit int) (int, error) { return limit, nil }

func (m *mockStreamer) StreamChat(_ context.Context, req llm.ChatRequest) (<-chan llm.StreamChunk, error) {
	express := req.Schema == expressionSchema
	if express {
		m.lastExpression = req
	} else {
		m.lastReq = req
	}
	if m.streamErr != nil {
		return nil, m.streamErr
	}
	ch := make(chan llm.StreamChunk)
	go func() {
		defer close(ch)
		if !express && m.onStream != nil {
			m.onStream()
		}
		raw := m.rawDraft
		if raw == "" && len(m.tokens) > 0 {
			text := strings.Join(m.tokens, "")
			matches := citeMarkerRe.FindAllStringSubmatch(text, -1)
			refs := make([]int, 0, len(matches))
			for _, x := range matches {
				n, err := strconv.Atoi(x[1])
				if err != nil {
					panic(err)
				}
				refs = append(refs, n)
			}
			body, err := json.Marshal([]draftClaim{{Kind: "fact", Text: citeMarkerRe.ReplaceAllString(text, ""), Refs: refs}})
			if err != nil {
				panic(err)
			}
			raw = `{"items":[{"question":"如何办理","state":"answered","patient_status":"not_applicable","claims":` + string(body) + `}]}`
		}
		if raw != "" {
			ch <- llm.StreamChunk{Token: phaseFixture(raw, express)}
		}
		if m.midErr != nil {
			ch <- llm.StreamChunk{Err: m.midErr}
			return
		}
		if m.noDone {
			return // 提前断流：无 Done 片段
		}
		ch <- llm.StreamChunk{Done: true, Truncated: m.truncated}
	}()
	return ch, nil
}

// --- mockConversationPort ---

type mockConversationPort struct {
	mu          sync.Mutex
	conv        *entity.Conversation
	createCalls int // Create 调用次数（并发幂等用例断言未重复创建会话）
}

func (m *mockConversationPort) Create(_ context.Context, patientID int64, lockedDeptID *int64) (*entity.Conversation, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.createCalls++
	m.conv = &entity.Conversation{
		ID:           uuid.New(),
		PatientID:    patientID,
		LockedDeptID: lockedDeptID,
	}
	return m.snapshot(), nil
}

func (m *mockConversationPort) GetByIDForPatient(_ context.Context, id uuid.UUID, patientID int64) (*entity.Conversation, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.conv == nil || m.conv.ID != id || m.conv.PatientID != patientID {
		return nil, nil
	}
	return m.snapshot(), nil
}

// snapshot 返回会话副本：真实仓储每次查询都返回新扫描的结构体，
// 而 dbSessionStore 会就地更新 convEntity（锁定科室），共享指针会让并发用例数据竞争。
func (m *mockConversationPort) snapshot() *entity.Conversation {
	cp := *m.conv
	if m.conv.LockedDeptID != nil {
		dept := *m.conv.LockedDeptID
		cp.LockedDeptID = &dept
	}
	return &cp
}

func (m *mockConversationPort) LockDept(_ context.Context, id uuid.UUID, deptID int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.conv != nil && m.conv.ID == id {
		m.conv.LockedDeptID = &deptID
	}
	return nil
}

func (m *mockConversationPort) UpdateTitleIfEmpty(_ context.Context, id uuid.UUID, title string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.conv != nil && m.conv.ID == id && m.conv.Title == "" {
		m.conv.Title = title
	}
	return nil
}

func (m *mockConversationPort) TouchLastMessageAt(_ context.Context, id uuid.UUID) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.conv != nil && m.conv.ID == id {
		m.conv.LastMessageAt = time.Now()
	}
	return nil
}

// --- mockMessagePort ---

type mockMessagePort struct {
	mu       sync.Mutex
	messages []*entity.Message
	// historyErr 非 nil 时 GetRecentHistory 返回该错误（模拟历史读取失败）。
	historyErr error
	// promptMeta 记录 SetAssistantPromptMeta 调用（提示词溯源断言）。
	promptMeta []promptMetaRecord
}

// promptMetaRecord 一次提示词溯源写入。
type promptMetaRecord struct {
	id         uuid.UUID
	templateID int64
	version    int
}

func (m *mockMessagePort) SaveUserMessage(_ context.Context, convID, turnID uuid.UUID, content string) (*entity.Message, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	msg := &entity.Message{
		ID: uuid.New(), ConversationID: convID, TurnID: turnID,
		Role: constants.MessageRoleUser, Content: content,
	}
	m.messages = append(m.messages, msg)
	return msg, nil
}

func (m *mockMessagePort) SaveAssistant(
	_ context.Context, convID uuid.UUID, content, resultCode string,
	_ []entity.Reference, turnID uuid.UUID,
) (*entity.Message, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	msg := &entity.Message{
		ID: uuid.New(), ConversationID: convID, TurnID: turnID,
		Role: constants.MessageRoleAssistant, Content: content, ResultCode: resultCode,
	}
	m.messages = append(m.messages, msg)
	return msg, nil
}

func (m *mockMessagePort) SaveAssistantPlaceholder(_ context.Context, convID, turnID uuid.UUID) (*entity.Message, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	msg := &entity.Message{
		ID: uuid.New(), ConversationID: convID, TurnID: turnID,
		Role: constants.MessageRoleAssistant, Content: "", ResultCode: "",
	}
	m.messages = append(m.messages, msg)
	return msg, nil
}

// SetAssistantPromptMeta 记录提示词溯源（测试断言用：本轮使用的模板版本）。
func (m *mockMessagePort) SetAssistantPromptMeta(
	_ context.Context, id uuid.UUID, templateID int64, version int,
) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.promptMeta = append(m.promptMeta, promptMetaRecord{id: id, templateID: templateID, version: version})
	return nil
}

// ListByTurn 按轮次返回本轮消息（幂等重放用）。
func (m *mockMessagePort) ListByTurn(_ context.Context, _, turnID uuid.UUID) ([]*entity.Message, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]*entity.Message, 0, 2)
	for _, msg := range m.messages {
		if msg.TurnID == turnID {
			snapshot := *msg
			out = append(out, &snapshot)
		}
	}
	return out, nil
}

func (m *mockMessagePort) ConversationSources(context.Context, uuid.UUID) ([]entity.Reference, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return testSources(m.messages), nil
}

func testSources(messages []*entity.Message) []entity.Reference {
	var refs []entity.Reference
	for _, m := range messages {
		if m.Role != constants.MessageRoleAssistant {
			continue
		}
		if m.ResultCode == constants.ResultAnswered && len(m.ReferencedChunks) == 0 {
			refs = append(refs, entity.Reference{})
		}
		refs = append(refs, m.ReferencedChunks...)
	}
	return refs
}

func (m *mockMessagePort) GetRecentHistory(_ context.Context, _ uuid.UUID, _ int, excludeID *uuid.UUID) ([]*entity.Message, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.historyErr != nil {
		return nil, m.historyErr
	}
	// 对齐真实仓储：过滤空 assistant 占位消息（本轮占位先于历史加载创建，不应进入 LLM 上下文）。
	live := make([]*entity.Message, 0, len(m.messages))
	for _, msg := range m.messages {
		if msg.Role == constants.MessageRoleAssistant && msg.Content == "" {
			continue
		}
		live = append(live, msg)
	}
	if excludeID == nil {
		return live, nil
	}
	out := make([]*entity.Message, 0, len(live))
	for _, msg := range live {
		if msg.ID != *excludeID {
			out = append(out, msg)
		}
	}
	return out, nil
}

func (m *mockMessagePort) FinalizeAssistant(_ context.Context, id uuid.UUID, content, resultCode, rejectReason string, refs []entity.Reference) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, msg := range m.messages {
		if msg.ID != id {
			continue
		}
		msg.Content = content
		msg.ResultCode = resultCode
		msg.SafetyChecked = true
		msg.ReferencedChunks = refs
		msg.RejectReason = rejectReason
		return nil
	}
	return nil
}

// --- mockCrisisPort ---

type mockCrisisPort struct {
	mu      sync.Mutex
	created []*entity.CrisisEvent
}

func (m *mockCrisisPort) Create(_ context.Context, e *entity.CrisisEvent) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	e.ID = int64(len(m.created) + 1)
	m.created = append(m.created, e)
	return e.ID, nil
}

// --- mockTxRunner ---

type mockTxRunner struct{}

func (mockTxRunner) WithTx(ctx context.Context, fn func(ctx context.Context) error) error {
	return fn(ctx)
}

// --- mockLockProvider ---

type mockLockProvider struct {
	mu     sync.Mutex
	locked bool
	keys   []string
}

func (m *mockLockProvider) Lock(_ context.Context, key string, _ time.Duration) (func() error, error) {
	m.mu.Lock()
	m.keys = append(m.keys, key)
	locked := m.locked
	m.mu.Unlock()
	if locked {
		return nil, apperrors.ErrLockNotAcquired
	}
	return func() error { return nil }, nil
}

// recordedKeys 返回已申请过的锁 key 快照。
func (m *mockLockProvider) recordedKeys() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.keys...)
}

// --- mockTurnRegistry ---

// mockTurnRegistry 内存版请求幂等登记。
type mockTurnRegistry struct {
	mu   sync.Mutex
	data map[string]string
}

func newMockTurnRegistry() *mockTurnRegistry {
	return &mockTurnRegistry{data: map[string]string{}}
}

func (m *mockTurnRegistry) Put(_ context.Context, key, value string, _ time.Duration) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.data[key] = value
	return nil
}

// PutIfAbsent 原子占位（对齐 Redis SET NX）：key 已存在返回 false。
func (m *mockTurnRegistry) PutIfAbsent(_ context.Context, key, value string, _ time.Duration) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.data[key]; ok {
		return false, nil
	}
	m.data[key] = value
	return true, nil
}

func (m *mockTurnRegistry) Lookup(_ context.Context, key string) (value string, found bool, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.data[key]
	return v, ok, nil
}

func (m *mockTurnRegistry) Delete(_ context.Context, key string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.data, key)
	return nil
}

// --- fakeRingStore ---
// 内存版 ringStore，语义对齐 Redis List（含负索引 LRange / LTrim）。
type fakeRingStore struct {
	mu    sync.Mutex
	lists map[string][]string
}

func newFakeRingStore() *fakeRingStore {
	return &fakeRingStore{lists: map[string][]string{}}
}

func (f *fakeRingStore) Append(_ context.Context, key, _, value string, sources []string,
	limit int64, _ time.Duration) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lists[key] = append(f.lists[key], value)
	list := f.lists[key]
	if len(list) > int(limit) {
		list = list[len(list)-int(limit):]
	}
	f.lists[key] = list
	f.lists[key+":sources"] = append(f.lists[key+":sources"], sources...)
	return nil
}

func (f *fakeRingStore) Sources(ctx context.Context, key string) ([]string, error) {
	return f.LRange(ctx, key+":sources", 0, -1)
}

func (f *fakeRingStore) LRange(_ context.Context, key string, start, stop int64) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	list := f.lists[key]
	n := int64(len(list))
	if n == 0 {
		return nil, nil
	}
	norm := func(i int64) int64 {
		if i < 0 {
			i += n
		}
		if i < 0 {
			i = 0
		}
		return i
	}
	s, e := norm(start), norm(stop)
	if e >= n {
		e = n - 1
	}
	if s > e {
		return nil, nil
	}
	return append([]string(nil), list[s:e+1]...), nil
}

func (f *fakeRingStore) Del(_ context.Context, keys ...string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, k := range keys {
		delete(f.lists, k)
	}
	return nil
}

func (f *fakeRingStore) length(key string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.lists[key])
}

// --- mockSSEWriter ---

// noopCrisisNotifier 空操作危机通知器（测试用，不实际入队）。
type noopCrisisNotifier struct{}

func (n *noopCrisisNotifier) NotifyCrisis(_ context.Context, _ int64) error { return nil }

type sseEvent struct {
	event string
	data  any
}

type mockSSEWriter struct {
	mu     sync.Mutex
	events []sseEvent
}

func (w *mockSSEWriter) Write(event string, data any) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.events = append(w.events, sseEvent{event: event, data: data})
	return nil
}

func (w *mockSSEWriter) hasEvent(event string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, e := range w.events {
		if e.event == event {
			return true
		}
	}
	return false
}

func (w *mockSSEWriter) tokenContent() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	var sb strings.Builder
	for _, e := range w.events {
		if e.event == EventToken {
			if s, ok := e.data.(string); ok {
				sb.WriteString(s)
			}
		}
	}
	return sb.String()
}

// resultPayload 解析 result 事件的权威结果。
func (w *mockSSEWriter) resultPayload(t *testing.T) turnResultPayload {
	t.Helper()
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, e := range w.events {
		if e.event != EventResult {
			continue
		}
		p, ok := e.data.(turnResultPayload)
		if !ok {
			t.Fatalf("result 事件 data 类型 = %T", e.data)
		}
		return p
	}
	t.Fatal("未找到 result 事件")
	return turnResultPayload{}
}

// answerText 返回正文修正事件（answer_replaced）的文本；无该事件时返回空串。
func (w *mockSSEWriter) answerText() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, e := range w.events {
		if e.event != EventAnswer {
			continue
		}
		if p, ok := e.data.(answerPayload); ok {
			return p.Text
		}
	}
	return ""
}

// noticeKinds 返回全部 notice 事件的 kind。
func (w *mockSSEWriter) noticeKinds() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	var out []string
	for _, e := range w.events {
		if e.event != EventNotice {
			continue
		}
		if p, ok := e.data.(noticePayload); ok {
			out = append(out, p.Kind)
		}
	}
	return out
}

// ============================================================================
// 测试辅助
// ============================================================================

func testGenerationBudget(context.Context) (int, error) {
	return constants.DefaultGenerationTokenBudget, nil
}

// newTestChatSendService 构造测试用 ChatSendService，所有依赖均为内存 mock。
func newTestChatSendService(
	t *testing.T,
	streamer *mockStreamer,
	knowledge *mockKnowledgeSearcher,
	conv *mockConversationPort,
	msg *mockMessagePort,
	crisis *mockCrisisPort,
) *ChatSendService {
	t.Helper()
	dept := &mockDeptResolver{dept: rag.Department{ID: 1, Name: "内科", IsActive: true}}
	safetyIn := rag.NewDefaultInputSafetyFilter(nil) // nil provider=默认关键词
	safetyOut := rag.NewDefaultOutputSafetyFilter(nil)
	locker := &mockLockProvider{}
	tx := mockTxRunner{}

	return NewChatSendService(
		dept, safetyIn, safetyOut, nil, &mockAssessor{}, &mockOutputReviewer{review: rag.OutputReview{BoundaryOK: true}}, knowledge,
		streamer,
		conv, msg, crisis, &noopCrisisNotifier{},
		locker, tx, nil, // ring=nil -> 匿名退化为单轮（无历史）
		nil, // turns=nil -> 不启用请求幂等（与修复前行为一致）
		nil, // promptProvider=nil -> 降级为代码默认人格 + 代码护栏
		testGenerationBudget,
		false,
	)
}

func newStreamInput(msg string) StreamInput {
	return StreamInput{Identity: identity.Identity{UserID: 100}, Message: msg}
}

func assertAppError(t *testing.T, err error, wantHTTP int, wantCode string) {
	t.Helper()
	if err == nil {
		t.Fatal("期望 error，实际 nil")
	}
	appErr, ok := err.(*apperrors.AppError)
	if !ok {
		t.Fatalf("期望 *AppError，实际 %T: %v", err, err)
	}
	if appErr.HTTP != wantHTTP {
		t.Errorf("期望 HTTP=%d，实际 %d", wantHTTP, appErr.HTTP)
	}
	if wantCode != "" && appErr.Code != wantCode {
		t.Errorf("期望 Code=%q，实际 %q", wantCode, appErr.Code)
	}
}

// Existing scenarios describe assembled drafts. Emit the two response shapes
// separately so the real service must bind the source ids to each point.
func phaseFixture(raw string, express bool) string {
	var d struct {
		Items []map[string]any `json:"items"`
	}
	if err := json.Unmarshal([]byte(raw), &d); err != nil {
		return raw
	}
	var points []map[string]any
	for _, it := range d.Items {
		claims, _ := it["claims"].([]any)
		for _, v := range claims {
			c := v.(map[string]any)
			points = append(points, map[string]any{"id": len(points) + 1, "text": c["text"]})
			c["focus"] = "要点"
			c["sources"] = c["refs"]
			delete(c, "text")
			delete(c, "refs")
		}
	}
	var result any = d
	if express {
		result = map[string]any{"points": points}
	}
	data, err := json.Marshal(result)
	if err != nil {
		panic(err)
	}
	return string(data)
}
