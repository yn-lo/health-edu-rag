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
你在为独立审核员提取答句。仅输出以下 JSON，引用标记由服务生成。历史仅帮助理解，新的编号只看本轮原文。
items 与 needs 一一对应。need 是固定诉求序号。同一需求中无论几个要点、几份资料，都放进同一项的 claims 数组，严禁增加诉求。
state 按以下定义判断
supported 有直接证据。每条 claim 的 source 填片段编号整数，quote 必须从该片段逐字连续复制能直接支持答句的原文，text 写简短答句。尽量逐字摘录完整原句，先写明原文的适用人群、时间和前提，再写结论。
不能擅自假设患者的诊断、阶段。不能删改原文的前提、对象、禁忌、数字单位、次序及同步关系。只复述时使用 target，名称列表不扩写，遵守数量和排除范围。
gap 资料没有直接回答或不适用。claims 必须为 []，如 {"need":1,"state":"gap","claims":[]}。不能用背景知识充数。
context 缺相邻段。conflict 同条件实质冲突。分别在 claims 里列一个或两个不同来源，text 为空字符串，quote 填入冲突或缺失上下文的原文。
严格使用下面格式。逐项核对，不要照抄示例值，不能漏掉或增加 need。`

func matchShape(needs []string) string {
	items := make([]string, len(needs))
	for i := range needs {
		items[i] = fmt.Sprintf(`{"need":%d,"state":"…","claims":[{"source":1,"quote":"原文连续摘录","text":"本项答句"}]}`, i+1)
	}
	return `{"items":[` + strings.Join(items, ",") + `]}`
}

type statement struct {
	Quote  string `json:"quote"`
	Text   string `json:"text"`
	Source int    `json:"source"`
}

func (c *statement) UnmarshalJSON(raw []byte) error {
	type wire statement
	return rag.DecodeDecision(string(raw), (*wire)(c), "text", "source", "quote")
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

func (m match) valid(chunks []rag.Chunk) bool {
	for _, c := range m.Claims {
		if c.Source < 1 || c.Source > len(chunks) || m.State != "supported" && c.Text != "" {
			return false
		}
		if !hasUniqueQuote(chunks[c.Source-1].Content, c.Quote) {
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

// 对照本轮原文定位直接依据。仅消除排版空白，不推断缺失文本。
func hasUniqueQuote(original, quote string) bool {
	text := strings.Join(strings.Fields(original), "")
	match := strings.Join(strings.Fields(quote), "")
	pos := strings.Index(text, match)
	return match != "" && pos >= 0 && pos == strings.LastIndex(text, match)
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
		if m.Need != i+1 || !m.valid(chunks) {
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
			c.claims = append(c.claims, rag.Claim{Need: m.Need, Source: part.Source, Citation: n,
				Quote: part.Quote, Text: text})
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
