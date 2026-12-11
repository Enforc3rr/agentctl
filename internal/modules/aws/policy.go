package aws

import (
	"encoding/json"
	"fmt"
	"net/url"
	"reflect"
	"regexp"
	"sort"
	"strings"

	"github.com/Enforc3rr/agentctl/internal/module"
)

// InlinePolicyName is the inline policy agentctl manages on each agent role.
const InlinePolicyName = "agentctl-inline"

var actionRe = regexp.MustCompile(`^(\*|[A-Za-z0-9-]+:[A-Za-z0-9*?]+)$`)

// RoleName builds the IAM role name for an agent+role (max 64 chars).
func RoleName(prefix, agent, role string) string {
	return module.ShortName(64, prefix+agent+"--"+role)
}

// TrustPolicy lets principal assume the role.
func TrustPolicy(principal string) string {
	doc := map[string]any{
		"Version": "2012-10-17",
		"Statement": []any{map[string]any{
			"Effect":    "Allow",
			"Principal": map[string]any{"AWS": principal},
			"Action":    "sts:AssumeRole",
		}},
	}
	b, _ := json.Marshal(doc)
	return string(b)
}

// InlinePolicy builds the inline policy from actions, resources and raw
// statements. It returns "" when there is nothing to allow.
func InlinePolicy(actions, resources []string, statements []map[string]any) string {
	var stmts []any
	if len(actions) > 0 {
		if len(resources) == 0 {
			resources = []string{"*"}
		}
		stmts = append(stmts, map[string]any{
			"Sid":      "AgentctlActions",
			"Effect":   "Allow",
			"Action":   actions,
			"Resource": resources,
		})
	}
	for _, s := range statements {
		stmts = append(stmts, s)
	}
	if len(stmts) == 0 {
		return ""
	}
	b, _ := json.Marshal(map[string]any{"Version": "2012-10-17", "Statement": stmts})
	return string(b)
}

// SamePolicy compares two policy documents (either may be URL-encoded, as IAM returns them).
func SamePolicy(a, b string) bool {
	var x, y any
	if err := json.Unmarshal([]byte(decodeDoc(a)), &x); err != nil {
		return false
	}
	if err := json.Unmarshal([]byte(decodeDoc(b)), &y); err != nil {
		return false
	}
	return reflect.DeepEqual(x, y)
}

func decodeDoc(s string) string {
	if strings.HasPrefix(strings.TrimSpace(s), "%7B") || strings.HasPrefix(strings.TrimSpace(s), "%7b") {
		if d, err := url.QueryUnescape(s); err == nil {
			return d
		}
	}
	return s
}

// DescribePolicy turns a policy document into readable lines like
// "allow s3:GetObject on arn:aws:s3:::bucket/*".
func DescribePolicy(doc string) []string {
	var d struct {
		Statement json.RawMessage `json:"Statement"`
	}
	if err := json.Unmarshal([]byte(decodeDoc(doc)), &d); err != nil {
		return []string{"(unreadable policy)"}
	}
	var stmts []map[string]any
	if err := json.Unmarshal(d.Statement, &stmts); err != nil {
		var one map[string]any
		if err := json.Unmarshal(d.Statement, &one); err != nil {
			return []string{"(unreadable policy)"}
		}
		stmts = []map[string]any{one}
	}
	var out []string
	for _, s := range stmts {
		effect := strings.ToLower(fmt.Sprint(s["Effect"]))
		acts := anyList(s["Action"])
		if len(acts) == 0 {
			if na := anyList(s["NotAction"]); len(na) > 0 {
				acts = []string{"everything except " + strings.Join(na, ",")}
			}
		}
		res := anyList(s["Resource"])
		if len(res) == 0 {
			res = []string{"*"}
		}
		for _, a := range acts {
			out = append(out, fmt.Sprintf("%s %s on %s", effect, a, strings.Join(res, ", ")))
		}
	}
	return out
}

func anyList(v any) []string {
	switch t := v.(type) {
	case string:
		return []string{t}
	case []any:
		var out []string
		for _, x := range t {
			out = append(out, fmt.Sprint(x))
		}
		return out
	}
	return nil
}

// ParsePolicyJS parses the AWS policy generator's policies.js into action permissions.
func ParsePolicyJS(data []byte) ([]module.Permission, error) {
	s := strings.TrimSpace(string(data))
	if i := strings.Index(s, "="); i >= 0 && strings.HasPrefix(s, "app.") {
		s = s[i+1:]
	}
	s = strings.TrimSuffix(strings.TrimSpace(s), ";")
	var cfg struct {
		ServiceMap map[string]struct {
			StringPrefix string   `json:"StringPrefix"`
			Actions      []string `json:"Actions"`
		} `json:"serviceMap"`
	}
	if err := json.Unmarshal([]byte(s), &cfg); err != nil {
		return nil, fmt.Errorf("parse policies.js: %w", err)
	}
	seen := map[string]bool{}
	var out []module.Permission
	for svc, m := range cfg.ServiceMap {
		for _, a := range m.Actions {
			id := m.StringPrefix + ":" + a
			if seen[id] {
				continue
			}
			seen[id] = true
			out = append(out, module.Permission{ID: id, Kind: "action", Title: svc})
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("policies.js held no actions")
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func contains(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}
