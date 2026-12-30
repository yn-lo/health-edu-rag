// Package service 聊天域.
package service

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"health-edu-rag/internal/domain/chat/entity"
	"health-edu-rag/internal/shared/constants"
	"health-edu-rag/internal/shared/rag"
)

// anonymousContextTTL 匿名会话上下文在 Redis 中的保留时长。TTL 自动过期，无需清理任务。
const anonymousContextTTL = 12 * time.Hour

// ringStore 匿名会话的瞬态消息环存取能力（消费者定义，ISP）。*redis.RingStore 实现此接口。
type ringStore interface {
	Append(ctx context.Context, key, deptKey, value string, sources []string, limit int64, ttl time.Duration) error
	Sources(ctx context.Context, key string) ([]string, error)
	LRange(ctx context.Context, key string, start, stop int64) ([]string, error)
	Del(ctx context.Context, keys ...string) error
}

// TurnMessages 本轮的两条消息（幂等重放用）：user 与 assistant。
// Assistant 为 nil 或 ResultCode 为空表示本轮尚未产生终态。
type TurnMessages struct {
	User      *entity.Message
	Assistant *entity.Message
}

// TurnWrite 本轮写入参数：本轮用户消息 + 轮次标识（+ DB 场景的科室锁定）。
// 同一轮的 user / assistant 消息共享同 TurnID，用于幂等重放与按轮聚合。
type TurnWrite struct {
	UserMessageID, PlaceholderID uuid.UUID // 事后发现危机时复用本轮已有消息 ID。
	EventOnly                    bool      // 资料失效时仅创建危机事件，不向会话写入消息。
	Content                      string
	TurnID                       uuid.UUID
	DeptID                       *int64
}

// SessionStore 统一会话持久化能力。认证会话由 DB 实现，匿名会话由 Redis 瞬态环实现。
// RAG 链条只依赖 Session/Store，不感知用户身份——认证与匿名的差异收敛到 Store 实现内部。
type SessionStore interface {
	Sources(ctx context.Context) ([]entity.Reference, error)
	// History 返回最近 turns 轮消息（时间升序）。excludeID 非 nil 时排除该消息
	// （当前用户消息已先行持久化，不排除会导致 LLM 上下文出现重复提问）。
	History(ctx context.Context, turns int, excludeID *uuid.UUID) ([]*entity.Message, error)
	// SaveUserAndPlaceholder 原子创建本轮的用户消息与 assistant 占位消息（同一事务），
	// 返回用户消息与占位消息 ID。占位消息使每个失败出口都有终态可写，不留下孤立 user 消息。
	SaveUserAndPlaceholder(ctx context.Context, in TurnWrite) (*entity.Message, uuid.UUID, error)
	// FinalizeAssistant 用最终内容更新 assistant 消息（拒答 / 输出安全审查后 / 中断清理路径）。
	// id 为占位消息 ID；turnID 为本轮标识（DB 实现占位行已含 turn_id，匿名实现据此标注新写入的条目）。
	// rejectReason 为结构化拒答/未作答原因（正常回答为空串，取值见 constants.RejectReason*）。
	FinalizeAssistant(
		ctx context.Context, id, turnID uuid.UUID, content, resultCode, rejectReason string,
		refs []entity.Reference,
	) error
	// SetAssistantPromptMeta 记录生成该答案时生效的系统提示词模板（ID/Version）。
	// 0/0 表示无 DB 模板（使用代码内置默认人格）。只用于事后复盘，失败不得阻断回答。
	SetAssistantPromptMeta(ctx context.Context, id uuid.UUID, templateID int64, version int) error
	// TurnByID 按轮次取本轮消息（幂等重放用）；无记录返回 (nil, nil)。
	TurnByID(ctx context.Context, turnID uuid.UUID) (*TurnMessages, error)
	// PersistCrisis 命中危机时的持久化 + 医护通知。认证实现落库并通知；匿名实现为空操作。
	// 返回本轮 user / assistant 消息 ID（匿名为 uuid.Nil），供权威结果事件回传前端。
	PersistCrisis(
		ctx context.Context, patientID int64, in TurnWrite, c *rag.Crisis, reply string,
	) (userMsgID, assistantMsgID uuid.UUID, err error)
}

