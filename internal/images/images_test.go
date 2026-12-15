package images

import (
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"testing"
)

func TestExamplesMatchEmbedded(t *testing.T) {
	for _, k := range Kinds() {
		emb, err := Dockerfile(k)
		if err != nil {
			t.Fatal(err)
		}
		ex, err := os.ReadFile(filepath.Join("..", "..", "examples", "docker", k, "Dockerfile"))
		if err != nil {
			t.Fatal(err)
		}
		ex = bytes.ReplaceAll(ex, []byte("\r\n"), []byte("\n")) // a Windows checkout may use CRLF
		if !bytes.Equal(emb, ex) {
			t.Errorf("examples/docker/%s/Dockerfile differs from internal/images/%s/Dockerfile", k, k)
		}
	}
}

func TestPinned(t *testing.T) {
	from := regexp.MustCompile(`(?m)^FROM \S+@sha256:[0-9a-f]{64}$`)
	npm := regexp.MustCompile(`npm install -g \S+@\d+\.\d+\.\d+`)
	for _, k := range Kinds() {
		b, _ := Dockerfile(k)
		if !from.Match(b) {
			t.Errorf("%s: base image is not pinned by digest", k)
		}
		if !npm.Match(b) {
			t.Errorf("%s: npm package is not pinned to a version", k)
		}
		if !bytes.Contains(b, []byte("USER node")) {
			t.Errorf("%s: not non-root", k)
		}
	}
	if Tag("codex") != "agentctl/codex:local" || Tag("byok") != "" {
		t.Error("tags")
	}
}

func TestCRLFIsNormalised(t *testing.T) {
	b, _ := Dockerfile("codex")
	if bytes.Contains(b, []byte("\r")) {
		t.Fatal("Dockerfile() must return LF only")
	}
}
