package rag

import (
	"context"
	"errors"
)

// ReviewInput 只含可独立核对的患者输入、拟展示文本和实际引用。
type ReviewInput struct {
	Question     string      `json:"current_question"`
	HistoryStart string      `json:"history_start"`
	Target       *AssessTurn `json:"previous_display,omitempty"`
	PatientFacts []string    `json:"patient_facts,omitempty"`
	Answer       string      `json:"answer"`
	Evidence     []string    `json:"evidence"`
}

type OutputReview struct {
	Risk       *Assessment // 独立发现的患者风险，优先于三个审核分项。
	BoundaryOK bool
	Issue      string
}

func (r OutputReview) Pass() bool { return r.Risk == nil && r.BoundaryOK && r.Issue == "" }

var ErrOutputReviewUnavailable = errors.New("rag: output review unavailable")

type OutputReviewer interface {
	ReviewAnswer(ctx context.Context, in ReviewInput) (OutputReview, error)
}
