package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeTree(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for name, body := range files {
		p := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

var fixture = map[string]string{
	"go.mod": "module example.com/demo\n\ngo 1.22\n",
	"internal/low/low.go": `// Package low is the base layer. It has no deps.
package low

// Kind names a kind.
const KindA = "alpha"

// Thing is a thing. More detail follows.
type Thing struct{}

// Run runs the thing.
func (t *Thing) Run() {}

func (t *Thing) hidden() {}

func private() {}
`,
	"internal/low/low_test.go": "package low\n\nfunc TestIgnored() {}\n",
	"internal/high/high.go": `// Package high sits on low.
package high

import "example.com/demo/internal/low"

type Srv struct{ Handlers map[string]func() }

var factories = map[string]func(){}

func init() { factories[low.KindA] = newAlpha }

func newAlpha() {}

// Setup wires handlers.
func (s *Srv) Setup() {
	s.Handlers["ping"] = func() {}
}

// Info describes the module.
func (m *Mod) Info() Info { return Info{Name: "demo"} }

type Mod struct{}
type Info struct{ Name string }

// GroupCmd is the group.
func GroupCmd() {
	c := &cobra.Command{Use: "grp"}
	c.AddCommand(kidCmd())
}

func kidCmd() *cobra.Command { c := &cobra.Command{Use: "kid ARG"}; return c }
`,
}

func TestGenerateContent(t *testing.T) {
	out, err := Generate(writeTree(t, fixture))
	if err != nil {
		t.Fatal(err)
	}
	s := string(out)
	for _, want := range []string{
		"### `example.com/demo/internal/low`",
		"Package low is the base layer.",
		"Imports: `internal/low`",
		"type `Thing` - Thing is a thing.",
		"method `(*Thing).Run`",
		"const `KindA`",
		"| `grp kid` | `internal/high/high.go` (kidCmd) |",
		"| `ping` | `internal/high/high.go` (agent, in (*Srv).Setup) |",
		"| `demo` | `internal/high` (high.go) |",
		"| `alpha` | `internal/high/high.go` (newAlpha) |",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("missing %q in:\n%s", want, s)
		}
	}
	for _, bad := range []string{"hidden", "private", "TestIgnored", "More detail"} {
		if strings.Contains(s, bad) {
			t.Errorf("unexpected %q", bad)
		}
	}
	if strings.Index(s, "internal/low`\n") > strings.Index(s, "### `example.com/demo/internal/high`") {
		t.Error("low must come before high (dependency order)")
	}
}

func TestDeterministicAndBounded(t *testing.T) {
	root, err := findRepoRoot()
	if err != nil {
		t.Skip(err)
	}
	a, err := Generate(root)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		b, err := Generate(root)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(a, b) {
			t.Fatal("Generate is not deterministic")
		}
	}
	if n := bytes.Count(a, []byte("\n")); n > maxLines {
		t.Fatalf("codemap has %d lines, budget %d", n, maxLines)
	}
}

func findRepoRoot() (string, error) {
	return filepath.Abs("../..")
}

func TestCheckDetectsStaleness(t *testing.T) {
	root := writeTree(t, fixture)
	var so, se bytes.Buffer
	if code := run(root, true, &so, &se); code != 1 || !strings.Contains(se.String(), "go run ./tools/codemap") {
		t.Fatalf("missing file: code %d, stderr %q", code, se.String())
	}
	if code := run(root, false, &so, &se); code != 0 {
		t.Fatalf("write failed: %d %s", code, se.String())
	}
	se.Reset()
	if code := run(root, true, &so, &se); code != 0 {
		t.Fatalf("fresh file reported stale: %d %s", code, se.String())
	}
	// A new exported symbol makes the committed map stale.
	extra := filepath.Join(root, "internal/low/extra.go")
	if err := os.WriteFile(extra, []byte("package low\n\n// New is new.\nfunc New() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	se.Reset()
	if code := run(root, true, &so, &se); code != 1 || !strings.Contains(se.String(), "stale") {
		t.Fatalf("stale file not detected: %d %q", code, se.String())
	}
}
