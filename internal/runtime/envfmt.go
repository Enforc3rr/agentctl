package runtime

import (
	"sort"
	"strings"
)

// ValidEnvKey reports whether k is a portable environment variable name.
func ValidEnvKey(k string) bool {
	if k == "" {
		return false
	}
	for i, r := range k {
		if !(r == '_' || (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z') || (i > 0 && r >= '0' && r <= '9')) {
			return false
		}
	}
	return true
}

// SortedKeys returns the map's keys in order.
func SortedKeys(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// DotenvLine renders KEY=VALUE for a .env file. Values with newlines, quotes,
// backslashes, '#' or surrounding spaces are double-quoted and escaped so one
// value can never turn into extra lines.
func DotenvLine(k, v string) string {
	if !strings.ContainsAny(v, "\n\r\"\\#'`$") && strings.TrimSpace(v) == v {
		return k + "=" + v
	}
	r := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`, "\r", `\r`, "$", `\$`, "`", "\\`")
	return k + `="` + r.Replace(v) + `"`
}
