package service

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"health-edu-rag/internal/domain/chat/entity"
	"health-edu-rag/internal/shared/constants"
	"health-edu-rag/internal/shared/rag"
)

//go:embed draft.schema.json
var draftSchema string

type draftItem struct {
	TaskID        int `json:"-"`
	Question      string
	Missing       string
	Progress      bool
	PatientStatus string `json:"patient_status"`
	State         string
	Claims        []draftClaim
}

func (item *draftItem) UnmarshalJSON(data []byte) error {
	type wire draftItem
	return decodeDraftItem(data, (*wire)(item))
}

func decodeDraftItem(data []byte, target any) error {
	var tag struct{ State string }
	if err := json.Unmarshal(data, &tag); err != nil {
		return err
	}
	if tag.State == "needs_context" {
		return rag.DecodeDecision(string(data), target, []string{"question", "state", "missing", "progress"})
	}
	return rag.DecodeDecision(string(data), target, []string{"question", "state", "patient_status", "claims"})
}

type draftClaim struct {
	Kind string `json:"kind"`
	Text string `json:"text"`
	Refs []int  `json:"refs"`
}

func (claim *draftClaim) UnmarshalJSON(data []byte) error {
	type wire draftClaim
	return rag.DecodeDecision(string(data), (*wire)(claim), []string{"kind", "text", "refs"})
}

const layoutCorrection = "\n重新按本轮原话组织 1 至 10 个回答项。列举时每条单独用 list_item，focus 只写主题，片段号只填 sources。"

const revisionPrompt = `
revision 是未通过的旧稿及问题类型，只供定位问题，不能作为依据。claim_id 按旧稿内要点顺序从 1 起计。` +
	`旧稿的 refs 是原始切片索引，不是本次资料号，禁止照搬。根据本轮原话重新选取适用的最小充分证据；缺口保留，仍然只输出选证结果。`

type revision struct {
	Draft  json.RawMessage   `json:"draft"`
	Issues []rag.ReviewIssue `json:"issues"`
}

// 患者原话已在带轮号的历史中。生成只接收定位，不接收检索改写或预设任务。
type draftContext struct {
	Revision      *revision   `json:"revision,omitempty"`
	HistoryStart  string      `json:"history_start"`
	QuestionTurns []int       `json:"question_turns,omitempty"`
	Anchor        *rag.Anchor `json:"anchor,omitempty"`
	Display       string      `json:"display,omitempty"`
}

func contextForDraft(a rag.Assessment, fix *revision) (string, error) {
	raw, err := json.Marshal(draftContext{
		Revision: fix, HistoryStart: a.HistoryStart,
		QuestionTurns: a.QuestionTurns, Anchor: a.Anchor, Display: a.Display,
	})
	return string(raw), err
}

// 两类纠正共用原始窗口和候选资料，不重新取证或延长生成时限。
type draftRetry struct {
	budget   int
	question string
	history  []*entity.Message
	chunks   []rag.Chunk
}

func (r draftRetry) correctLayout(attempt int, draft boundDraft, prompt, hints string) bool {
	return draft.invalidLayout && attempt == 1 && r.fits(prompt+layoutCorrection, hints)
}

func (r draftRetry) fits(prompt, hints string) bool {
	return generationBudget(r.budget, prompt+hints, r.question) >=
		generationHistoryCost(r.history)+evidenceCost(r.chunks)
}

func (r draftRetry) revisionContext(attempt int, prompt string, a rag.Assessment,
	body string, v rag.OutputReview) (string, error) {
	if a.Display == "repeat" || attempt != 1 || len(v.Revisions) == 0 {
		return "", nil
	}
	hints, err := contextForDraft(a, &revision{Draft: json.RawMessage(body), Issues: v.Revisions})
	if err != nil {
		return "", err
	}
	if !r.fits(prompt+revisionPrompt, hints) {
		return "", nil
	}
	return hints, nil
}

type boundDraft struct {
	tasks         []rag.ReviewTask
	invalidLayout bool
	listCount     int
	missing       string
	progress      bool
	body          string
	claims        []rag.ReviewClaim
	used          []rag.Chunk
}

// 模型只选片段，引用标记及送审序号由服务端生成。未引用的候选不进入审核。
func (d *boundDraft) bind(item draftItem, chunks []rag.Chunk, indices map[int]int) (string, bool) {
	var lines []string
	for _, c := range item.Claims {
		text := strings.TrimSpace(c.Text)
		if text == "" || internalChannel.MatchString(text) || len(c.Refs) == 0 {
			return "", false
		}
		claim := rag.ReviewClaim{ID: len(d.claims) + 1, TaskID: item.TaskID,
			Text: text, Kind: c.Kind, PatientStatus: item.PatientStatus}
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
		if c.Kind == "list_item" {
			d.listCount++
			text = fmt.Sprintf("%d. %s", d.listCount, text)
		}
		d.claims = append(d.claims, claim)
		lines = append(lines, text)
	}
	return strings.Join(lines, "\n"), len(lines) > 0
}

