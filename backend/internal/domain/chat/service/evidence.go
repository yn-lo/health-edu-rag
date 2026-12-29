package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"health-edu-rag/internal/domain/chat/entity"
	"health-edu-rag/internal/shared/rag"
)

const draftInstructions = `
本轮以以下内部结构交给后端审核。仅输出单个 JSON 对象。正文引用由后端生成，不要输出引用标记、前言或代码围栏。
按 needs 顺序每项输出一个对象，need 从1起。格式如下
{"items":[{"need":1,"state":"supported","claims":[{"text":"直接回答本项的短句","source":1}]}]}。
历史和还原问题只帮助理解，不能作为事实依据。依据仅限本轮带编号的资料片段。逐项寻找最直接的原文，核对人群、对象、时间、否定和阶段。通用问题可明确限定资料适用范围后回答，不把未知情况当作个人事实。
supported：有直接依据。每条陈述独立放入 claims，source 是其原文片段号整数。保留原文中不可省略的前提、数量单位、例外、禁忌和顺序，同时发生的动作不要拆开。
直接摘录完整原句，不将同一原句的中后半截与前提分开；多个要点分为多条 claims，每条只含同一原句的意思。
保留必要限定，不要自行解释。只列名称时只给名称；只复述时逐字使用 target。严格遵守数量与时间范围。说明通用准备时不要生成个人治疗或用药时间表。
gap：没有直接资料或不适用，claims 必须为 []。禁止把背景或缺口当答句。
context：需前后段才能判断。conflict：同等条件下原文冲突。这两种状态用 claims 标记原文，分别填一个和两个不同来源，text 为空字符串。
每项只能有 need、state、claims 三个字段。不能把未匹配的阶段、未知的人群或术式视为适用；原文仅限特定条件时，答句必须明确写出该条件。没有答案时示意
{"items":[{"need":1,"state":"gap","claims":[]}]}。有答案时示意
{"items":[{"need":1,"state":"supported","claims":[{"text":"来自原文的答句","source":2}]}]}。`

type statement struct {
	Text   string `json:"text"`
	Source int    `json:"source"`
}

func (c *statement) UnmarshalJSON(raw []byte) error {
	type wire statement
	return rag.DecodeDecision(string(raw), (*wire)(c), "text", "source")
}

type match struct {
	Need   int         `json:"need"`
	State  string      `json:"state"`
	Claims []statement `json:"claims"`
}

func (m *match) UnmarshalJSON(raw []byte) error {
	type wire match
	return rag.DecodeDecision(string(raw), (*wire)(m), "need", "state", "claims")
}

type answerDraft struct {
	Items []match `json:"items"`
}

type candidate struct {
	body     string
	refs     []entity.Reference
	cited    []rag.Chunk
	claims   []rag.Claim
	gaps     []string
	conflict bool
}

var errMatch = errors.New("invalid evidence match")

func evidencePlan(a rag.Assessment) (string, error) {
	data, err := json.Marshal(struct {
		Needs      []string `json:"needs"`
		Task       string   `json:"task"`
		Scope      string   `json:"scope"`
		Subject    string   `json:"subject"`
		Conditions []string `json:"conditions"`
		Target     string   `json:"target"`
	}{a.Needs, a.Task, a.Scope, a.Subject, a.Conditions, a.Target})
	if err != nil {
		return "", fmt.Errorf("encode turn plan: %w", err)
	}
	return string(data), nil
}

func (m match) valid(numSources int) bool {
	for _, c := range m.Claims {
		if c.Source < 1 || c.Source > numSources || m.State != "supported" && c.Text != "" {
			return false
		}
	}
	switch m.State {
	case "supported":
		return len(m.Claims) > 0
	case "gap":
		return len(m.Claims) == 0
	case "context":
		return len(m.Claims) == 1
	case "conflict":
		return len(m.Claims) == 2 && m.Claims[0].Source != m.Claims[1].Source
	}
	return false
}

