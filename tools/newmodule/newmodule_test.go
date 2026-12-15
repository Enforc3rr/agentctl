package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// fakeRepo is the minimum Scaffold needs to see.
func fakeRepo(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "internal", "modules", "all"), 0o755); err != nil {
		t.Fatal(err)
	}
	return root
}

func TestValidateName(t *testing.T) {
	for _, ok := range []string{"redis", "s3", "ab", "vault2"} {
		if err := ValidateName(ok); err != nil {
			t.Errorf("%q rejected: %v", ok, err)
		}
	}
	for _, bad := range []string{"", "a", "Redis", "my-mod", "my_mod", "../x", "9lives", "go", "func", "all", "main", "a b", strings.Repeat("a", 25), "über"} {
		if err := ValidateName(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestScaffoldBuiltin(t *testing.T) {
	root := fakeRepo(t)
	files, err := Scaffold(root, "redis", false)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"internal/modules/redis/redis.go", "internal/modules/redis/redis_test.go", "internal/modules/all/redis.go", "internal/fakes/redis.go", "internal/fakes/redis_test.go", "docs/modules/redis.md"}
	if strings.Join(files, ",") != strings.Join(want, ",") {
		t.Fatalf("files = %v", files)
	}
	b, _ := os.ReadFile(filepath.Join(root, "internal/modules/all/redis.go"))
	if !strings.Contains(string(b), `_ "github.com/Enforc3rr/agentctl/internal/modules/redis"`) {
		t.Fatalf("registration: %s", b)
	}
	b, _ = os.ReadFile(filepath.Join(root, "internal/modules/redis/redis.go"))
	if !strings.Contains(string(b), "type Redis struct") || strings.Contains(string(b), "<<") {
		t.Fatal("module not rendered")
	}
	// Second run refuses and changes nothing.
	if _, err := Scaffold(root, "redis", false); err == nil || !strings.Contains(err.Error(), "refusing to overwrite") {
		t.Fatalf("overwrite allowed: %v", err)
	}
}

func TestNextSteps(t *testing.T) {
	if n := next("redis", false); !strings.HasSuffix(n, "make codemap.") || !strings.Contains(n, "internal/fakes/redis.go") {
		t.Fatalf("next = %q", n)
	}
}

func TestScaffoldRefusesPartialOverwrite(t *testing.T) {
	root := fakeRepo(t)
	doc := filepath.Join(root, "docs", "modules", "redis.md")
	os.MkdirAll(filepath.Dir(doc), 0o755)
	os.WriteFile(doc, []byte("mine"), 0o644)
	if _, err := Scaffold(root, "redis", false); err == nil {
		t.Fatal("expected refusal")
	}
	if _, err := os.Stat(filepath.Join(root, "internal", "modules", "redis")); err == nil {
		t.Fatal("a refused run left files behind")
	}
	if b, _ := os.ReadFile(doc); string(b) != "mine" {
		t.Fatal("existing file changed")
	}
}

func TestScaffoldPlugin(t *testing.T) {
	root := t.TempDir()
	files, err := Scaffold(root, "redis", true)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 3 || files[2] != "examples/modules/redis/README.md" {
		t.Fatalf("files = %v", files)
	}
	if _, err := Scaffold(root, "redis", true); err == nil {
		t.Fatal("overwrite allowed")
	}
	if _, err := Scaffold(root, "aws", true); err == nil {
		t.Fatal("a plugin may not shadow a built-in")
	}
}

// The plugin template must stay a faithful copy of examples/modules/go-plugin.
func TestPluginTemplateMatchesExample(t *testing.T) {
	src, err := os.ReadFile(filepath.Join("..", "..", "examples", "modules", "go-plugin", "main.go"))
	if err != nil {
		t.Skip("example not found")
	}
	got, err := render("plugin.go.tmpl", newData("hello"))
	if err != nil {
		t.Fatal(err)
	}
	// Git may check files out with CRLF on Windows; compare content, not line endings.
	want := strings.ReplaceAll(string(src), "\r\n", "\n")
	want = strings.ReplaceAll(want, "examples/modules/go-plugin", "examples/modules/hello")
	if strings.ReplaceAll(string(got), "\r\n", "\n") != want {
		t.Fatal("tools/newmodule/templates/plugin.go.tmpl drifted from examples/modules/go-plugin/main.go; regenerate the template")
	}
}

// End to end: scaffold into a copy of the repo and build and test it.
func TestScaffoldBuildsAndPasses(t *testing.T) {
	if testing.Short() {
		t.Skip("short")
	}
	repo, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(repo, "internal", "modules", "all")); err != nil {
		t.Skip("not in the repository")
	}
	root := t.TempDir()
	copyTree(t, repo, root)
	if _, err := Scaffold(root, "zzdemo", false); err != nil {
		t.Fatal(err)
	}
	if _, err := Scaffold(root, "zzplug", true); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"build", "./..."},
		{"vet", "./internal/modules/zzdemo/...", "./internal/fakes/...", "./examples/modules/zzplug/..."},
		{"test", "./internal/modules/zzdemo/...", "./internal/fakes/...", "./examples/modules/zzplug/..."},
	} {
		cmd := exec.Command("go", args...)
		cmd.Dir = root
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("go %v: %v\n%s", args, err, out)
		}
	}
	// Check only the files the scaffold wrote: copied repo files may have CRLF
	// line endings on Windows, which gofmt reports.
	if out, err := exec.Command("gofmt", "-l", filepath.Join(root, "internal", "modules", "zzdemo"), filepath.Join(root, "internal", "fakes", "zzdemo.go"), filepath.Join(root, "internal", "fakes", "zzdemo_test.go"), filepath.Join(root, "examples", "modules", "zzplug")).CombinedOutput(); err != nil || len(out) > 0 {
		t.Fatalf("scaffold is not gofmt-clean: %v %s", err, out)
	}
}

func copyTree(t *testing.T, src, dst string) {
	t.Helper()
	err := filepath.WalkDir(src, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		if d.IsDir() {
			if d.Name() == ".git" || d.Name() == ".claude" || d.Name() == "node_modules" {
				return filepath.SkipDir
			}
			return os.MkdirAll(filepath.Join(dst, rel), 0o755)
		}
		if !d.Type().IsRegular() {
			return nil
		}
		if ext := filepath.Ext(p); ext != ".go" && ext != ".tmpl" && ext != ".mod" && ext != ".sum" && ext != ".json" && ext != ".md" && ext != ".txt" && filepath.Base(p) != "Dockerfile" {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(dst, rel), b, 0o644)
	})
	if err != nil {
		t.Fatal(err)
	}
}
