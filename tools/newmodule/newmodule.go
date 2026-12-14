package main

import (
	"embed"
	"errors"
	"fmt"
	"go/format"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"text/template"
)

//go:embed templates/*.tmpl
var templates embed.FS

var nameRe = regexp.MustCompile(`^[a-z][a-z0-9]{1,23}$`)

// reserved are names that would clash with packages, directories or words
// that already mean something in agentctl.
var reserved = map[string]bool{
	"all": true, "module": true, "modules": true, "main": true, "test": true,
	"internal": true, "fakes": true, "model": true, "app": true, "cli": true,
	"tui": true, "control": true, "runtime": true, "workspace": true,
	"agent": true, "role": true, "plugin": true, "builtin": true,
}

// ValidateName reports why name cannot be a module name.
func ValidateName(name string) error {
	switch {
	case name == "":
		return errors.New("-name is required")
	case !nameRe.MatchString(name):
		return fmt.Errorf("invalid name %q: use 2 to 24 lowercase letters or digits, starting with a letter", name)
	case token.IsKeyword(name) || reserved[name]:
		return fmt.Errorf("invalid name %q: it is reserved", name)
	}
	return nil
}

type data struct {
	Name  string // aws
	Type  string // Aws
	Upper string // AWS
}

func newData(name string) data {
	return data{Name: name, Type: strings.ToUpper(name[:1]) + name[1:], Upper: strings.ToUpper(name)}
}

type output struct{ path, tmpl string }

func render(tmpl string, d data) ([]byte, error) {
	b, err := templates.ReadFile("templates/" + tmpl)
	if err != nil {
		return nil, err
	}
	t, err := template.New(tmpl).Delims("<<", ">>").Option("missingkey=error").Parse(strings.ReplaceAll(string(b), "\r\n", "\n")) // CRLF checkouts on Windows
	if err != nil {
		return nil, err
	}
	var sb strings.Builder
	if err := t.Execute(&sb, d); err != nil {
		return nil, err
	}
	if strings.Contains(tmpl, ".go.") {
		return format.Source([]byte(sb.String()))
	}
	return []byte(sb.String()), nil
}

const pluginReadme = `# agentctl-module-%[1]s

A Go plugin for agentctl, scaffolded by tools/newmodule from examples/modules/go-plugin. It speaks the plugin JSON protocol: agentctl runs it as ` + "`agentctl-module-%[1]s <method>`" + `, writes one JSON request to stdin and reads one JSON response from stdout. See docs/writing-a-module.md for the methods and capabilities.

## Build and install

` + "```sh" + `
go build -o modules/agentctl-module-%[1]s ./examples/modules/%[1]s
agentctl module trust %[1]s
agentctl module info %[1]s
` + "```" + `

Put the binary on PATH or in the workspace modules/ folder. On Windows it must be named agentctl-module-%[1]s.exe.

## Develop

- main.go defines its own copies of the protocol types, so it does not import agentctl. Replace the "greeting" service in handle() with the real one.
- main_test.go runs the whole bind, credentials, unbind round trip through handle(). Keep it passing: ` + "`go test ./examples/modules/%[1]s/`" + `.
`

// Scaffold writes the files for a new module under root and returns their
// paths relative to root. It writes nothing when any target exists.
func Scaffold(root, name string, plugin bool) ([]string, error) {
	if err := ValidateName(name); err != nil {
		return nil, err
	}
	d := newData(name)
	var outs []output
	if plugin {
		outs = []output{
			{filepath.Join("examples", "modules", name, "main.go"), "plugin.go.tmpl"},
			{filepath.Join("examples", "modules", name, "main_test.go"), "plugin_test.go.tmpl"},
			{filepath.Join("examples", "modules", name, "README.md"), ""},
		}
		for _, b := range []string{"aws", "gcp", "github", "kubernetes"} {
			if name == b {
				return nil, fmt.Errorf("%q is a built-in module; a plugin cannot replace it", name)
			}
		}
	} else {
		outs = []output{
			{filepath.Join("internal", "modules", name, name+".go"), "module.go.tmpl"},
			{filepath.Join("internal", "modules", name, name+"_test.go"), "module_test.go.tmpl"},
			{filepath.Join("internal", "modules", "all", name+".go"), "all.go.tmpl"},
			{filepath.Join("internal", "fakes", name+".go"), "fake.go.tmpl"},
			{filepath.Join("internal", "fakes", name+"_test.go"), "fake_test.go.tmpl"},
			{filepath.Join("docs", "modules", name+".md"), "module.md.tmpl"},
		}
	}
	if _, err := os.Stat(filepath.Join(root, "internal", "modules", "all")); err != nil && !plugin {
		return nil, fmt.Errorf("%s does not look like the agentctl repository (no internal/modules/all)", root)
	}
	contents := make([][]byte, len(outs))
	for i, o := range outs {
		if _, err := os.Lstat(filepath.Join(root, o.path)); err == nil {
			return nil, fmt.Errorf("refusing to overwrite %s", o.path)
		}
		switch o.tmpl {
		case "":
			contents[i] = []byte(fmt.Sprintf(pluginReadme, name))
		default:
			b, err := render(o.tmpl, d)
			if err != nil {
				return nil, err
			}
			contents[i] = b
		}
	}
	if !plugin {
		if _, err := os.Lstat(filepath.Join(root, "internal", "modules", name)); err == nil {
			return nil, fmt.Errorf("refusing to overwrite internal/modules/%s", name)
		}
	}
	var created []string
	for i, o := range outs {
		full := filepath.Join(root, o.path)
		err := os.MkdirAll(filepath.Dir(full), 0o755)
		if err == nil {
			err = writeNew(full, contents[i])
		}
		if err != nil {
			for _, c := range created {
				os.Remove(filepath.Join(root, c))
			}
			return nil, err
		}
		created = append(created, o.path)
	}
	out := make([]string, len(created))
	for i, c := range created {
		out[i] = filepath.ToSlash(c)
	}
	return out, nil
}

func writeNew(path string, b []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.Write(b); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}
