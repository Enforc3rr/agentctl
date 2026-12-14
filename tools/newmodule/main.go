// Command newmodule scaffolds a new agentctl module.
//
//	go run ./tools/newmodule -name NAME            built-in: internal/modules/NAME, registration, strict fake stub in internal/fakes, docs/modules/NAME.md
//	go run ./tools/newmodule -name NAME -plugin    plugin: examples/modules/NAME (Go, plugin JSON protocol) and a README
//
// It refuses to overwrite anything and validates NAME. It only writes new
// files; it must not edit existing ones.
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
)

func main() {
	name := flag.String("name", "", "module name: lowercase letters and digits, starting with a letter (required)")
	plugin := flag.Bool("plugin", false, "scaffold an example plugin under examples/modules instead of a built-in module")
	root := flag.String("root", "", "repository root (default: nearest folder with go.mod)")
	flag.Parse()
	if *root == "" {
		r, err := findRoot()
		if err != nil {
			fmt.Fprintln(os.Stderr, "newmodule:", err)
			os.Exit(2)
		}
		*root = r
	}
	files, err := Scaffold(*root, *name, *plugin)
	if err != nil {
		fmt.Fprintln(os.Stderr, "newmodule:", err)
		os.Exit(1)
	}
	for _, f := range files {
		fmt.Println("created", f)
	}
	fmt.Println(next(*name, *plugin))
}

func findRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir, nil
		}
		if p := filepath.Dir(dir); p != dir {
			dir = p
			continue
		}
		return "", fmt.Errorf("no go.mod found above the current folder")
	}
}

func next(name string, plugin bool) string {
	if plugin {
		return fmt.Sprintf("\nNext: go build -o modules/agentctl-module-%[1]s ./examples/modules/%[1]s && go test ./examples/modules/%[1]s/", name)
	}
	return fmt.Sprintf("\nNext: implement the service client in internal/modules/%[1]s/%[1]s.go, then go build ./... && go test ./internal/modules/%[1]s/... ./internal/fakes/...\nAlso: grow the strict fake in internal/fakes/%[1]s.go (serving it from cmd/fakecloud is a manual step, only if e2e needs it), add a plan under docs/plans/, link docs/modules/%[1]s.md from the docs, and last run make codemap.", name)
}