// 片段编号只在当前尝试有效。按正文实际引用次序归并文章，审核和发布共用同一映射。
func assembleCandidate(raw string, a rag.Assessment, chunks []rag.Chunk) (candidate, error) {
	var draft answerDraft
	c := candidate{claims: []rag.Claim{}}
	if err := rag.DecodeDecision(raw, &draft, "items"); err != nil || len(draft.Items) != len(a.Needs) {
		return c, errMatch
	}
	citations := map[string]int{}
	var used []rag.Chunk
	var body []string
	for i, m := range draft.Items {
		if m.Need != i+1 || !m.valid(len(chunks)) {
			return candidate{}, errMatch
		}
		if m.State != "supported" {
			c.conflict = c.conflict || m.State == "conflict"
			c.gaps = append(c.gaps, a.Needs[i])
			continue
		}
		for _, part := range m.Claims {
			text, err := part.validatedText(a, len(m.Claims))
			if err != nil {
				return candidate{}, err
			}
			source := chunks[part.Source-1]
			n := citations[source.ArticleID]
			if n == 0 {
				n = len(citations) + 1
				citations[source.ArticleID] = n
			}
			if !slices.ContainsFunc(used, func(u rag.Chunk) bool {
				return u.ArticleID == source.ArticleID && u.ChunkID == source.ChunkID
			}) {
				used = append(used, source)
			}
			c.claims = append(c.claims, rag.Claim{Need: m.Need, Source: part.Source, Citation: n, Text: text})
			body = append(body, fmt.Sprintf("%s[资料%d]", text, n))
		}
	}
	if len(body) > 0 && len(c.gaps) > 0 {
		body = append(body, "本次资料未说明："+strings.Join(c.gaps, "、")+"。")
	}
	c.body = strings.Join(body, "\n")
	c.cited = groupChunksByArticle(used)
	return c, nil
}

func (s *ChatSendService) reviewCandidate(ctx context.Context, input rag.ReviewInput,
	c *candidate) (rag.OutputReview, error) {
	if c.body != "" {
		checked := s.safetyOut.Validate(ctx, c.body)
		if checked.Blocked {
			return rag.OutputReview{Issue: "safety_filter"}, nil
		}
		final, refs := normalizeCitations(checked.Final, c.cited)
		if len(refs) != len(c.cited) || final != checked.Final {
			return rag.OutputReview{Issue: "citation"}, nil
		}
		c.body, c.refs = checked.Final, refs
	}
	input.Answer, input.Claims = c.body, c.claims
	if s.outputReviewer == nil {
		return rag.OutputReview{}, rag.ErrOutputReviewUnavailable
	}
	verdict, err := s.outputReviewer.ReviewAnswer(ctx, input)
	if err != nil {
		return rag.OutputReview{}, err
	}
	if c.conflict {
		return rag.OutputReview{Issue: "conflict"}, nil
	}
	if verdict.Pass() && input.Task == "procedure" && changedProcedure(input) {
		return rag.OutputReview{BoundaryOK: true, Issue: "step_order"}, nil
	}
	if verdict.Pass() {
		for _, claim := range c.claims {
			if detachedExcerpt(input.Evidence[claim.Source-1], claim.Text) {
				return rag.OutputReview{BoundaryOK: true, Issue: "scope", Source: claim.Source}, nil
			}
		}
	}
	return verdict, nil
}

func (p statement) validatedText(a rag.Assessment, count int) (string, error) {
	text := strings.TrimSpace(p.Text)
	if text == "" || strings.Contains(text, "[资料") {
		return "", errMatch
	}
	if a.Task == "repeat" {
		if count != 1 || len(a.Needs) != 1 || a.Target == "" || strings.Contains(a.Target, "[资料") {
			return "", errMatch
		}
		text = a.Target
	}
	return text, nil
}

func changedProcedure(in rag.ReviewInput) bool {
	bySource := make(map[int][]string)
	for _, claim := range in.Claims {
		bySource[claim.Source] = append(bySource[claim.Source], claim.Text)
	}
	for i, phrases := range bySource {
		if orderChanged(in.Evidence[i-1], strings.Join(phrases, "\n")) {
			return true
		}
	}
	return false
}
