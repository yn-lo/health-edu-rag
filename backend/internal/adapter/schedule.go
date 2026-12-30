package adapter

import (
	"regexp"
	"strings"

	"health-edu-rag/internal/shared/rag"
)

// 只识别以明确事件引出的分阶段计划。普通时长、频次或无明确引导语的时间仍交语义审核。
const ordinal = `第[0-9一二三四五六七八九十]+(?:[~～至到—-][0-9一二三四五六七八九十]+)?(?:天|日|周|个月|月|年)`

var (
	scheduleToken = regexp.MustCompile(`【[^】\n]+】|([^，。；、：:,;\s]+[前后])(?:按[^，。；：:\n]*)?[：:]|(` + ordinal + `)`)
	ordinalDate   = regexp.MustCompile(ordinal)
	rangeMark     = strings.NewReplacer("~", "-", "～", "-", "至", "-", "到", "-", "—", "-")
)

// 日期只绑定本条 refs 中同一段的起点。回答逐个日期核对，不能仅凭文中提到了该事件放行。
func matchesSchedule(claim rag.ReviewClaim, evidence []string) bool {
	dates := ordinalDate.FindAllStringIndex(claim.Text, -1)
	if len(dates) == 0 {
		return true
	}
	origins := map[string][]string{}
	hasSchedule := false
	for _, ref := range claim.Refs {
		origin := ""
		for _, m := range scheduleToken.FindAllStringSubmatch(evidence[ref-1], -1) {
			if m[2] == "" {
				origin = m[1]
				continue
			}
			hasSchedule = hasSchedule || origin != ""
			date := rangeMark.Replace(m[2])
			origins[date] = append(origins[date], origin)
		}
	}
	if !hasSchedule {
		return true
	}
	for _, loc := range dates {
		date := rangeMark.Replace(claim.Text[loc[0]:loc[1]])
		if len(origins[date]) == 0 {
			return false
		}
		before := strings.TrimSuffix(strings.TrimSpace(claim.Text[:loc[0]]), "的")
		for _, origin := range origins[date] {
			if !strings.HasSuffix(before, origin) {
				return false
			}
		}
	}
	return true
}
