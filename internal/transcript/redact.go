package transcript

import (
	"regexp"
	"sort"
	"strings"
)

// Mask replaces a removed secret.
const Mask = "[redacted]"

// minSecret is the shortest literal value redacted: shorter ones would
// remove ordinary words.
const minSecret = 8

var secretPatterns = []*regexp.Regexp{
	regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----(?s:.*?)(?:-----END [A-Z ]*PRIVATE KEY-----|$)`),
	regexp.MustCompile(`\b(?:AKIA|ASIA|AGPA|AIDA|AROA)[0-9A-Z]{16}\b`),
	regexp.MustCompile(`\bgh[pousr]_[A-Za-z0-9]{20,}\b`),
	regexp.MustCompile(`\bgithub_pat_[A-Za-z0-9_]{20,}\b`),
	regexp.MustCompile(`\bya29\.[0-9A-Za-z_\-.]{20,}`),
	regexp.MustCompile(`\bsk-[A-Za-z0-9_\-]{20,}`),
	regexp.MustCompile(`(?i)\bbearer\s+[A-Za-z0-9._~+/\-]{24,}=*`),
}

// Redactor removes secrets from text: the literal values it was given (an API
// key, a control token, the agent's credential values) and common token
// formats (AWS access keys, GitHub tokens, Google ya29. tokens, Anthropic and
// OpenAI sk- keys, PEM private keys, long bearer tokens). It cannot know a
// secret that has neither form (a password a command prints).
type Redactor struct{ lits []string }

// NewRedactor returns a redactor for the literals (short ones are ignored).
func NewRedactor(literals ...string) *Redactor {
	seen := map[string]bool{}
	var l []string
	for _, v := range literals {
		if v = strings.TrimSpace(v); len(v) >= minSecret && !seen[v] {
			seen[v] = true
			l = append(l, v)
		}
	}
	sort.Slice(l, func(i, j int) bool { return len(l[i]) > len(l[j]) }) // longest first
	return &Redactor{lits: l}
}

// Redact returns s without the secrets. A nil Redactor still removes the
// common formats.
func (r *Redactor) Redact(s string) string {
	if s == "" {
		return s
	}
	if r != nil {
		for _, v := range r.lits {
			s = strings.ReplaceAll(s, v, Mask)
		}
	}
	for _, re := range secretPatterns {
		s = re.ReplaceAllString(s, Mask)
	}
	return s
}

var secretName = regexp.MustCompile(`(?i)(KEY|SECRET|TOKEN|PASSWORD|PASSWD|CREDENTIAL|AUTH|SESSION)`)

// EnvSecrets picks the values to redact from an environment (KEY=VALUE): those
// whose name looks like a credential (KEY, SECRET, TOKEN, PASSWORD, ...).
func EnvSecrets(environ []string) []string {
	var out []string
	for _, kv := range environ {
		k, v, ok := strings.Cut(kv, "=")
		if ok && secretName.MatchString(k) {
			out = append(out, v)
		}
	}
	return out
}
