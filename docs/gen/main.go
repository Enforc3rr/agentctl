// Command gen writes the CLI reference in docs/reference from the cobra
// command tree. Run it from the repo root:
//
//	go run ./docs/gen docs/reference
package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/Enforc3rr/agentctl/internal/cli"
)

func main() {
	out := "docs/reference"
	if len(os.Args) > 1 {
		out = os.Args[1]
	}
	if err := os.MkdirAll(out, 0o755); err != nil {
		fail(err)
	}
	root := cli.NewRoot()
	root.InitDefaultHelpCmd()
	root.InitDefaultCompletionCmd()
	var index bytes.Buffer
	index.WriteString("# Command reference\n\nGenerated from the command tree by `go run ./docs/gen`. Do not edit by hand.\n\n")
	walk(root, func(c *cobra.Command) {
		name := fileName(c)
		depth := strings.Count(c.CommandPath(), " ")
		fmt.Fprintf(&index, "%s- [`%s`](%s) %s\n", strings.Repeat("  ", depth), c.CommandPath(), name, c.Short)
		if err := os.WriteFile(filepath.Join(out, name), page(c), 0o644); err != nil {
			fail(err)
		}
	})
	if err := os.WriteFile(filepath.Join(out, "README.md"), index.Bytes(), 0o644); err != nil {
		fail(err)
	}
}

func walk(c *cobra.Command, fn func(*cobra.Command)) {
	if c.Hidden || c.Name() == "help" {
		return
	}
	fn(c)
	for _, sub := range c.Commands() {
		walk(sub, fn)
	}
}

func fileName(c *cobra.Command) string {
	return strings.ReplaceAll(c.CommandPath(), " ", "_") + ".md"
}

func page(c *cobra.Command) []byte {
	var b bytes.Buffer
	fmt.Fprintf(&b, "# %s\n\n%s\n\n", c.CommandPath(), c.Short)
	if c.Long != "" && c.Long != c.Short {
		fmt.Fprintf(&b, "%s\n\n", strings.TrimSpace(c.Long))
	}
	if c.Runnable() {
		fmt.Fprintf(&b, "```\n%s\n```\n\n", c.UseLine())
	}
	if len(c.Aliases) > 0 {
		fmt.Fprintf(&b, "Aliases: %s\n\n", strings.Join(c.Aliases, ", "))
	}
	if c.Example != "" {
		fmt.Fprintf(&b, "## Examples\n\n```\n%s\n```\n\n", strings.TrimRight(c.Example, "\n"))
	}
	if fl := c.NonInheritedFlags().FlagUsages(); strings.TrimSpace(fl) != "" {
		fmt.Fprintf(&b, "## Flags\n\n```\n%s```\n\n", fl)
	}
	if fl := c.InheritedFlags().FlagUsages(); strings.TrimSpace(fl) != "" {
		fmt.Fprintf(&b, "## Global flags\n\n```\n%s```\n\n", fl)
	}
	var subs []string
	for _, s := range c.Commands() {
		if s.Hidden || s.Name() == "help" {
			continue
		}
		subs = append(subs, fmt.Sprintf("- [`%s`](%s) %s", s.CommandPath(), fileName(s), s.Short))
	}
	if len(subs) > 0 {
		fmt.Fprintf(&b, "## Subcommands\n\n%s\n\n", strings.Join(subs, "\n"))
	}
	if c.HasParent() {
		p := c.Parent()
		fmt.Fprintf(&b, "See also: [`%s`](%s)\n", p.CommandPath(), fileName(p))
	}
	return b.Bytes()
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, err)
	os.Exit(1)
}
