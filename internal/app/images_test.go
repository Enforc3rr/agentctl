package app

import (
	"errors"
	"os"
	"path/filepath"
	goruntime "runtime"
	"testing"
)

func fakeDockerLabels(t *testing.T, inspect string) {
	t.Helper()
	if goruntime.GOOS == "windows" {
		t.Skip("shell scripts")
	}
	p := filepath.Join(t.TempDir(), "docker")
	script := "#!/bin/sh\ncase \"$1\" in\nversion) echo 27;;\nimage) " + inspect + ";;\n*) exit 1;;\nesac\n"
	if err := os.WriteFile(p, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AGENTCTL_DOCKER", p)
}

func TestCheckImageTrustsOnlyLabelledImages(t *testing.T) {
	a := newApp(t)
	want, _ := dockerfileHash("codex")
	fakeDockerLabels(t, "echo 'agentctl "+want+"'")
	if err := a.CheckImage("codex"); err != nil {
		t.Fatalf("labelled image: %v", err)
	}
	// someone's own image with the tag, or one from an older Dockerfile
	for _, out := range []string{"echo ' '", "echo 'agentctl deadbeef'", "echo 'other " + want + "'"} {
		fakeDockerLabels(t, out)
		var nb *ImageNotBuilt
		if err := a.CheckImage("codex"); !errors.As(err, &nb) || !nb.Untrusted {
			t.Fatalf("%s: %v", out, err)
		}
	}
	// missing: inspect fails with a message that matches no known text
	fakeDockerLabels(t, "echo 'lokalisiert: Fehler' >&2; exit 1")
	var nb *ImageNotBuilt
	if err := a.CheckImage("codex"); !errors.As(err, &nb) || nb.Untrusted || !errors.Is(err, ErrImageNotBuilt) {
		t.Fatalf("missing: %v", err)
	}
}
