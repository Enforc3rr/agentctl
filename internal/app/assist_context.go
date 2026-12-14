package app

import (
	"context"
	"fmt"
	"os"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/Enforc3rr/agentctl/internal/model"
)

// AssistDoctor returns the text of `agentctl doctor`; cli sets it (app cannot
// import cli). nil means no doctor section.
var AssistDoctor func(ctx context.Context) string

const redacted = "[redacted]"

// secretValues returns every secret value we know of: the stored secrets and
// the environment variables whose names say they hold one. They are removed
// from everything sent to a model and refused in every argument.
func secretValues(st *model.State) []string {
	seen := map[string]bool{}
	var out []string
	add := func(v string) {
		v = strings.TrimSpace(v)
		if len(v) >= 6 && !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	if st != nil {
		for _, v := range st.Secrets {
			add(v)
		}
	}
	for _, kv := range os.Environ() {
		k, v, _ := strings.Cut(kv, "=")
		u := strings.ToUpper(k)
		if len(v) >= 8 && (strings.Contains(u, "KEY") || strings.Contains(u, "TOKEN") || strings.Contains(u, "SECRET") || strings.Contains(u, "PASSWORD")) && !strings.HasSuffix(u, "_FILE") {
			add(v)
		}
	}
	// longest first, so a secret that contains another is replaced whole
	sort.Slice(out, func(i, j int) bool { return len(out[i]) > len(out[j]) })
	return out
}

// Redact removes secrets from s: the known values and anything that looks
// like a key, a token or a private key.
func Redact(s string, secrets []string) string {
	for _, v := range secrets {
		s = strings.ReplaceAll(s, v, redacted)
	}
	for _, re := range secretPatterns {
		s = re.ReplaceAllString(s, redacted)
	}
	return s
}

// redactTree copies a decoded YAML value, replacing the values of secret-like keys.
func redactTree(v any, secrets []string) any {
	switch x := v.(type) {
	case map[string]any:
		out := map[string]any{}
		for k, val := range x {
			if secretKey(k) {
				out[k] = redacted
				continue
			}
			out[k] = redactTree(val, secrets)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, val := range x {
			out[i] = redactTree(val, secrets)
		}
		return out
	case string:
		return Redact(x, secrets)
	}
	return v
}

func redactedYAML(v any, secrets []string, drop ...string) string {
	b, err := yaml.Marshal(v)
	if err != nil {
		return ""
	}
	var tree map[string]any
	if yaml.Unmarshal(b, &tree) != nil {
		return ""
	}
	for _, d := range drop {
		delete(tree, d)
	}
	out, _ := yaml.Marshal(redactTree(tree, secrets))
	return string(out)
}

// AssistContext builds the context text sent to the model: what exists, never
// what is secret. It is exactly what the user is shown before the first request.
func (a *App) AssistContext(ctx context.Context, st *model.State) string {
	secrets := secretValues(st)
	var b strings.Builder
	fmt.Fprintf(&b, "## Workspace %q\n\n### agentctl.yaml (secret-looking values redacted)\n```yaml\n%s```\n\n", a.WS.Config.Name, redactedYAML(a.WS.Config, secrets, "recipients", "version"))

	b.WriteString("### Agents (name, kind, runtime, status)\n")
	if len(st.Agents) == 0 {
		b.WriteString("none\n")
	}
	for _, ag := range st.Agents {
		line := fmt.Sprintf("- %s: kind=%s runtime=%s status=%s", ag.Name, ag.Kind, ag.Runtime.Type, ag.Status)
		if ag.Managed != nil {
			line += fmt.Sprintf(" managed(provider=%s model=%s access=%s)", ag.Managed.Provider, ag.Managed.Model, ag.Managed.Access)
		}
		b.WriteString(Redact(line, secrets) + "\n")
	}
	b.WriteString("\n### Roles\n")
	if len(st.Roles) == 0 {
		b.WriteString("none\n")
	}
	for _, r := range st.Roles {
		fmt.Fprintf(&b, "- %s (module %s): %s\n  spec: %s\n", r.Name, r.Module, Redact(r.Description, secrets), strings.TrimSpace(strings.ReplaceAll(redactedYAML(map[string]any{"spec": r.Spec}, secrets), "\n", "\n  ")))
	}
	b.WriteString("\n### Bindings (agent -> role)\n")
	names := map[string]string{}
	for _, ag := range st.Agents {
		names[ag.ID] = ag.Name
	}
	rnames := map[string]string{}
	for _, r := range st.Roles {
		rnames[r.ID] = r.Name
	}
	if len(st.Bindings) == 0 {
		b.WriteString("none\n")
	}
	for _, bd := range st.Bindings {
		fmt.Fprintf(&b, "- %s -> %s\n", names[bd.AgentID], rnames[bd.RoleID])
	}

	b.WriteString("\n### Modules\n")
	for _, m := range a.Modules() {
		fmt.Fprintf(&b, "- %s\n", m.Info().Name)
	}

	b.WriteString("\n### Secrets (values are never shown)\n")
	for _, p := range model.Providers {
		state := "not set"
		if st.Secrets[model.ProviderSecret(p)] != "" {
			state = "set"
		}
		fmt.Fprintf(&b, "- provider %s: %s\n", p, state)
	}
	var other []string
	for _, n := range st.SecretNames() {
		if !strings.HasPrefix(n, "provider/") {
			other = append(other, n)
		}
	}
	if len(other) > 0 {
		fmt.Fprintf(&b, "- other secrets (names only, all set): %s\n", strings.Join(other, ", "))
	}

	if AssistDoctor != nil {
		fmt.Fprintf(&b, "\n### agentctl doctor\n```\n%s```\n", Redact(strings.TrimRight(AssistDoctor(ctx), "\n")+"\n", secrets))
	}
	fmt.Fprintf(&b, "\n### Command reference (the only commands that can run)\n%s", AssistReference())
	return b.String()
}
