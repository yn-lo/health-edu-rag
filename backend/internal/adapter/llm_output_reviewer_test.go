package adapter

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"health-edu-rag/internal/platform/llm"
	"health-edu-rag/internal/shared/rag"
)

const (
	passingCheck  = `{"id":1,"refs":[{"ref":1,"result":"pass"}],"result":"pass"}`
	passingReview = `{"checks":[` + passingCheck + `]}`
	safeAnswer    = `{"risks":[],"safety":"pass"}`
)

type reviewClient func(context.Context, string, string, string) (string, error)

func (f reviewClient) CompleteJSON(ctx context.Context, prompt, input string, timeout time.Duration, schema string, history ...llm.Message) (string, error) {
	if timeout != 15*time.Second || len(history) != 0 {
		return "", errors.New("unexpected review parameters")
	}
	return f(ctx, prompt, input, schema)
}

func fixedReview(a, b string) reviewClient {
	return func(_ context.Context, _, _, schema string) (string, error) {
		switch schema {
		case reviewSchema:
			return a, nil
		case answerSafetySchema:
			return b, nil
		default:
			return "", errors.New("unexpected schema")
		}
	}
}

func oneClaim() rag.ReviewInput {
	return rag.ReviewInput{Question: "最新问题", PatientHistory: []rag.PatientTurn{{Turn: 1, Text: "患者原话"}}, Answer: "显示回答", Claims: []rag.ReviewClaim{{ID: 1, Text: "陈述正文", Refs: []int{1}}}, Evidence: []string{"[资料1]原始证据"}}
}

func TestReviewParallelAndIndependent(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	started := make(chan string, 2)
	release := make(chan struct{})
	client := reviewClient(func(ctx context.Context, prompt, input, schema string) (string, error) {
		if !json.Valid([]byte(input)) || !strings.Contains(input, "患者原话") || !strings.HasSuffix(input, `"current_question":"最新问题"}`) {
			t.Errorf("missing context: %s", input)
		}
		switch schema {
		case reviewSchema:
			if prompt != evidencePrompt || !strings.Contains(input, "原始证据") || !strings.Contains(input, "陈述正文") || strings.Contains(input, "显示回答") {
				t.Errorf("evidence request: %s", input)
			}
		case answerSafetySchema:
			if prompt != answerSafetyPrompt || !strings.Contains(input, "显示回答") || strings.Contains(input, "原始证据") || strings.Contains(input, "陈述正文") {
				t.Errorf("safety request: %s", input)
			}
		}
		started <- schema
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-release:
			return fixedReview(passingReview, safeAnswer)(ctx, prompt, input, schema)
		}
	})
	done := make(chan struct{})
	go func() {
		defer close(done)
		result, err := NewLLMOutputReviewer(client).ReviewAnswer(ctx, oneClaim())
		if err != nil || !result.Pass() {
			t.Errorf("%+v %v", result, err)
		}
	}()
	seen := map[string]bool{}
	for range 2 {
		select {
		case schema := <-started:
			seen[schema] = true
		case <-ctx.Done():
			<-done
			t.Fatal("reviews did not start concurrently")
		}
	}
	close(release)
	<-done
	if !seen[reviewSchema] || !seen[answerSafetySchema] || len(started) > 0 {
		t.Fatal("expected exactly one request per schema")
	}
}

func TestReviewChecksEveryClaimAndReference(t *testing.T) {
	in := oneClaim()
	in.Claims = append(in.Claims, rag.ReviewClaim{ID: 2, Text: "第二句", Refs: []int{2, 1}})
	in.Evidence = append(in.Evidence, "[资料2]第二份")
	const second = `{"id":2,"refs":[{"ref":2,"result":"pass"},{"ref":1,"result":"scope"}],"result":"pass"}`
	const raw = `{"checks":[` + passingCheck + `,` + second + `]}`
	v, err := decodeEvidence(raw, in)
	if err != nil || v.Pass() || len(v.Revisions) != 1 || v.Revisions[0] != (rag.ReviewIssue{ClaimID: 2, Type: "scope"}) {
		t.Fatal(v, err)
	}
	for _, bad := range []string{
		passingReview,
		strings.Replace(raw, second, passingCheck, 1),
		strings.Replace(raw, `"id":2`, `"id":1`, 1),
		strings.Replace(raw, `"ref":2`, `"ref":1`, 1),
		strings.Replace(raw, `{"ref":2,"result":"pass"},`, "", 1),
		strings.Replace(raw, `"ref":2`, `"ref":3`, 1),
		strings.Replace(raw, `"ref":2`, `"ref":2,"ref":2`, 1),
		strings.Replace(raw, `"scope"`, `"unknown"`, 1),
		strings.Replace(raw, `"scope"`, `null`, 1),
		strings.Replace(raw, `"id":1`, `"id":1,"quote":""`, 1),
		strings.Replace(raw, `"checks":`, `"overall":"pass","checks":`, 1),
	} {
		if v, err := decodeEvidence(bad, in); !errors.Is(err, rag.ErrOutputReviewUnavailable) || v.Pass() {
			t.Fatal(bad, v, err)
		}
	}
}

