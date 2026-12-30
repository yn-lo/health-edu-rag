package rag

import (
	"context"
	"errors"
	"slices"
)

// ReviewTask 只描述本轮的输出结构，不传递模型推测的问题、患者情况或安全结论。
type ReviewTask struct {
	QuestionTurn int    `json:"question_turn,omitempty"`
	ID           int    `json:"task_id"`
	Purpose      string `json:"purpose"`
	State        string `json:"state"`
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

// ReviewInput 使用原始患者窗口、已核实的指代与实际引用。复审只传问题类别，不复用旧稿编号。
type ReviewInput struct {
	Origins      []string      `json:"origins,omitempty"`
	HistoryStart string        `json:"history_start"`
	Selection    *Anchor       `json:"selected_display,omitempty"`
	Recheck      []string      `json:"recheck,omitempty"`
	Target       *AssessTurn   `json:"previous_display,omitempty"`
	SubjectTurns []int         `json:"subject_turns,omitempty"`
	PatientFacts []string      `json:"patient_facts,omitempty"`
	Question     string        `json:"current_question"`
	Tasks        []ReviewTask  `json:"tasks"`
	Answer       string        `json:"answer"`
	Claims       []ReviewClaim `json:"claims"`
	Evidence     []string      `json:"evidence"`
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
