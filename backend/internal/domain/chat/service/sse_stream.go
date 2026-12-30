package service

import (
	"github.com/google/uuid"

	"health-edu-rag/internal/domain/chat/entity"
	"health-edu-rag/internal/shared/rag"
)

// SSEWriter SSE 事件写入接口，由 handler 层实现（消费者定义在 service 端）。
// 完整正文、引用、危机等事件均通过 Write 推送并立即刷新。
type SSEWriter interface {
	Write(event string, data any) error
}

// donePayload SSE 流结束标记（spec §3.1：data 为字面量 [DONE]）。
func donePayload() string { return "[DONE]" }

// writeTurnResult 推送本轮权威结果：真实消息 ID、最终 result_code、拒答原因、最终引用。
// 前端据此替换本地乐观消息（含反馈目标 ID），不再按内容猜测或整页回拉。
func writeTurnResult(
	out SSEWriter, st *ragStreamState, resultCode, rejectReason string, refs []entity.Reference,
) error {
	if refs == nil {
		refs = []entity.Reference{}
	}
	return out.Write(EventResult, turnResultPayload{
		TurnID:             st.turnID.String(),
		UserMessageID:      uuidString(st.userMsgID),
		AssistantMessageID: uuidString(st.aiMsgID),
		ResultCode:         resultCode,
		RejectReason:       rejectReason,
		References:         refs,
	})
}

// 草稿仅在生成阶段存活，任何清理路径都不能取得草稿。
type ragStreamState struct {
	generationTokenBudget      int // 初稿和重写共用本轮快照。
	previousClarification      string
	historyStart               string
	display                    *rag.AssessTurn
	selectedSource             *entity.Reference
	recall                     []rag.Citation
	inherited                  []rag.Citation
	historySources             []entity.Reference
	turnID, userMsgID, aiMsgID uuid.UUID
	finalized                  bool
}
