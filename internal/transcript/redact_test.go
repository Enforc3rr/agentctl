package transcript

import (
	"strings"
	"testing"
)

func TestRedact(t *testing.T) {
	pem := "-----BEGIN RSA PRIVATE KEY-----\nMIIBOgIBAAJBAK\n-----END RSA PRIVATE KEY-----"
	cases := map[string]string{
		"aws AKIAIOSFODNN7EXAMPLE end":                           "AKIAIOSFODNN7EXAMPLE",
		"gh ghp_abcdefghijklmnopqrstuvwxyz0123456789":            "ghp_abcdefghijklmnopqrstuvwxyz0123456789",
		"pat github_pat_11ABCDEFG0abcdefghijklmnop_qrstuvw":      "github_pat_11ABCDEFG0abcdefghijklmnop_qrstuvw",
		"g ya29.a0AfH6SMBabcdefghijklmnopqrstuvwxyz":             "ya29.a0AfH6SMBabcdefghijklmnopqrstuvwxyz",
		"a sk-ant-api03-abcdefghijklmnopqrstuvwxyz":              "sk-ant-api03-abcdefghijklmnopqrstuvwxyz",
		"o sk-proj-abcdefghijklmnopqrstuvwxyz0123":               "sk-proj-abcdefghijklmnopqrstuvwxyz0123",
		"pem " + pem + " after":                                  "MIIBOgIBAAJBAK",
		"h Authorization: Bearer abcdefghijklmnopqrstuvwxyz0123": "abcdefghijklmnopqrstuvwxyz0123",
		"lit s3cr3t-value-123 end":                               "s3cr3t-value-123",
	}
	r := NewRedactor("s3cr3t-value-123", "short")
	for in, secret := range cases {
		got := r.Redact(in)
		if strings.Contains(got, secret) || !strings.Contains(got, Mask) {
			t.Errorf("%q -> %q", in, got)
		}
	}
	// Short literals and ordinary text stay; the truncated PEM goes to the end.
	if got := r.Redact("a short word, us-east-1, ghp_ no"); got != "a short word, us-east-1, ghp_ no" {
		t.Errorf("over-redacted: %q", got)
	}
	if got := r.Redact("-----BEGIN PRIVATE KEY-----\nabc"); strings.Contains(got, "abc") {
		t.Errorf("open pem: %q", got)
	}
	var nilR *Redactor
	if got := nilR.Redact("AKIAIOSFODNN7EXAMPLE"); got != Mask {
		t.Errorf("nil redactor: %q", got)
	}
}

func TestEnvSecrets(t *testing.T) {
	got := EnvSecrets([]string{"AWS_REGION=us-east-1", "AWS_SECRET_ACCESS_KEY=abc12345xyz", "PATH=/bin", "GITHUB_TOKEN=tok12345678", "BAD"})
	if len(got) != 2 || got[0] != "abc12345xyz" || got[1] != "tok12345678" {
		t.Errorf("%v", got)
	}
}

// Review finding 9: secrets that JSON escapes, and credentials inside URLs.
func TestRedactJSONAndURLs(t *testing.T) {
	secret := "pa\"ss\\word\nline-2-of-secret"
	r := NewRedactor(secret)
	raw := `{"cmd":"deploy","env":{"K":"pa\"ss\\word\nline-2-of-secret"},"list":["x"]}`
	for _, got := range []string{r.RedactJSON(raw), r.Redact(raw)} {
		if strings.Contains(got, "line-2-of-secret") || !strings.Contains(got, Mask) {
			t.Errorf("not redacted: %s", got)
		}
	}
	if got := r.RedactJSON(`{"a":"<b>"}`); got != `{"a":"<b>"}` {
		t.Errorf("html escaped: %s", got)
	}
	if got := r.RedactJSON("plain text AKIAIOSFODNN7EXAMPLE"); strings.Contains(got, "AKIA") {
		t.Errorf("%s", got)
	}
	for _, in := range []string{"conn postgres://admin:hunter2pw@db.internal:5432/app ok", "https://u:p%40ss@proxy:8080/x"} {
		if got := NewRedactor().Redact(in); strings.Contains(got, "hunter2pw") || strings.Contains(got, "p%40ss") || !strings.Contains(got, Mask) {
			t.Errorf("%q -> %q", in, got)
		}
	}
	if got := NewRedactor().Redact("see https://example.com/a:b and user@host.com"); got != "see https://example.com/a:b and user@host.com" {
		t.Errorf("over-redacted: %q", got)
	}
	env := EnvSecrets([]string{"DATABASE_URL=postgres://u:pw1234@db/x", "HOME_PAGE=https://example.com/", "PLAIN=hello"})
	if len(env) != 1 || !strings.Contains(env[0], "pw1234") {
		t.Errorf("%v", env)
	}
}

// Re-review N3: numbers are kept exactly and an unchanged input is returned as is.
func TestRedactJSONKeepsNumbersAndBytes(t *testing.T) {
	r := NewRedactor("topsecret-value")
	raw := `{ "id": 12345678901234567890, "f": 1.10, "e": 1E+3,  "s": "plain" }`
	if got := r.RedactJSON(raw); got != raw {
		t.Fatalf("unchanged input was rewritten: %s", got)
	}
	got := r.RedactJSON(`{"big": 12345678901234567890, "k": "topsecret-value", "f": 1.10}`)
	if !strings.Contains(got, "12345678901234567890") || !strings.Contains(got, "1.10") || strings.Contains(got, "topsecret") {
		t.Fatalf("%s", got)
	}
}
