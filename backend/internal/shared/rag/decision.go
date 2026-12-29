package rag

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// DecodeDecision 对模型结构化输出只接受单个完整 JSON 对象。缺失、重复及 null 风险标志不能等同于 false。
func DecodeDecision(raw string, target any, required ...string) error {
	decoder := json.NewDecoder(strings.NewReader(raw))
	token, err := decoder.Token()
	if err != nil {
		return err
	}
	if token != json.Delim('{') {
		return errors.New("expected decision object")
	}
	seen := make(map[string]bool, len(required))
	for decoder.More() {
		key, err := decoder.Token()
		if err != nil {
			return err
		}
		name, ok := key.(string)
		if !ok {
			return errors.New("invalid field name")
		}
		var value json.RawMessage
		if err := decoder.Decode(&value); err != nil {
			return err
		}
		if name == "risk_evidence" {
			var evidence []*string
			if err := json.Unmarshal(value, &evidence); err != nil {
				return err
			}
			if slices.Contains(evidence, nil) {
				return errors.New("null decision element")
			}
		}
		if seen[name] || (string(value) == "null" && name != "clarification_question") {
			return errors.New("invalid decision field")
		}
		seen[name] = true
	}
	if err := checkDecisionFields(seen, required); err != nil {
		return err
	}
	return json.Unmarshal([]byte(raw), target)
}

func checkDecisionFields(seen map[string]bool, required []string) error {
	for _, field := range required {
		if !seen[field] {
			return fmt.Errorf("missing %s", field)
		}
	}
	if len(seen) != len(required) {
		return errors.New("invalid decision fields")
	}
	return nil
}
