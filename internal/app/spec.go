package app

import (
	"fmt"
	"strings"

	"gopkg.in/yaml.v3"
)

// ParseSpecValue parses one --set style value as YAML, so lists and numbers
// work: "[s3:GetObject]" becomes a list, "5" a number. A YAML error or an
// empty result keeps the raw string. A bare unsigned run of digits with a
// leading zero ("012345678901", an AWS account id) or of 19 or more digits
// stays a string, because YAML would turn it into a float or an octal number
// and silently change the id. Everything else follows YAML: "0" is an int,
// "00" a string, "-012", "0x1F" and "1e5" are numbers.
func ParseSpecValue(v string) any {
	if d := strings.TrimSpace(v); isDigits(d) && ((len(d) > 1 && d[0] == '0') || len(d) > 18) {
		return d
	}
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

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}
