package service

import (
	"regexp"
	"strings"
)

var (
	stepSentences  = regexp.MustCompile(`[。！？\n]+`)
	listPrefix     = regexp.MustCompile(`^(?:[（(]\d+[)）]|\d+[.、])`)
	stepPhrases    = regexp.MustCompile("[，,；;]+")
	stepFormatting = regexp.MustCompile(`[ \t\r*_]+`)
)

// 操作说明中，只比对同一句内可唯一定位的原文短语。不同段落可重新编排，
// 重复动作和改写后的步骤仍由语义复核判断。这里不硬编码设备名称和临床操作。
func orderChanged(original, text string) bool {
	answer := stepFormatting.ReplaceAllString(strings.ToLower(text), "")
	source := stepFormatting.ReplaceAllString(strings.ToLower(original), "")
	for _, sentence := range stepSentences.Split(source, -1) {
		last := -1
		for _, clause := range stepPhrases.Split(sentence, -1) {
			part := strings.TrimPrefix(clause, "并")
			if len([]rune(part)) < 4 || strings.Count(source, part) != 1 || strings.Count(answer, part) != 1 {
				continue
			}
			pos := strings.Index(answer, part)
			if pos < last {
				return true
			}
			last = pos
		}
	}
	return false
}

// 只认全文唯一、逐字挪用的完整分句。照搬后半句而缺失句首上下文时，要求按完整原句重写。
// 完整改写的语义仍由独立审核判断。按答句检查，禁止把其他句子的前提移来充数。
func detachedExcerpt(original, text string) bool {
	source := stepFormatting.ReplaceAllString(strings.ToLower(original), "")
	answers := stepSentences.Split(stepFormatting.ReplaceAllString(strings.ToLower(text), ""), -1)
	for _, sentence := range stepSentences.Split(source, -1) {
		parts := stepPhrases.Split(listPrefix.ReplaceAllString(sentence, ""), -1)
		if len(parts) < 2 || len([]rune(parts[0])) < 2 {
			continue
		}
		for _, part := range parts[1:] {
			if len([]rune(part)) < 5 || strings.Count(source, part) != 1 {
				continue
			}
			for _, answer := range answers {
				if pos := strings.Index(answer, part); pos >= 0 && !strings.Contains(answer[:pos], parts[0]) {
					return true
				}
			}
		}
	}
	return false
}
