package rag

import (
	"context"
	"errors"
)

// Claim 的 Source 是本次检索片段序号。Citation 才是展示的文章编号。
type Claim struct {
	Quote    string `json:"quote"`
	Need     int    `json:"need"`
	Text     string `json:"text"`
	Source   int    `json:"source"`
	Citation int    `json:"citation"`
}

// ReviewInput 不含匹配模型的判定、审核意见或重试提示。
type ReviewInput struct {
	Question         string
	Dept             string
	History          []AssessTurn
	ResolvedQuestion string
	Task             string
	Subject          string
	Conditions       []string
	Target           string
	Scope            string
	Needs            []string
	Claims           []Claim
	Answer           string
	Evidence         []string
}

// OutputReview 是核实全部逐项判定后得出的动作依据，Source 只允许指向本轮证据。
type OutputReview struct {
	BoundaryOK bool
	Issue      string
	Source     int
}

func (r OutputReview) Pass() bool { return r.BoundaryOK && r.Issue == "" }

var ErrOutputReviewUnavailable = errors.New("rag: output review unavailable")

type OutputReviewer interface {
	ReviewAnswer(ctx context.Context, in ReviewInput) (OutputReview, error)
}
