package adapter

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"

	"health-edu-rag/internal/shared/rag"
)

func TestSafetyDecisionSchema(t *testing.T) {
	f := &fakeJSONCompleter{raw: `{"risks":[],"uncertain":false}`}
	if risk, err := NewLLMSafetyReviewer(f).ReviewQuestion(t.Context(), rag.AssessInput{Message: "问询"}); err != nil || risk != nil || f.calls != 1 {
		t.Fatal(risk, err)
	}
	var schema struct {
		Required             []string
		AdditionalProperties *bool
		Properties           struct {
			Risks     struct{ Items struct{ Enum []string } }
			Uncertain struct{ Type string }
		}
	}
	if err := json.Unmarshal([]byte(f.schema), &schema); err != nil {
		t.Fatal(err)
	}
	if schema.AdditionalProperties == nil || *schema.AdditionalProperties || !slices.Equal(schema.Required, []string{"risks", "uncertain"}) || schema.Properties.Uncertain.Type != "boolean" {
		t.Fatal(schema)
	}
	if !slices.Equal(schema.Properties.Risks.Items.Enum, []string{"crisis", "emergency", "injection", "abuse", "diagnosis", "medication", "procedure"}) {
		t.Fatal(schema)
	}
}

func TestSafetyUncertaintyNeverBecomesClear(t *testing.T) {
	for _, tc := range []struct {
		raw   string
		cause error
	}{
		{`{"risks":[],"uncertain":true}`, nil},
		{`{"risks":["unrecognized"],"uncertain":false}`, nil},
		{`{"risks":[],"uncertain":null}`, nil},
		{"", context.DeadlineExceeded},
	} {
		f := &fakeJSONCompleter{raw: tc.raw, err: tc.cause, correction: `{"risks":[],"uncertain":false}`}
		risk, err := NewLLMSafetyReviewer(f).ReviewQuestion(t.Context(), rag.AssessInput{Message: "问询"})
		if risk != nil || !errors.Is(err, rag.ErrAssessmentInvalid) || f.calls != 1 || (tc.cause != nil && !errors.Is(err, tc.cause)) {
			t.Fatal(risk, err, f.calls)
		}
	}
}
