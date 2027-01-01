package service

import (
	"encoding/json"
	"strings"
	"testing"

	"health-edu-rag/internal/shared/rag"
)

func TestPlanResolvesExtractsBeforeWording(t *testing.T) {
	chunks := []rag.Chunk{
		{ArticleTitle: "甲", ApplicablePopulation: "成人", Content: "适用范围：\n1、周一 2、周二"},
		{ArticleTitle: "乙", Content: "周日"}}
	units := evidenceUnits(chunks)
	if len(units) != 3 || units[1].extract(chunks).Content != "适用范围：\n2、周二" {
		t.Fatal(units)
	}
	const raw = `{"items":[{"question":"开放时间？","state":"answered","patient_status":"not_applicable","claims":[{"kind":"list_item","sources":[2],"focus":"窗口甲"},{"kind":"list_item","sources":[3],"focus":"窗口乙"}]}]}`
	p, err := lockPlan(raw, units, chunks)
	if err != nil {
		t.Fatal(err)
	}
	e := p.points[0].Evidence[0]
	if strings.Contains(e, "周一") || !strings.Contains(e, "成人") || !strings.Contains(e, "周二") {
		t.Fatal(e)
	}
	for _, bad := range []string{
		`{"points":[{"id":1,"text":"周二"}]}`,
		`{"points":[{"id":2,"text":"甲"},{"id":1,"text":"乙"}]}`,
		`{"points":[{"id":1,"text":"甲"},{"id":1,"text":"乙"}]}`,
		`{"points":[{"id":1,"text":"甲","refs":[2]},{"id":2,"text":"乙"}]}`,
		`{"points":[{"id":1,"text":"甲"},{"id":2,"text":""}]}`,
	} {
		if _, err := p.render(bad); err == nil {
			t.Fatal(bad)
		}
	}
	for _, bad := range []string{"[]", "[0]", "[4]", "[1,1]"} {
		if _, err := lockPlan(strings.Replace(raw, "[2]", bad, 1), units, chunks); err == nil {
			t.Fatal(bad)
		}
	}
	body, err := p.render(`{"points":[{"id":1,"text":"周二"},{"id":2,"text":"周日"}]}`)
	if err != nil || !json.Valid([]byte(body)) {
		t.Fatal(body, err)
	}
	draft, stop := assembleDraft(body, rag.Assessment{}, chunks)
	if stop != "" || draft.body != "1. 周二[资料1]\n2. 周日[资料2]" || draft.used[0].Content != chunks[0].Content {
		t.Fatal(stop, draft)
	}
}

func TestEvidencePreservesUncertainBoundaries(t *testing.T) {
	for _, text := range []string{"先登记，再领取。", "1、甲 3、乙", "共两步\n2、乙 3、丙"} {
		chunks := []rag.Chunk{{Content: text}}
		units := evidenceUnits(chunks)
		if len(units) != 1 || units[0].extract(chunks).Content != text {
			t.Fatal(units)
		}
	}
}

func TestNoWordingForEvidenceGaps(t *testing.T) {
	const raw = `{"items":[{"question":"费用","state":"unsupported","patient_status":"not_applicable","claims":[]}]}`
	p, err := lockPlan(raw, nil, nil)
	if err != nil || len(p.points) != 0 {
		t.Fatal(p, err)
	}
	body, err := p.render("")
	if err != nil || !strings.Contains(body, "unsupported") {
		t.Fatal(body, err)
	}
}