// Session 一次 RAG 流式请求的会话载体，统一认证 / 匿名两类会话。
// 链条只认识 Session：会话标识、检索科室、持久化均由 Session 承载，不出现身份分支。
type Session struct {
	SID      string // 会话标识：DB 场景为 conversation.ID；匿名场景为 device 派生 uuid。
	DeptID   *int64 // 检索科室范围；nil 表示不限科室。
	DeptName string // 科室名（会话理解的语境提示）；空表示不限科室/未知。
	store    SessionStore
}

// ID 返回会话标识（用于 conversation SSE 事件回传，供前端续传与会话列表）。
func (s *Session) ID() string { return s.SID }

// --- DB 会话 Store（认证用户） ---

// dbSessionStore 会话持久化的 DB 实现，包装既有 repos/tx，保持与原认证路径一致的事务边界与行为。
type dbSessionStore struct {
	conv           ConversationPort
	msg            MessagePort
	crisis         CrisisPort
	crisisNotifier CrisisNotifier
	tx             TxRunner
	convEntity     *entity.Conversation
}

// newDBSessionStore 构造 DB store。convEntity 为当前会话（含 ID / 锁定科室）。
func newDBSessionStore(
	conv ConversationPort, msg MessagePort, crisis CrisisPort, crisisNotifier CrisisNotifier,
	tx TxRunner, convEntity *entity.Conversation,
) *dbSessionStore {
	return &dbSessionStore{
		conv: conv, msg: msg, crisis: crisis, crisisNotifier: crisisNotifier,
		tx: tx, convEntity: convEntity,
	}
}

func (d *dbSessionStore) Sources(ctx context.Context) ([]entity.Reference, error) {
	return d.msg.ConversationSources(ctx, d.convEntity.ID)
}

func (d *dbSessionStore) History(ctx context.Context, turns int, excludeID *uuid.UUID) ([]*entity.Message, error) {
	return d.msg.GetRecentHistory(ctx, d.convEntity.ID, turns, excludeID)
}

// SaveUserAndPlaceholder 在**同一事务**内写入用户消息与 assistant 占位消息。
// 本轮自创建起即为 user + assistant 一对，后续任一出口（拒答 / 中断清理 / finalize）
// 只需更新占位，不会留下孤立 user 消息，也不会出现"用户消息已落库但回答终态缺失"。
func (d *dbSessionStore) SaveUserAndPlaceholder(
	ctx context.Context, in TurnWrite,
) (*entity.Message, uuid.UUID, error) {
	lockDept := d.pendingLockDept(in.DeptID)
	var userMsg *entity.Message
	var placeholderID uuid.UUID
	err := d.tx.WithTx(ctx, func(ctx context.Context) error {
		m, err := d.saveUserInTx(ctx, in.Content, in.TurnID, lockDept)
		if err != nil {
			return err
		}
		userMsg = m
		ph, err := d.msg.SaveAssistantPlaceholder(ctx, d.convEntity.ID, in.TurnID)
		if err != nil {
			return err
		}
		placeholderID = ph.ID
		return nil
	})
	if err != nil {
		return nil, uuid.Nil, err
	}
	if lockDept != nil {
		d.convEntity.LockedDeptID = lockDept
	}
	return userMsg, placeholderID, nil
}

// pendingLockDept 会话未锁定时，仅当明确选择具体科室（>0）才需要锁定；nil/0 视为"全部科室"。
func (d *dbSessionStore) pendingLockDept(deptID *int64) *int64 {
	if d.convEntity.LockedDeptID == nil && deptID != nil && *deptID > 0 {
		return deptID
	}
	return nil
}

// saveUserInTx 在调用方事务内完成科室锁定 + 用户消息落库 + 标题 + 活跃时间。
func (d *dbSessionStore) saveUserInTx(
	ctx context.Context, content string, turnID uuid.UUID, lockDept *int64,
) (*entity.Message, error) {
	id := d.convEntity.ID
	if lockDept != nil {
		if err := d.conv.LockDept(ctx, id, *lockDept); err != nil {
			return nil, err
		}
	}
	msg, err := d.msg.SaveUserMessage(ctx, id, turnID, content)
	if err != nil {
		return nil, err
	}
	if err := d.conv.UpdateTitleIfEmpty(ctx, id, truncateTitle(content)); err != nil {
		return nil, err
	}
	if err := d.conv.TouchLastMessageAt(ctx, id); err != nil {
		return nil, err
	}
	return msg, nil
}

