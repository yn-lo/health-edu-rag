package service

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"strings"

	"health-edu-rag/internal/shared/constants"
	"health-edu-rag/internal/shared/rag"
)

type draftItem struct {
	State  string
	Claims []draftClaim
}

func (item *draftItem) UnmarshalJSON(data []byte) error {
	type wire draftItem
	return rag.DecodeDecision(string(data), (*wire)(item), []string{"state"}, "claims")
}

type draftClaim struct {
	Text string `json:"text"`
	Refs []int  `json:"refs"`
}

func (claim *draftClaim) UnmarshalJSON(data []byte) error {
	type wire draftClaim
	return rag.DecodeDecision(string(data), (*wire)(claim), []string{"text", "refs"})
}

type draftPlan struct {
	HistoryStart string        `json:"history_start"`
	Requests     []rag.Request `json:"requests"`
	Anchor       *rag.Anchor   `json:"anchor,omitempty"`
}

func planForDraft(a rag.Assessment) (string, error) {
	raw, err := json.Marshal(draftPlan{a.HistoryStart, a.Requests, a.Anchor})
	return string(raw), err
}

type boundDraft struct {
	body   string
	claims []rag.ReviewClaim
	used   []rag.Chunk
}

// 模型只选片段，引用标记及送审序号由服务端生成。未引用的候选不进入审核。
func (d *boundDraft) bind(item draftItem, chunks []rag.Chunk, indices map[int]int) (string, bool) {
	var lines []string
	for _, c := range item.Claims {
		text := strings.TrimSpace(c.Text)
		if text == "" || strings.Contains(text, "[资料") || internalChannel.MatchString(text) || len(c.Refs) == 0 {
			return "", false
		}
		claim := rag.ReviewClaim{ID: len(d.claims) + 1, Text: text}
		for _, n := range c.Refs {
			if n < 1 || n > len(chunks) {
				return "", false
			}
			if indices[n] == 0 {
				d.used = append(d.used, chunks[n-1])
				indices[n] = len(d.used)
			}
			id := indices[n]
			if slices.Contains(claim.Refs, id) {
				return "", false
			}
			claim.Refs = append(claim.Refs, id)
			text += fmt.Sprintf("[资料%d]", id)
		}
		d.claims = append(d.claims, claim)
		lines = append(lines, text)
	}
	return strings.Join(lines, "\n"), len(lines) > 0
}

func (item draftItem) matches(task rag.Request, anchor *rag.Anchor, text string) bool {
	if task.Conditional() {
		return item.State == "conditional"
	}
	return task.Purpose != "repeat" || anchor != nil && displayText(text) == anchor.Quote
}

func assembleDraft(raw string, a rag.Assessment, chunks []rag.Chunk) (draft boundDraft, stop string) {
	var result struct{ Items []draftItem }
	err := rag.DecodeDecision(raw, &result, []string{"items"})
	if err != nil || len(result.Items) == 0 || len(result.Items) != len(a.Requests) {
		return boundDraft{}, constants.RejectReasonReviewRejected
	}
	var parts []string
	indices := map[int]int{}
	reason := constants.RejectReasonNoKnowledge
	for i, item := range result.Items {
		task := a.Requests[i]
		var text string
		switch item.State {
		case "answered", "conditional":
			var ok bool
			text, ok = draft.bind(item, chunks, indices)
			if !ok || !item.matches(task, a.Anchor, text) {
				return boundDraft{}, constants.RejectReasonReviewRejected
			}
		case "needs_context", "unsupported":
			if len(item.Claims) > 0 {
				return boundDraft{}, constants.RejectReasonReviewRejected
			}
			if item.State == "needs_context" {
				reason = constants.RejectReasonClarify
				text = fmt.Sprintf("第%d项还需确认具体情况，暂时无法判断。", i+1)
			} else {
				text = fmt.Sprintf("第%d项在当前院内资料中没有足够依据。", i+1)
			}
		default:
			return boundDraft{}, constants.RejectReasonReviewRejected
		}
		parts = append(parts, text)
	}
	if len(draft.claims) == 0 {
		return boundDraft{}, reason
	}
	draft.body = strings.Join(parts, "\n\n")
	return draft, ""
}

func candidateLog(chunks []rag.Chunk) slog.Attr {
	ids := make([]string, 0, len(chunks))
	for _, c := range chunks {
		ids = append(ids, c.ChunkID)
	}
	return slog.Any("chunk_ids", ids)
}
