package service

import (
	"fmt"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"health-edu-rag/internal/domain/chat/entity"
	"health-edu-rag/internal/platform/llm"
	"health-edu-rag/internal/shared/constants"
	"health-edu-rag/internal/shared/rag"
)

// estimateTokens 估算文本的 token 数。
// ponytail: 真实 tokenizer 需依赖 tiktoken-go（引入新依赖），折中；
// 当前按字符类别加权近似——中文 1.5 token/字符（实际均值 1-2）、英文 0.25 token/字符（4 字符≈1 token）、
// 数字与符号 0.5 token/字符、空格不计。中文场景比 utf8.RuneCountInString/2 更接近实际，避免超长上下文突破 LLM 窗口。
// 上限——仍是估算，极端文本（混合未登录词、罕见 Unicode）可能偏差；
// 升级路径：阶段 2 接入 tiktoken-go 后改为精确估算。
func estimateTokens(text string) int {
	var tokens float64
	for _, r := range text {
		switch {
		case unicode.Is(unicode.Han, r):
			tokens += 1.5
		case unicode.IsLetter(r):
			tokens += 0.25
		case unicode.IsDigit(r):
			tokens += 0.5
		case unicode.IsSpace(r):
			// 空格不计
		default:
			tokens += 0.5
		}
	}
	return int(math.Ceil(tokens))
}

// estimateHistoryTokens 估算"当前查询 + 历史"总 token 数。
// 用于改写/生成阶段的 Token 预算兜底（REQ-CHAT-006-A）。
func estimateHistoryTokens(history []*entity.Message, currentQuery string) int {
	total := estimateTokens(currentQuery)
	for _, m := range history {
		total += estimateTokens(m.Content)
		// 理解时另传按轮编号的资料标题。裁剪与生成共用保守估算。
		for _, ref := range m.ReferencedChunks {
			total += estimateTokens(ref.ArticleTitle)
		}
	}
	return total
}

func generationHistoryCost(history []*entity.Message) int {
	total := 0
	for _, m := range history {
		total += estimateTokens("历史 " + m.Role + " " + strconv.Quote(m.Content))
	}
	return total
}

// trimHistoryForTokens 按患者提问逐轮丢弃最早历史，始终保留本轮问题。
func trimHistoryForTokens(history []*entity.Message, currentQuery string, budget int) []*entity.Message {
	for len(history) > 0 && estimateHistoryTokens(history, currentQuery) > budget {
		history = history[1:]
		if len(history) > 0 && history[0].Role == constants.MessageRoleAssistant {
			history = history[1:]
		}
	}
	return history
}

// generationBudget 返回「历史 + 切片」可用的 token 预算：总预算扣除提示词与当前问题。
// 提示词体积不可控（管理员可配 4K 字人格 + 代码护栏），必须从预算里扣，不能只看历史与切片。
func generationBudget(limit int, systemPrompt, currentQuery string) int {
	budget := limit - estimateTokens(systemPrompt) - estimateTokens(currentQuery)
	return max(budget, 0)
}

// 预留编号、适用人群和标题的开销。仅按完整片段裁剪，不切断原文。
func trimChunksForTokens(chunks []rag.Chunk, budget int) []rag.Chunk {
	for i, doc := range numberedEvidence(chunkContents(chunks)) {
		budget -= estimateTokens(doc)
		if budget < 0 {
			return chunks[:i]
		}
	}
	return chunks
}

// truncateTitle 取前 N 个 rune 作为标题（REQ-CHAT-018）。
func truncateTitle(msg string) string {
	r := []rune(msg)
	if len(r) > entity.TitleMaxLen {
		r = r[:entity.TitleMaxLen]
	}
	return string(r)
}

// toLLMMessages 将 entity.Message 转换为 llm.Message。
func toLLMMessages(in []*entity.Message) []llm.Message {
	out := make([]llm.Message, 0, len(in))
	for _, m := range in {
		out = append(out, llm.Message{Role: m.Role, Content: m.Content})
	}
	return out
}

// chunkContents 按本轮片段顺序构造审核与匹配共用的证据。
func chunkContents(chunks []rag.Chunk) []string {
	out := make([]string, 0, len(chunks))
	var previous rag.Chunk
	for _, c := range chunks {
		if strings.TrimSpace(c.Content) == "" {
			continue
		}
		body := c.Content
		if previous.ArticleID != "" && previous.ArticleID == c.ArticleID && c.Index > previous.Index+1 {
			body = "【原文不连续】" + body
		}
		if c.ApplicablePopulation != "" {
			body = "适用人群：" + c.ApplicablePopulation + "\n" + body
		}
		if title := strings.TrimSpace(c.ArticleTitle); title != "" {
			body = "《" + title + "》\n" + body
		}
		previous = c
		out = append(out, body)
	}
	return out
}