// 个人能否做只允许说明一条适用条件，模型不能再附加许可。
func (item draftItem) valid() bool {
	const maxQuestionRunes = 100
	if strings.TrimSpace(item.Question) == "" || utf8.RuneCountInString(item.Question) > maxQuestionRunes ||
		strings.ContainsAny(item.Question, "\r\n") || internalChannel.MatchString(item.Question) {
		return false
	}
	switch item.State {
	case "answered":
		return item.PatientStatus == "not_applicable" &&
			!slices.ContainsFunc(item.Claims, func(c draftClaim) bool {
				return c.Kind != "fact" && c.Kind != "list_item"
			})
	case "conditional":
		return len(item.Claims) == 1 && item.Claims[0].Kind == "prerequisite" &&
			slices.Contains([]string{"met", "unmet", "unknown"}, item.PatientStatus)
	case "needs_context":
		return slices.Contains([]string{"procedure", "stage", "time", "department", "condition"},
			item.Missing)
	case "unsupported":
		return len(item.Claims) == 0 && item.PatientStatus == "not_applicable"
	default:
		return false
	}
}

func (d *boundDraft) answerItem(item draftItem, chunks []rag.Chunk,
	indices map[int]int) (string, bool) {
	switch item.State {
	case "needs_context":
		if d.missing == "" {
			d.missing, d.progress = item.Missing, item.Progress
		}
		return fmt.Sprintf("您问的第%d个问题还需确认具体情况，暂时无法判断。", item.TaskID), true
	case "unsupported":
		return fmt.Sprintf("关于您问的第%d个问题，当前院内资料中没有足够依据。", item.TaskID), true
	}
	text, ok := d.bind(item, chunks, indices)
	if !ok {
		return "", false
	}
	if item.PatientStatus == "unknown" || item.PatientStatus == "unmet" {
		text += "\n请先与负责您的医护人员确认是否符合上述条件。"
	}
	return text, true
}

// 引用和编号由服务端生成。多项列举只去掉与展示顺序一致的重复序号，逐字复述保留原排版。
func (item draftItem) normalizeLayout(display string, number int) bool {
	for i, c := range item.Claims {
		if strings.Contains(c.Text, "[资料") {
			return false
		}
		if display == "repeat" {
			continue
		}
		text := strings.TrimSpace(c.Text)
		if strings.ContainsAny(text, "\r\n") {
			return false
		}
		if c.Kind == "list_item" {
			number++
			if m := listLine.FindStringSubmatch(text); len(item.Claims) > 1 &&
				m != nil && m[1] == strconv.Itoa(number) {
				text = m[2]
				item.Claims[i].Text = text
			}
		}
		if listLine.MatchString(text) {
			return false
		}
	}
	return true
}

func assembleDraft(raw string, a rag.Assessment, chunks []rag.Chunk) (draft boundDraft, stop string) {
	var result struct{ Items []draftItem }
	err := rag.DecodeDecision(raw, &result, []string{"items"})
	if err != nil {
		return boundDraft{}, constants.RejectReasonReviewRejected
	}
	return bindDraft(result.Items, a, chunks)
}

func bindDraft(items []draftItem, a rag.Assessment, chunks []rag.Chunk) (draft boundDraft, stop string) {
	const maxItems = 10
	if len(items) < 1 || len(items) > maxItems {
		return boundDraft{invalidLayout: true}, constants.RejectReasonReviewRejected
	}
	var parts []string
	indices := map[int]int{}
	for i, item := range items {
		if !item.normalizeLayout(a.Display, draft.listCount) {
			return boundDraft{invalidLayout: true}, constants.RejectReasonReviewRejected
		}
		item.TaskID = i + 1
		if !item.valid() {
			return boundDraft{}, constants.RejectReasonReviewRejected
		}
		draft.tasks = append(draft.tasks, rag.ReviewTask{
			ID: item.TaskID, Question: item.Question, State: item.State,
		})
		text, ok := draft.answerItem(item, chunks, indices)
		if !ok {
			return boundDraft{}, constants.RejectReasonReviewRejected
		}
		parts = append(parts, text)
	}
	if len(draft.claims) == 0 {
		if draft.missing != "" {
			return draft, constants.RejectReasonClarify
		}
		return draft, constants.RejectReasonNoKnowledge
	}
	draft.body = strings.Join(parts, "\n\n")
	if a.Display == "repeat" && (a.Anchor == nil || displayText(draft.body) != a.Anchor.Quote) {
		return boundDraft{}, constants.RejectReasonReviewRejected
	}
	return draft, ""
}

func candidateLog(chunks []rag.Chunk) slog.Attr {
	ids := make([]string, 0, len(chunks))
	for _, c := range chunks {
		ids = append(ids, c.ChunkID)
	}
	return slog.Any("chunk_ids", ids)
}
