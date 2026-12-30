package rag

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// DecodeDecision 对模型结构化输出只接受单个完整 JSON 对象。缺失、重复及 null 风险标志不能等同于 false。
func DecodeDecision(raw string, target any, required []string, optional ...string) error {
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
		if !slices.Contains(required, name) && !slices.Contains(optional, name) {
			return errors.New("unknown decision field")
		}
		if seen[name] || string(value) == "null" {
			return errors.New("invalid decision field")
		}
		seen[name] = true
	}
	for _, field := range required {
		if !seen[field] {
			return fmt.Errorf("missing %s", field)
		}
	}
	return json.Unmarshal([]byte(raw), target)
}