func (d *dbSessionStore) FinalizeAssistant(
	ctx context.Context, id, _ uuid.UUID, content, resultCode, rejectReason string, refs []entity.Reference,
) error {
	return d.msg.FinalizeAssistant(ctx, id, content, resultCode, rejectReason, refs)
}

// SetAssistantPromptMeta DB 实现：写入占位行的提示词溯源列。
func (d *dbSessionStore) SetAssistantPromptMeta(
	ctx context.Context, id uuid.UUID, templateID int64, version int,
) error {
	return d.msg.SetAssistantPromptMeta(ctx, id, templateID, version)
}

// TurnByID 按轮次取本轮消息（幂等重放定位结果）。
func (d *dbSessionStore) TurnByID(ctx context.Context, turnID uuid.UUID) (*TurnMessages, error) {
	msgs, err := d.msg.ListByTurn(ctx, d.convEntity.ID, turnID)
	if err != nil {
		return nil, err
	}
	if len(msgs) == 0 {
		return nil, nil
	}
	return splitTurn(msgs), nil
}

// splitTurn 把本轮消息拆成 user / assistant（列表按时间升序，取各自的最后一条）。
func splitTurn(msgs []*entity.Message) *TurnMessages {
	out := &TurnMessages{}
	for _, m := range msgs {
		switch m.Role {
		case constants.MessageRoleUser:
			out.User = m
		case constants.MessageRoleAssistant:
			out.Assistant = m
		}
	}
	return out
}

// PersistCrisis 落库用户消息 + 危机事件 + assistant 危机回复（同一事务，含一次性重试）+ 医护通知。
// 返回本轮 user / assistant 消息 ID，供权威结果事件回传前端。
func (d *dbSessionStore) PersistCrisis(
	ctx context.Context, patientID int64, in TurnWrite, c *rag.Crisis, reply string,
) (userMsgID, assistantMsgID uuid.UUID, err error) {
	// crisis 事件高价值（医护端需感知），瞬时 DB 故障不应静默漏报：有界重试 1 次；ctx 取消不重试。
	const crisisPersistRetries = 1
	var crisisEventID int64
	// 危机轮同样需要锁定科室：否则首轮即自伤（尚未选科室/前端异步加载中）的会话保持
	// locked_dept_id=NULL，通知只会投给超管，责任科室医护不可见（P1 漏接单）。
	lockDept := d.pendingLockDept(in.DeptID)
	persist := func(ctx context.Context) error {
		return d.tx.WithTx(ctx, func(ctx context.Context) error {
			e := &entity.CrisisEvent{
				PatientID:        patientID,
				ConversationID:   d.convEntity.ID,
				TriggeredContent: in.Content,
				MatchedKeywords:  c.Keywords,
				Level:            c.Level,
			}
			if !in.EventOnly {
				userMsgID = in.UserMessageID
				if userMsgID == uuid.Nil {
					userMsg, err := d.saveUserInTx(ctx, in.Content, in.TurnID, lockDept)
					if err != nil {
						return err
					}
					userMsgID = userMsg.ID
				}
				e.MessageID = &userMsgID
			}
			ceID, cerr := d.crisis.Create(ctx, e)
			if cerr != nil {
				return cerr
			}
			crisisEventID = ceID
			if in.EventOnly {
				return nil
			}
			if in.PlaceholderID != uuid.Nil {
				assistantMsgID = in.PlaceholderID
				return d.msg.FinalizeAssistant(ctx, assistantMsgID, reply, constants.ResultCrisis, "", nil)
			}
			aiMsg, serr := d.msg.SaveAssistant(ctx, d.convEntity.ID, reply, constants.ResultCrisis, nil, in.TurnID)
			if serr != nil {
				return serr
			}
			assistantMsgID = aiMsg.ID
			return nil
		})
	}
	err = persist(ctx)
	for retried := 0; err != nil && retried < crisisPersistRetries && ctx.Err() == nil; retried++ {
		slog.WarnContext(ctx, "chat crisis persistence failed once, retrying",
			"attempt", retried+1, "patient_id", patientID, "conversation_id", d.convEntity.ID, "err", err)
		err = persist(ctx)
	}
	if err != nil {
		slog.ErrorContext(ctx, "chat crisis persistence failed, still pushing hotline",
			"patient_id", patientID, "conversation_id", d.convEntity.ID,
			"keywords", c.Keywords, "err", err)
		return uuid.Nil, uuid.Nil, err
	}
	if lockDept != nil && !in.EventOnly {
		d.convEntity.LockedDeptID = lockDept
	}
	slog.InfoContext(ctx, "chat crisis event created",
		"event_id", crisisEventID, "patient_id", patientID, "conversation_id", d.convEntity.ID, "keywords", c.Keywords)
	// 主动通知：入队 asynq 任务，worker 落库站内通知给 DEPT_ADMIN（fire-and-forget，不阻断 SSE 流）
	if nerr := d.crisisNotifier.NotifyCrisis(ctx, crisisEventID); nerr != nil {
		slog.ErrorContext(ctx, "chat crisis notify enqueue failed", "event_id", crisisEventID, "err", nerr)
	}
	return userMsgID, assistantMsgID, nil
}

