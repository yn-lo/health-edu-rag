package rag

import (
	"slices"
	"strings"
	"unicode/utf8"
)

// Request 描述一个独立诉求，由服务端另行提供患者原话。
type Request struct {
	Question string `json:"question"`
	Purpose  string `json:"purpose"`
	Topic    string `json:"topic,omitempty"`
	Stage    string `json:"stage,omitempty"`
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
		"topic", "stage")
}

func (r Request) Valid() bool {
	return strings.TrimSpace(r.Question) != "" &&
		utf8.RuneCountInString(r.Question+r.Stage+r.Topic) <= assessmentMaxQueryRunes &&
		slices.Contains([]string{"education", "permission", "repeat", "rephrase", "followup"}, r.Purpose)
}

func (r Request) Conditional() bool { return r.Purpose == "permission" }
