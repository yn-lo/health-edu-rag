package service

import (
	"errors"
	"slices"
	"strings"

	"health-edu-rag/internal/shared/rag"
	"health-edu-rag/internal/shared/tokenbudget"
)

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
		total += tokenbudget.Estimate(doc)
	}
	return total
}

// 先给全部直接命中留出预算，再按文章相关性分配剩余空间。扩展不足时保留原命中。
func articleContext(hits, parts []rag.Chunk, budget int) ([]rag.Chunk, error) {
	var selected []rag.Chunk
	for len(hits) > 0 {
		id := hits[0].ArticleID
		n, m := articleEnd(hits, id), articleEnd(parts, id)
		direct, article := hits[:n], parts[:m]
		if err := matchArticleHits(direct, article); err != nil {
			return nil, err
		}
		// 按最终顺序计费，以免前文扩展后，后续资料的编号变长而超预算。
		fits := func(candidate []rag.Chunk) bool {
			return evidenceCost(slices.Concat(selected, candidate, hits[n:])) <= budget
		}
		use := article
		if len(article) > n && !fits(article) {
			sections, neighbors := sectionContext(direct, article)
			switch {
			case fits(sections):
				use = sections
			case fits(neighbors):
				use = neighbors
			default:
				use = direct
			}
		}
		selected = append(selected, use...)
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
func matchArticleHits(direct, article []rag.Chunk) error {
	found := 0
	for i, p := range article {
		if found < len(direct) && p.ChunkID == direct[found].ChunkID &&
			p.ArticleVersion == direct[found].ArticleVersion {
			article[i].Score, article[i].VecScore = direct[found].Score, direct[found].VecScore
			found++
		}
	}
	if found != len(direct) {
		return errors.New("article passages changed during retrieval")
	}
	return nil
}

func sectionHeading(c rag.Chunk) string {
	first, _, _ := strings.Cut(c.Content, "\n")
	if strings.HasPrefix(first, "【章节：") {
		return first
	}
	return ""
}

// 全文放不下时优先取完整命中章节。无标题或章节仍过长时只取同节相邻段。
func sectionContext(direct, article []rag.Chunk) (sections, neighbors []rag.Chunk) {
	for len(article) > 0 {
		title := sectionHeading(article[0])
		n := 1
		for n < len(article) && sectionHeading(article[n]) == title {
			n++
		}
		section := article[:n]
		article = article[n:]
		start := len(neighbors)
		next := 0
		for i, p := range section {
			if len(direct) == 0 || p.ChunkID != direct[0].ChunkID {
				continue
			}
			direct = direct[1:]
			end := min(n, i+2)
			neighbors = append(neighbors, section[max(next, i-1):end]...)
			next = end
		}
		if len(neighbors) > start && title != "" {
			sections = append(sections, section...)
		} else {
			sections = append(sections, neighbors[start:]...)
		}
	}
	return sections, neighbors
}