// 保持文章首次命中顺序，生成之前按文章合并片段。
func orderedEvidence(chunks []rag.Chunk) []rag.Chunk {
	order := map[string]int{}
	for _, c := range chunks {
		if _, found := order[c.ArticleID]; !found {
			order[c.ArticleID] = len(order)
		}
	}
	out := slices.DeleteFunc(chunks, func(c rag.Chunk) bool { return strings.TrimSpace(c.Content) == "" })
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].ArticleID != out[j].ArticleID {
			return order[out[i].ArticleID] < order[out[j].ArticleID]
		}
		return out[i].Index < out[j].Index
	})
	return slices.CompactFunc(out, func(a, b rag.Chunk) bool {
		return a.ChunkID != "" && a.ChunkID == b.ChunkID && a.ArticleID == b.ArticleID &&
			a.ArticleVersion == b.ArticleVersion
	})
}

// 保留文章首次命中的相关性顺序。每篇文章内只按发布时的原文序号阅读。
func groupChunksByArticle(chunks []rag.Chunk) []rag.Chunk {
	var groups [][]rag.Chunk
	index := make(map[string]int)
	for _, c := range chunks {
		if strings.TrimSpace(c.Content) == "" {
			continue
		}
		key := strings.TrimSpace(c.ArticleID)
		i, ok := index[key]
		if !ok || key == "" {
			i = len(groups)
			index[key] = i
			groups = append(groups, nil)
		}
		groups[i] = append(groups[i], c)
	}
	var out []rag.Chunk
	for _, parts := range groups {
		sort.SliceStable(parts, func(i, j int) bool { return parts[i].Index < parts[j].Index })
		var merged rag.Chunk
		last := -1
		for _, c := range parts {
			if merged.Content == "" {
				merged = c
			} else {
				sep := "\n"
				if c.Index > last+1 {
					sep = "\n【原文不连续】\n"
				}
				merged.Content += sep + c.Content
				merged.Score = max(merged.Score, c.Score)
				merged.VecScore = max(merged.VecScore, c.VecScore)
				if c.ContentRisk == contentRiskHigh {
					merged.ContentRisk = contentRiskHigh
				}
			}
			last = c.Index
		}
		if merged.Content != "" {
			out = append(out, merged)
		}
	}
	return out
}

func numberedEvidence(evidence []string) []string {
	docs := slices.Clone(evidence)
	for i, doc := range docs {
		docs[i] = fmt.Sprintf("[资料%d]\n%s", i+1, doc)
	}
	return docs
}

// 伪造或残缺编号使整篇失效。按首次引用顺序同时重排正文和来源。
func normalizeCitations(answer string, chunks []rag.Chunk) (string, []rag.Chunk) {
	matches := citeMarkerRe.FindAllStringSubmatchIndex(answer, -1)
	if len(matches) == 0 || len(matches) != strings.Count(answer, "[资料") {
		return "", nil
	}
	var text strings.Builder
	indexes := make(map[int]int)
	var used []rag.Chunk
	last := 0
	for _, m := range matches {
		n, err := strconv.Atoi(answer[m[2]:m[3]])
		if err != nil || n < 1 || n > len(chunks) {
			return "", nil
		}
		if indexes[n] == 0 {
			used = append(used, chunks[n-1])
			indexes[n] = len(used)
		}
		text.WriteString(answer[last:m[0]])
		fmt.Fprintf(&text, "[资料%d]", indexes[n])
		last = m[1]
	}
	text.WriteString(answer[last:])
	return text.String(), used
}

// toEntityRefs 将 rag.Chunk 转换为 entity.Reference（持久化到 messages.referenced_chunks）。
func toEntityRefs(chunks []rag.Chunk) []entity.Reference {
	out := make([]entity.Reference, 0, len(chunks))
	for _, c := range chunks {
		out = append(out, entity.Reference{
			ChunkID:        c.ChunkID,
			ArticleVersion: c.ArticleVersion,
			ArticleID:      c.ArticleID,
			ArticleTitle:   c.ArticleTitle,
			Content:        c.Content,
			Score:          c.Score,
		})
	}
	return out
}

// deptIDPtr 取检索使用的 deptID。用户显式选择"全部科室"（selectedDeptID=0）时返回 nil。
// 会话已锁定时优先用锁定值；未锁定时返回 nil（不限科室，检索全部可访问文章）。
func deptIDPtr(selectedDeptID *int64, conv *entity.Conversation) *int64 {
	// 用户显式选择"全部科室" → 不限科室
	if selectedDeptID != nil && *selectedDeptID == 0 {
		return nil
	}
	if conv.LockedDeptID != nil {
		return conv.LockedDeptID
	}
	return nil
}

// displayCitations 在分段引用通过校验后才按文章重编号。未引用的候选不进入审核或持久化。
func displayCitations(text string, chunks []rag.Chunk) (string, []rag.Chunk) {
	final, used := normalizeCitations(text, chunks)
	grouped := groupChunksByArticle(used)
	if len(used) == len(grouped) {
		return final, grouped
	}
	refs := make(map[string]string)
	for i, c := range used {
		idx := slices.IndexFunc(grouped, func(g rag.Chunk) bool {
			return c.ArticleID == g.ArticleID && c.ArticleVersion == g.ArticleVersion
		})
		refs[fmt.Sprintf("[资料%d]", i+1)] = fmt.Sprintf("[资料%d]", idx+1)
	}
	final = citeMarkerRe.ReplaceAllStringFunc(final, func(s string) string { return refs[s] })
	for _, ref := range refs {
		final = strings.ReplaceAll(final, ref+ref, ref)
	}
	return final, grouped
}
