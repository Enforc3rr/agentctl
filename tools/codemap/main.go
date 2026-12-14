// Command codemap generates docs/codemap.md, a one-file map of every package
// under cmd/, internal/ and tools/ (exported names by file, internal imports,
// and a "where is X" index), using only go/parser, go/ast and go/doc.
//
// `go run ./tools/codemap` rewrites the file; `-check` exits 1 when it is
// stale. The output is deterministic. It must not need the network or any
// dependency outside the standard library.
package main

import (
	"bytes"
	"flag"
	"fmt"
	"os"
	"path/filepath"
)

const outFile = "docs/codemap.md"

func main() {
	check := flag.Bool("check", false, "exit 1 if "+outFile+" is stale instead of writing it")
	root := flag.String("root", "", "repository root (default: nearest folder with go.mod)")
	flag.Parse()
	os.Exit(run(*root, *check, os.Stdout, os.Stderr))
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
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf("no go.mod found above the current folder")
		}
		dir = parent
	}
}

func run(root string, check bool, stdout, stderr interface{ Write([]byte) (int, error) }) int {
	if root == "" {
		var err error
		if root, err = findRoot(); err != nil {
			fmt.Fprintln(stderr, "codemap:", err)
			return 2
		}
	}
	out, err := Generate(root)
	if err != nil {
		fmt.Fprintln(stderr, "codemap:", err)
		return 2
	}
	target := filepath.Join(root, filepath.FromSlash(outFile))
	if check {
		cur, err := os.ReadFile(target)
		if err != nil || !bytes.Equal(cur, out) {
			fmt.Fprintf(stderr, "%s is stale. Run `go run ./tools/codemap` (or `make codemap`) and commit the result.\n", outFile)
			return 1
		}
		fmt.Fprintf(stdout, "%s is up to date\n", outFile)
		return 0
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		fmt.Fprintln(stderr, "codemap:", err)
		return 2
	}
	if err := os.WriteFile(target, out, 0o644); err != nil {
		fmt.Fprintln(stderr, "codemap:", err)
		return 2
	}
	fmt.Fprintf(stdout, "wrote %s (%d lines)\n", outFile, bytes.Count(out, []byte("\n")))
	return 0
}
