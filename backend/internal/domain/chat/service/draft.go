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
	State string
	Body  string
}

func (item *draftItem) UnmarshalJSON(data []byte) error {
	type wire draftItem
	return rag.DecodeDecision(string(data), (*wire)(item), []string{"state"}, "body")
}

type draftPlan struct {
	HistoryStart string        `json:"history_start"`
	Requests     []rag.Request `json:"requests"`
	Anchor       *rag.Anchor   `json:"anchor,omitempty"`
}

// 计划中的编号随补检和预算裁剪重映射。原始轮次记录不受这些变动影响。
func planForDraft(a rag.Assessment, pre, chunks []rag.Chunk) (string, error) {
	tasks := slices.Clone(a.Requests)
	for i, r := range tasks {
		tasks[i].Evidence = []int{}
		for _, n := range r.Evidence {
			orig := pre[n-1]
			j := slices.IndexFunc(chunks, func(c rag.Chunk) bool {
				return orig.ArticleID == c.ArticleID && orig.ArticleVersion == c.ArticleVersion &&
					orig.Index == c.Index && orig.ChunkID == c.ChunkID
			})
			if j >= 0 {
				tasks[i].Evidence = append(tasks[i].Evidence, j+1)
			}
		}
	}
	raw, err := json.Marshal(draftPlan{a.HistoryStart, tasks, a.Anchor})
	return string(raw), err
}

func (item draftItem) text(task rag.Request, anchor *rag.Anchor) (string, bool) {
	body := strings.TrimSpace(item.Body)
	switch item.State {
	case "answered", "conditional":
		if !citeMarkerRe.MatchString(body) || internalChannel.MatchString(body) || displayText(body) == "" ||
			(task.Conditional() && item.State != "conditional") {
			return "", false
		}
		if task.Purpose == "repeat" && (anchor == nil || displayText(body) != anchor.Quote) {
			return "", false
		}
		return body, true
	case "needs_context", "unsupported":
		return "", item.Body == ""
	}
	return "", false
}

// 不允许模型用无引文的自由文本描述资料缺口。部分作答按原问题的顺序合成后统一送审。
func assembleDraft(raw string, a rag.Assessment) (body, stop string) {
	var result struct{ Items []draftItem }
	err := rag.DecodeDecision(raw, &result, []string{"items"})
	if err != nil || len(result.Items) == 0 || len(result.Items) != len(a.Requests) {
		return "", constants.RejectReasonReviewRejected
	}
	var parts []string
	reason := constants.RejectReasonNoKnowledge
	hasBody := false
	for i, item := range result.Items {
		text, ok := item.text(a.Requests[i], a.Anchor)
		if !ok {
			return "", constants.RejectReasonReviewRejected
		}
		switch item.State {
		case "needs_context":
			reason = constants.RejectReasonClarify
			text = fmt.Sprintf("第%d项还需确认具体情况，暂时无法判断。", i+1)
		case "unsupported":
			text = fmt.Sprintf("第%d项在当前院内资料中没有足够依据。", i+1)
		default:
			hasBody = true
		}
		parts = append(parts, text)
	}
	if !hasBody {
		return "", reason
	}
	return strings.Join(parts, "\n\n"), ""
}

func candidateLog(chunks []rag.Chunk) slog.Attr {
	ids := make([]string, 0, len(chunks))
	for _, c := range chunks {
		ids = append(ids, c.ChunkID)
	}
	return slog.Any("chunk_ids", ids)
}
