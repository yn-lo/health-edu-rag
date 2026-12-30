package service

import (
	"errors"
	"slices"
	"strings"

	"health-edu-rag/internal/shared/rag"
)

const shortArticleTokens = 1500

// 一篇文章只发送一个资料块，块内仍按片段编号，使引用和复核可定位到原段。
func articleDocuments(chunks []rag.Chunk) []string {
	parts := slices.Clone(chunks)
	for i := 1; i < len(parts); i++ {
		if parts[i].ArticleID == parts[i-1].ArticleID {
			parts[i].ArticleTitle = ""
			parts[i].ApplicablePopulation = ""
		}
	}
	var docs []string
	for i, text := range numberedEvidence(chunkContents(parts)) {
		if i == 0 || parts[i].ArticleID != parts[i-1].ArticleID {
			docs = append(docs, text)
		} else {
			docs[len(docs)-1] += "\n" + text
		}
	}
	return docs
}

// 与首次裁剪同口径保守预留每段的标题与适用人群。
func evidenceCost(chunks []rag.Chunk) int {
	total := 0
	for _, doc := range numberedEvidence(chunkContents(chunks)) {
		total += estimateTokens(doc)
	}
	return total
}

// 先给全部直接命中留出预算，再按文章相关性分配剩余空间。扩展不足时保留原命中。
func articleContext(hits, parts []rag.Chunk, budget int) ([]rag.Chunk, error) {
	available := budget - evidenceCost(hits)
	var selected []rag.Chunk
	for len(hits) > 0 {
		id := hits[0].ArticleID
		n, m := articleEnd(hits, id), articleEnd(parts, id)
		direct, article := hits[:n], parts[:m]
		expanded, err := expandSections(direct, article)
		if err != nil {
			return nil, err
		}
		extra := evidenceCost(expanded) - evidenceCost(direct)
		if extra <= available {
			selected = append(selected, expanded...)
			available -= extra
		} else {
			selected = append(selected, direct...)
		}
		hits, parts = hits[n:], parts[m:]
	}
	return selected, nil
}

func articleEnd(parts []rag.Chunk, id string) int {
	for i, p := range parts {
		if p.ArticleID != id {
			return i
		}
	}
	return len(parts)
}

// 同版重切片也会更换片段 ID。原命中不再有效时，中止本轮。
func expandSections(direct, article []rag.Chunk) ([]rag.Chunk, error) {
	size, found := 0, 0
	for i, p := range article {
		size += estimateTokens(p.Content)
		if found < len(direct) && p.ChunkID == direct[found].ChunkID &&
			p.ArticleVersion == direct[found].ArticleVersion {
			article[i].Score, article[i].VecScore = direct[found].Score, direct[found].VecScore
			found++
		}
	}
	if found != len(direct) {
		return nil, errors.New("article passages changed during retrieval")
	}
	if size <= shortArticleTokens {
		return article, nil
	}
	var out []rag.Chunk
	for len(article) > 0 {
		title := sectionHeading(article[0])
		n := 1
		for n < len(article) && sectionHeading(article[n]) == title {
			n++
		}
		out = append(out, sectionContext(direct, article[:n], title != "")...)
		article = article[n:]
	}
	return out, nil
}

func sectionHeading(c rag.Chunk) string {
	first, _, _ := strings.Cut(c.Content, "\n")
	if strings.HasPrefix(first, "【章节：") {
		return first
	}
	return ""
}

// 无标题或单节过长时只取命中及同节相邻段，保留原文次序。
func sectionContext(direct, section []rag.Chunk, named bool) []rag.Chunk {
	near := make([]bool, len(section))
	size := 0
	for i, p := range section {
		size += estimateTokens(p.Content)
		if slices.ContainsFunc(direct, func(h rag.Chunk) bool { return h.ChunkID == p.ChunkID }) {
			for j := max(0, i-1); j <= min(i+1, len(section)-1); j++ {
				near[j] = true
			}
		}
	}
	var out []rag.Chunk
	for i, p := range section {
		if !near[i] {
			continue
		}
		if named && size <= shortArticleTokens {
			return section
		}
		out = append(out, p)
	}
	return out
}