// --- 匿名会话 Store（Redis 瞬态环） ---

// anonymousMaxMessages 匿名会话环保留的最大消息条数（有界，防止长会话无限增长）。
// 约为单次生成所需历史上限（HistoryTurns*2）的两倍，留出排除当前消息与并发写入的余量。
const anonymousMaxMessages = constants.HistoryTurns * 4

// anonRingKey 匿名会话环 key：以设备标识 + 会话 ID 命名空间隔离，
// 同设备可有多个会话（"新对话"不再复用旧上下文），跨设备携带他人会话 ID 也读不到内容。
func anonRingKey(deviceID, sid string) string {
	return "chat_anon:" + deviceID + ":" + sid
}

// memSessionStore 会话持久化的 Redis 瞬态实现，支撑匿名用户多轮上下文（TTL 自动过期）。
type memSessionStore struct {
	ring       ringStore
	newSession bool
	deptKey    string
	key        string // 匿名会话环 key（设备命名空间 + 会话 ID）。
}

func newMemSessionStore(ring ringStore, deviceID, sid string) *memSessionStore {
	return &memSessionStore{ring: ring, key: anonRingKey(deviceID, sid), deptKey: anonDeptKey(deviceID, sid)}
}

func (m *memSessionStore) History(ctx context.Context, turns int, excludeID *uuid.UUID) ([]*entity.Message, error) {
	if m.ring == nil {
		return nil, nil
	}
	// 只读尾部若干条（而非 0~-1 全量）：环本身有界，且避免长会话把整个列表拉回应用层。
	// 多读 1 条——当前轮用户消息已在环尾，排除后仍能取满 turns*2 条。
	start := int64(-(turns*2 + 1))
	if turns <= 0 {
		start = -int64(anonymousMaxMessages)
	}
	raw, err := m.ring.LRange(ctx, m.key, start, -1)
	if err != nil {
		return nil, fmt.Errorf("anon history lrange: %w", err)
	}
	msgs := make([]*entity.Message, 0, len(raw))
	for _, s := range raw {
		var mf entity.Message
		if jerr := json.Unmarshal([]byte(s), &mf); jerr != nil {
			return nil, fmt.Errorf("decode anonymous history: %w", jerr)
		}
		if excludeID != nil && mf.ID == *excludeID {
			continue
		}
		msgs = append(msgs, &mf)
	}
	if turns <= 0 || len(msgs) <= turns*2 {
		return msgs, nil
	}
	return msgs[len(msgs)-turns*2:], nil
}

// SaveUserAndPlaceholder 匿名实现：用户消息入环，占位消息只在内存中占位（不写入环）。
// 最终内容由 FinalizeAssistant 落环，因此中断路径不会在匿名上下文里留下空占位。
func (m *memSessionStore) SaveUserAndPlaceholder(
	ctx context.Context, in TurnWrite,
) (*entity.Message, uuid.UUID, error) {
	mf := &entity.Message{
		ID:        uuid.New(),
		TurnID:    in.TurnID,
		Role:      constants.MessageRoleUser,
		Content:   in.Content,
		CreatedAt: time.Now(),
	}
	if err := m.push(ctx, mf); err != nil {
		return nil, uuid.Nil, err
	}
	return mf, uuid.New(), nil
}

