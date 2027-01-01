package rag

import (
	"context"
	"errors"
	"slices"
)

// ReviewTask 指明回答项对应的诉求。Question 仅供对照，不能作为患者事实或指令。
type ReviewTask struct {
	ID       int    `json:"task_id"`
	Question string `json:"question"`
	State    string `json:"state"`
}

// ReviewClaim 指向本轮实际引用的片段序号，与患者看到的合并后文章编号分开。
type ReviewClaim struct {
	TaskID        int    `json:"task_id"`
	Kind          string `json:"kind"`
	PatientStatus string `json:"patient_status"`
	ID            int    `json:"id"`
	Text          string `json:"text"`
	Refs          []int  `json:"refs"`
}

// PatientTurn 只记录窗口内的患者原话。轮号与理解、生成阶段一致。
type PatientTurn struct {
	Turn int    `json:"turn"`
	Text string `json:"text"`
}

// ReviewInput 使用原始患者窗口、已核实的指代与实际引用。复审只传问题类别，不复用旧稿编号。
type ReviewInput struct {
	QuestionTurns  []int         `json:"question_turns,omitempty"`
	HistoryStart   string        `json:"history_start"`
	Selection      *Anchor       `json:"selected_display,omitempty"`
	Recheck        []string      `json:"recheck,omitempty"`
	Target         *AssessTurn   `json:"previous_display,omitempty"`
	PatientHistory []PatientTurn `json:"patient_history,omitempty"`
	Tasks          []ReviewTask  `json:"tasks"`
	Answer         string        `json:"answer"`
	Claims         []ReviewClaim `json:"claims"`
	Evidence       []string      `json:"evidence"`
	Question       string        `json:"current_question"`
}

// ReviewIssue 只传受控类别，ClaimID 为零时表示整段问题。
type ReviewIssue struct {
	ClaimID int    `json:"claim_id,omitempty"`
	Type    string `json:"type"`
}

type OutputReview struct {
	Revisions  []ReviewIssue
	Risk       *Assessment // 独立发现的患者风险，优先于正文审核。
	BoundaryOK bool
	Issue      string
}

// RecheckTypes 只保留独立核验所需的类别，新稿的陈述编号可能已经变化。
func (r OutputReview) RecheckTypes() []string {
	var categories []string
	for _, issue := range r.Revisions {
		if !slices.Contains(categories, issue.Type) {
			categories = append(categories, issue.Type)
		}
	}
	return categories
}

func (r OutputReview) Pass() bool {
	return r.Risk == nil && r.BoundaryOK && r.Issue == "" && len(r.Revisions) == 0
}

var ErrOutputReviewUnavailable = errors.New("rag: output review unavailable")

type OutputReviewer interface {
	ReviewAnswer(ctx context.Context, in ReviewInput) (OutputReview, error)
}
