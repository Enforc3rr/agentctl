package app

import (
	"fmt"

	"gopkg.in/yaml.v3"
)

// ParseSpecValue parses one --set style value as YAML, so lists and numbers
// work: "[s3:GetObject]" becomes a list, "5" a number. A YAML error or an
// empty result keeps the raw string.
func ParseSpecValue(v string) any {
	var parsed any
	if err := yaml.Unmarshal([]byte(v), &parsed); err != nil || parsed == nil {
		return v
	}
	return parsed
}

// NormalizeSpec converts yaml's map[any]any and friends into JSON-safe types.
func NormalizeSpec(v any) any {
	switch t := v.(type) {
	case map[string]any:
		for k, x := range t {
			t[k] = NormalizeSpec(x)
		}
		return t
	case map[any]any:
		out := map[string]any{}
		for k, x := range t {
			out[fmt.Sprint(k)] = NormalizeSpec(x)
		}
		return out
	case []any:
		for i, x := range t {
			t[i] = NormalizeSpec(x)
		}
		return t
	}
	return v
}