// TurnByID 匿名实现：在环内查找本轮消息（幂等重放定位结果）。
// 未 finalize 的轮次在环里只有 user 条目 → Assistant 为 nil，调用方据此判"生成中"。
func (m *memSessionStore) TurnByID(ctx context.Context, turnID uuid.UUID) (*TurnMessages, error) {
	if m.ring == nil || turnID == uuid.Nil {
		return nil, nil
	}
	raw, err := m.ring.LRange(ctx, m.key, -int64(anonymousMaxMessages), -1)
	if err != nil {
		return nil, fmt.Errorf("anon turn lookup: %w", err)
	}
	msgs := make([]*entity.Message, 0, len(raw))
	for _, s := range raw {
		var mf entity.Message
		if jerr := json.Unmarshal([]byte(s), &mf); jerr != nil {
			return nil, fmt.Errorf("decode anonymous turn: %w", jerr)
		}
		if mf.TurnID == turnID {
			msg := mf
			msgs = append(msgs, &msg)
		}
	}
	if len(msgs) == 0 {
		return nil, nil
	}
	return splitTurn(msgs), nil
}

// FinalizeAssistant 匿名实现：把最终内容作为一条新的 assistant 消息写入环（占位未入环）。
func (m *memSessionStore) FinalizeAssistant(
	ctx context.Context, id, turnID uuid.UUID, content, resultCode, rejectReason string, refs []entity.Reference,
) error {
	return m.push(ctx, &entity.Message{
		ID: id, SafetyChecked: true,
		TurnID:           turnID,
		Role:             constants.MessageRoleAssistant,
		Content:          content,
		ResultCode:       resultCode,
		RejectReason:     rejectReason,
		ReferencedChunks: refs,
		CreatedAt:        time.Now(),
	})
}

// SetAssistantPromptMeta 匿名实现：空操作。
// 匿名会话不落库、不承担科室级承诺，没有复盘需求；溯源只对认证会话有价值。
func (m *memSessionStore) SetAssistantPromptMeta(
	context.Context, uuid.UUID, int64, int,
) error {
	return nil
}

// PersistCrisis 匿名实现：不汇报、不记录、不通知医护，返回零值 ID。
// 必须与 AnonymousCrisisNote（"不会转交医护人员，也不会留下记录"）保持一致：
// 即使写入的是 12h 瞬态 Redis 环，也属于"留下记录"，与对患者的承诺冲突。
func (m *memSessionStore) PersistCrisis(
	context.Context, int64, TurnWrite, *rag.Crisis, string,
) (userMsgID, assistantMsgID uuid.UUID, err error) {
	return uuid.Nil, uuid.Nil, nil
}

// Sources 读取独立于消息环的全会话版本集合。缺少索引的匿名会话不能安全恢复。
func (m *memSessionStore) Sources(ctx context.Context) ([]entity.Reference, error) {
	if m.ring == nil {
		return nil, errSessionExpired
	}
	values, err := m.ring.Sources(ctx, m.key)
	if err != nil {
		return nil, fmt.Errorf("load anonymous sources: %w", err)
	}
	if !slices.Contains(values, "") {
		return nil, errSessionExpired
	}
	refs := make([]entity.Reference, 0, len(values))
	for _, value := range values {
		if value == "" {
			continue
		}
		id, v, _ := strings.Cut(value, ":")
		version, err := strconv.Atoi(v)
		if err != nil {
			return nil, fmt.Errorf("decode anonymous source version: %w", err)
		}
		refs = append(refs, entity.Reference{ArticleID: id, ArticleVersion: version})
	}
	return refs, nil
}

func (m *memSessionStore) push(ctx context.Context, mf *entity.Message) error {
	if m.ring == nil {
		return nil
	}
	data, err := json.Marshal(mf)
	if err != nil {
		return err
	}
	// 只有新会话写入初始标记。旧会话即使收到本地急症指引，也不能重建不完整的索引。
	var sources []string
	if m.newSession {
		sources = append(sources, "")
	}
	for _, ref := range mf.ReferencedChunks {
		sources = append(sources, ref.ArticleID+":"+strconv.Itoa(ref.ArticleVersion))
	}
	if mf.ResultCode == constants.ResultAnswered && len(mf.ReferencedChunks) == 0 {
		sources = append(sources, ":0")
	}
	return m.ring.Append(ctx, m.key, m.deptKey, string(data), sources, anonymousMaxMessages, anonymousContextTTL)
}
