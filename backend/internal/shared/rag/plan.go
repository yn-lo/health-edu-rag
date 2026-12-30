package rag

import (
	"slices"
	"strings"
	"unicode/utf8"
)

// Request 描述一个独立诉求及其患者原话依据。
type Request struct {
	Question string `json:"question"`
	Purpose  string `json:"purpose"`
	Topic    string `json:"topic,omitempty"`
	Stage    string `json:"stage,omitempty"`
	Subject  string `json:"subject,omitempty"`
	Scope    string `json:"scope,omitempty"`
	Facts    []Fact `json:"facts,omitempty"`
}

// Fact 只引用患者原话。第零轮表示本轮。
type Fact struct {
	Turn  int    `json:"turn"`
	Quote string `json:"quote"`
}

// Anchor 定位患者实际看到的回复，不能用于证明患者情况。
type Anchor struct {
	Turn  int    `json:"turn"`
	Quote string `json:"quote,omitempty"`
	Item  int    `json:"item,omitempty"`
}

func (r *Request) UnmarshalJSON(data []byte) error {
	type wire Request
	return DecodeDecision(string(data), (*wire)(r), []string{"question", "purpose"},
		"subject", "topic", "stage", "scope", "facts")
}

func (f *Fact) UnmarshalJSON(data []byte) error {
	type wire Fact
	return DecodeDecision(string(data), (*wire)(f), []string{"turn", "quote"})
}

func (a *Anchor) UnmarshalJSON(data []byte) error {
	type wire Anchor
	return DecodeDecision(string(data), (*wire)(a), []string{"turn"}, "quote", "item")
}

func (r Request) Valid(in AssessInput) bool {
	if strings.TrimSpace(r.Question) == "" ||
		utf8.RuneCountInString(r.Question+r.Scope+r.Subject+r.Stage+r.Topic) > assessmentMaxQueryRunes ||
		!slices.Contains([]string{"education", "permission", "repeat", "rephrase", "followup"}, r.Purpose) {
		return false
	}
	for _, f := range r.Facts {
		if strings.TrimSpace(f.Quote) == "" || !in.containsFact(f) {
			return false
		}
	}
	return true
}

func (in AssessInput) containsFact(f Fact) bool {
	if f.Turn == 0 {
		return strings.Contains(in.Message, f.Quote)
	}
	return slices.ContainsFunc(in.History, func(t AssessTurn) bool {
		return t.Turn == f.Turn && t.Role == "user" && strings.Contains(t.Content, f.Quote)
	})
}

func (r Request) Conditional() bool { return r.Purpose == "permission" }
