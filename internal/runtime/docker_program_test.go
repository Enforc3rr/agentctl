package runtime

import (
	"os"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"testing"
)

// A fake docker that answers `run ... sh -c 'command -v -- "$1"' sh PROGRAM`.
func TestDockerHasProgram(t *testing.T) {
	if goruntime.GOOS == "windows" {
		t.Skip("shell scripts")
	}
	dir := t.TempDir()
	log := filepath.Join(dir, "args")
	bin := filepath.Join(dir, "docker")
	script := "#!/bin/sh\necho \"$@\" > " + log + "\nfor a in \"$@\"; do last=$a; done\ncase \"$last\" in\n gcloud) echo /usr/bin/gcloud;;\n weird) echo gcloud;;\n *) echo 'not found' >&2; exit 1;;\nesac\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	d := Docker{Bin: bin}
	if err := d.HasProgram("img:1", "gcloud"); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(log)
	if !strings.Contains(string(b), "--network none") || !strings.Contains(string(b), "--entrypoint sh img:1") {
		t.Fatalf("the check must run with no network and no entrypoint: %s", b)
	}
	if err := d.HasProgram("img:1", "kubectl"); err == nil || !strings.Contains(err.Error(), "must contain it") {
		t.Fatalf("%v", err)
	}
	// a shell builtin or alias is not a program file
	if err := d.HasProgram("img:1", "weird"); err == nil {
		t.Fatal("accepted a non-path answer")
	}
}
