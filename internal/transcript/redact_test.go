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
