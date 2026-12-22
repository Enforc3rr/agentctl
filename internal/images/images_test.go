package images

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// exampleSpecs are the Dockerfiles kept in examples/docker, by folder.
var exampleSpecs = map[string]Spec{
	"claude-code":        {Kind: "claude-code"},
	"codex":              {Kind: "codex"},
	"claude-code-gcloud": {Kind: "claude-code", Tools: []string{"gcloud"}},
}

// TestExamplesMatchGenerator keeps examples/docker in step with the generator.
// UPDATE_EXAMPLES=1 rewrites them.
func TestExamplesMatchGenerator(t *testing.T) {
	for dir, spec := range exampleSpecs {
		b, err := Make(spec)
		if err != nil {
			t.Fatal(err)
		}
		p := filepath.Join("..", "..", "examples", "docker", dir, "Dockerfile")
		if os.Getenv("UPDATE_EXAMPLES") != "" {
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, b.Dockerfile, 0o644); err != nil {
				t.Fatal(err)
			}
			continue
		}
		ex, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		ex = bytes.ReplaceAll(ex, []byte("\r\n"), []byte("\n")) // a Windows checkout may use CRLF
		if !bytes.Equal(b.Dockerfile, ex) {
			t.Errorf("%s differs from the generator: run UPDATE_EXAMPLES=1 go test ./internal/images", p)
		}
	}
}

func TestPinnedAndChecked(t *testing.T) {
	from := regexp.MustCompile(`(?m)^FROM \S+@sha256:[0-9a-f]{64}`)
	for _, spec := range exampleSpecs {
		b, _ := Make(spec)
		s := string(b.Dockerfile)
		if !from.MatchString(s) {
			t.Errorf("%v: base not pinned by digest", spec)
		}
		if strings.Contains(s, "FROM node") || strings.Contains(s, "npm install") {
			t.Errorf("%v: no node or npm needed", spec)
		}
		if !strings.Contains(s, "sha512sum -c") {
			t.Errorf("%v: harness download not checked", spec)
		}
		if len(spec.Tools) > 0 && !strings.Contains(s, "sha256sum -c") {
			t.Errorf("%v: tool download not checked", spec)
		}
		if !strings.Contains(s, "USER node") {
			t.Errorf("%v: not non-root", spec)
		}
		if regexp.MustCompile(`\|\s*(ba)?sh\b`).MatchString(s) {
			t.Errorf("%v: pipes into a shell", spec)
		}
	}
	// Every pinned hash is the right length.
	for k, h := range harnesses {
		for a, p := range h.arch {
			if !regexp.MustCompile(`^[0-9a-f]{128}$`).MatchString(p.sha512) {
				t.Errorf("%s %s: bad sha512", k, a)
			}
		}
	}
}

func TestTagIsContentHash(t *testing.T) {
	a, _ := Make(Spec{Kind: "codex"})
	b, _ := Make(Spec{Kind: "codex", Tools: []string{"gcloud", "gcloud"}})
	c, _ := Make(Spec{Kind: "codex", Tools: []string{"gcloud"}})
	if a.Tag == b.Tag || b.Tag != c.Tag {
		t.Fatalf("tags: %s %s %s", a.Tag, b.Tag, c.Tag)
	}
	if !IsManagedTag("codex", a.Tag) || !IsManagedTag("codex", "agentctl/codex:local") || IsManagedTag("codex", "agentctl/claude-code:local") || IsManagedTag("codex", "mine/codex:1") {
		t.Fatal("IsManagedTag")
	}
	if LegacyTag("codex") != "agentctl/codex:local" || LegacyTag("byok") != "" {
		t.Fatal("legacy tag")
	}
}

func TestUnknownToolAndKind(t *testing.T) {
	_, err := Make(Spec{Kind: "codex", Tools: []string{"kubectl"}})
	var u *UnknownToolError
	if !errors.As(err, &u) || !strings.Contains(err.Error(), "--image") {
		t.Fatalf("got %v", err)
	}
	if _, err := Make(Spec{Kind: "byok"}); err == nil {
		t.Fatal("byok has no generated image")
	}
}

func TestSharedLayersOrder(t *testing.T) {
	// The tool layers come before the harness so agents with the same tools
	// share them whatever their harness.
	b, _ := Make(Spec{Kind: "claude-code", Tools: []string{"gcloud"}})
	s := string(b.Dockerfile)
	if strings.Index(s, "COPY --from=tool-gcloud") > strings.Index(s, "COPY --from=harness") {
		t.Fatal("tools must come before the harness")
	}
}
