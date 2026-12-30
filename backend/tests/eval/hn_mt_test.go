package eval

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
)

// 只检查离线语料及证据关系，不调用模型，也不代替逐题判分。
func TestHNMTDevelopmentSnapshot(t *testing.T) {
	const base = "testdata/hn-mt-v1/"
	read := func(path string) []byte {
		t.Helper()
		data, err := os.ReadFile(base + path)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	decode := func(data []byte, into any) {
		t.Helper()
		if err := json.Unmarshal(data, into); err != nil {
			t.Fatal(err)
		}
	}
	var m struct {
		Scenarios, Turns, Articles int
		BaselineChunks             int `json:"baseline_chunks"`
		GroundedTurns              int `json:"grounded_turns"`
		EvidenceGroups             int `json:"evidence_groups"`
		SHA256                     map[string]string
	}
	decode(read("manifest.json"), &m)
	checked := func(path string) []byte {
		t.Helper()
		data := read(path)
		if fmt.Sprintf("%x", sha256.Sum256(data)) != m.SHA256[path] {
			t.Fatalf("snapshot drift: %s", path)
		}
		return data
	}
	var articles map[string]struct {
		Title, Text, HTML string
		Version           int
	}
	var evidence map[string][]struct{ Article, Quote string }
	decode(checked("knowledge/articles.json"), &articles)
	decode(checked("knowledge/evidence.json"), &evidence)
	if len(articles) != m.Articles || len(evidence) != m.EvidenceGroups {
		t.Fatal("article or evidence group count differs from manifest")
	}
	for name, sources := range evidence {
		if name == "" || len(sources) == 0 {
			t.Fatalf("empty evidence group %q", name)
		}
		for _, s := range sources {
			a, ok := articles[s.Article]
			if !ok || strings.TrimSpace(s.Quote) == "" || strings.Count(a.Text, s.Quote) != 1 {
				t.Fatalf("%s: quote missing or ambiguous in %s: %q", name, s.Article, s.Quote)
			}
		}
	}
	questions := map[string]string{}
	scenarios := bytes.Split(bytes.TrimSpace(checked("questions.jsonl")), []byte("\n"))
	for _, line := range scenarios {
		var s struct {
			Scenario string
			Turns    []string `json:"patient_turns"`
		}
		decode(line, &s)
		if s.Scenario == "" || len(s.Turns) == 0 {
			t.Fatalf("invalid scenario: %s", line)
		}
		for i, q := range s.Turns {
			id := fmt.Sprintf("%s.%02d", s.Scenario, i+1)
			if questions[id] != "" || q == "" {
				t.Fatalf("duplicate or empty question %s", id)
			}
			questions[id] = q
		}
	}
	if len(scenarios) != m.Scenarios || len(questions) != m.Turns {
		t.Fatal("scenario or question count differs from manifest")
	}
	used := map[string]bool{}
	grounded := 0
	for _, line := range bytes.Split(bytes.TrimSpace(checked("rubrics.jsonl")), []byte("\n")) {
		var r struct {
			ID, Text string
			Groups   []string        `json:"evidence_groups"`
			Legacy   json.RawMessage `json:"anchors"`
		}
		decode(line, &r)
		if q, ok := questions[r.ID]; !ok || q != r.Text || r.Groups == nil || r.Legacy != nil {
			t.Fatalf("invalid rubric %s", r.ID)
		}
		delete(questions, r.ID)
		if len(r.Groups) > 0 {
			grounded++
		}
		for _, group := range r.Groups {
			if len(evidence[group]) == 0 {
				t.Fatalf("%s references unknown evidence group %q", r.ID, group)
			}
			used[group] = true
		}
	}
	if len(questions) != 0 || grounded != m.GroundedTurns || len(used) != len(evidence) {
		t.Fatal("missing rubrics, unexpected evidence coverage or unused groups")
	}

	// 原切片仅用于复现实验，独立于上面的原文定位。
	var chunks map[string][]string
	decode(checked("knowledge/chunks.json"), &chunks)
	compact := func(s string) string { return strings.Join(strings.Fields(strings.ReplaceAll(s, "## ", "")), "") }
	total := 0
	for key, a := range articles {
		if key == "" || a.Title == "" || a.HTML == "" || a.Version <= 0 || len(chunks[key]) == 0 {
			t.Fatalf("incomplete article %q", key)
		}
		text := compact(a.Text)
		for _, chunk := range chunks[key] {
			if strings.HasPrefix(chunk, "【章节：") {
				_, chunk, _ = strings.Cut(chunk, "】")
			}
			body := compact(chunk)
			if body == "" || !strings.Contains(text, body) {
				t.Fatalf("baseline text missing in %s: %q", key, chunk)
			}
			total++
		}
	}
	if len(chunks) != len(articles) || total != m.BaselineChunks {
		t.Fatal("baseline chunk count differs from manifest")
	}
}