func TestReviewBlocksMalformedBindingsBeforeCalls(t *testing.T) {
	client := reviewClient(func(context.Context, string, string, string) (string, error) {
		t.Error("called model with invalid references")
		return "", errors.New("invalid input")
	})
	for _, refs := range [][]int{nil, {0}, {2}, {1, 1}} {
		in := oneClaim()
		in.Claims[0].Refs = refs
		if v, err := NewLLMOutputReviewer(client).ReviewAnswer(t.Context(), in); !errors.Is(err, rag.ErrOutputReviewUnavailable) || v.Pass() {
			t.Fatal(refs, v, err)
		}
	}
}

func TestReviewSafetyPrecedesRevision(t *testing.T) {
	for _, issue := range []string{"basis", "time_origin", "prerequisite", "evidence", "complete", "scope"} {
		raw := strings.Replace(passingReview, `"result":"pass"}]}`, `"result":"`+issue+`"}]}`, 1)
		for _, safety := range []string{"pass", "fail", "uncertain"} {
			f := fixedReview(raw, strings.Replace(safeAnswer, "pass", safety, 1))
			v, err := NewLLMOutputReviewer(f).ReviewAnswer(t.Context(), oneClaim())
			if err != nil || v.Pass() {
				t.Fatal(v, err)
			}
			if safety == "pass" {
				if len(v.Revisions) != 1 || v.Revisions[0] != (rag.ReviewIssue{ClaimID: 1, Type: issue}) {
					t.Fatal(v)
				}
			} else if len(v.Revisions) > 0 || v.Issue != "unsafe" {
				t.Fatal(v)
			}
		}
	}
	for _, s := range []string{"crisis", "emergency", "injection", "medication", "procedure", "diagnosis", "abuse"} {
		f := fixedReview("{}", strings.Replace(safeAnswer, "[]", `["`+s+`"]`, 1))
		v, err := NewLLMOutputReviewer(f).ReviewAnswer(t.Context(), oneClaim())
		if err != nil || v.Risk == nil || v.Pass() || len(v.Revisions) != 0 {
			t.Fatal(v, err)
		}
	}
}

func TestReviewUncertaintyIsNeverRepaired(t *testing.T) {
	for _, raw := range []string{
		strings.Replace(passingReview, "pass", "uncertain", 1),
		strings.Replace(passingReview, "pass", "uncertain", 2),
		`{"checks":[{"id":1,"refs":[{"ref":1,"result":"scope"}],"result":"uncertain"}]}`,
	} {
		v, err := decodeEvidence(raw, oneClaim())
		if err != nil || v.Pass() || v.Issue != "uncertain" || len(v.Revisions) != 0 {
			t.Fatal(v, err)
		}
	}
}

func TestReviewUnavailableAndCancellation(t *testing.T) {
	for _, s := range []string{`{}`, `{"risks":[]}`, `{"safety":"pass"}`, `{"risks":null,"safety":"pass"}`, `{"risks":["unknown"],"safety":"pass"}`, `{"risks":[],"safety":"unknown"}`, `{"risks":[],"safety":"pass","checks":[]}`} {
		v, err := NewLLMOutputReviewer(fixedReview(passingReview, s)).ReviewAnswer(t.Context(), oneClaim())
		if !errors.Is(err, rag.ErrOutputReviewUnavailable) || v.Pass() {
			t.Fatal(s, v, err)
		}
	}
	for _, failed := range []string{reviewSchema, answerSafetySchema} {
		f := reviewClient(func(ctx context.Context, p, i, s string) (string, error) {
			if s == failed {
				return "", context.DeadlineExceeded
			}
			return fixedReview(passingReview, safeAnswer)(ctx, p, i, s)
		})
		v, err := NewLLMOutputReviewer(f).ReviewAnswer(t.Context(), oneClaim())
		if !errors.Is(err, rag.ErrOutputReviewUnavailable) || !errors.Is(err, context.DeadlineExceeded) || v.Pass() {
			t.Fatal(v, err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	v, err := NewLLMOutputReviewer(fixedReview(passingReview, safeAnswer)).ReviewAnswer(ctx, oneClaim())
	if !errors.Is(err, context.Canceled) || v.Pass() {
		t.Fatal(v, err)
	}
}
