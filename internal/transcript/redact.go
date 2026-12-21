package transcript

import (
	"bytes"
	"encoding/json"
	"regexp"
	"sort"
	"strings"
)

// Mask replaces a removed secret.
const Mask = "[redacted]"

// minSecret is the shortest literal value redacted: shorter ones would
// remove ordinary words.
const minSecret = 8

// urlCredIdx is the index of the URL-with-credentials pattern.
const urlCredIdx = 6

var secretPatterns = []*regexp.Regexp{
	regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----(?s:.*?)(?:-----END [A-Z ]*PRIVATE KEY-----|$)`),
	regexp.MustCompile(`\b(?:AKIA|ASIA|AGPA|AIDA|AROA)[0-9A-Z]{16}\b`),
	regexp.MustCompile(`\bgh[pousr]_[A-Za-z0-9]{20,}\b`),
	regexp.MustCompile(`\bgithub_pat_[A-Za-z0-9_]{20,}\b`),
	regexp.MustCompile(`\bya29\.[0-9A-Za-z_\-.]{20,}`),
	regexp.MustCompile(`\bsk-[A-Za-z0-9_\-]{20,}`),
	// user:password@host in any URL (database and proxy connection strings)
	regexp.MustCompile(`\b[a-zA-Z][a-zA-Z0-9+.\-]*://[^\s:/@"'<>]+:[^\s@/"'<>]+@`),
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
			// the same value as it appears inside a JSON string
			if e, err := json.Marshal(v); err == nil {
				if q := string(e[1 : len(e)-1]); q != v && !seen[q] {
					seen[q] = true
					l = append(l, q)
				}
			}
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

// RedactJSON redacts every string inside the JSON text raw (decoded first, so a
// secret that JSON escapes is found), then encodes it again. Text that is not
// JSON is redacted as it is.
func (r *Redactor) RedactJSON(raw string) string {
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.UseNumber() // numbers keep their exact text (no float rounding)
	var v any
	if dec.Decode(&v) != nil || dec.More() {
		return r.Redact(raw)
	}
	changed := false
	str := func(t string) string {
		if o := r.Redact(t); o != t {
			changed = true
			return o
		}
		return t
	}
	var walk func(any) any
	walk = func(x any) any {
		switch t := x.(type) {
		case string:
			return str(t)
		case []any:
			for i := range t {
				t[i] = walk(t[i])
			}
		case map[string]any:
			out := make(map[string]any, len(t))
			for k, e := range t {
				out[str(k)] = walk(e)
			}
			return out
		}
		return x
	}
	v = walk(v)
	if !changed {
		return raw // nothing to remove: the original bytes
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if enc.Encode(v) != nil {
		return r.Redact(raw)
	}
	return strings.TrimSpace(buf.String())
}

var secretName = regexp.MustCompile(`(?i)(KEY|SECRET|TOKEN|PASSWORD|PASSWD|CREDENTIAL|AUTH|SESSION)`)

// EnvSecrets picks the values to redact from an environment (KEY=VALUE): those
// whose name looks like a credential (KEY, SECRET, TOKEN, PASSWORD, ...), and
// any value that is a URL with credentials in it (DATABASE_URL=postgres://u:pw@h/db).
func EnvSecrets(environ []string) []string {
	var out []string
	for _, kv := range environ {
		k, v, ok := strings.Cut(kv, "=")
		if ok && (secretName.MatchString(k) || secretPatterns[urlCredIdx].MatchString(v)) {
			out = append(out, v)
		}
	}
	return out
}
