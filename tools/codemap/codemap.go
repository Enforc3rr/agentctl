package main

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/doc"
	"go/parser"
	"go/token"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// maxLines is the size budget for the generated file. Generate tries
// progressively terser layouts until the output fits.
const maxLines = 1500

type symbol struct {
	Kind string // type, func, method, const, var
	Name string
	Doc  string // first sentence, may be empty
}

type fileInfo struct {
	Name    string
	Symbols []symbol
}

type pkgInfo struct {
	ImportPath string
	Dir        string // slash path relative to root
	Synopsis   string
	Files      []fileInfo
	Imports    []string // internal import paths, sorted
}

type indexEntry struct{ Key, Where, Note string }

type index struct {
	Commands []indexEntry
	Messages []indexEntry
	Modules  []indexEntry
	Kinds    []indexEntry
}

// parsed keeps the ASTs the index builder needs.
type parsed struct {
	fset  *token.FileSet
	files map[string][]*ast.File // by package dir
	// docFiles are separate copies of the same files for go/doc, which
	// rewrites the ASTs it is given.
	docFiles map[string][]*ast.File
	names    map[*ast.File]string // file -> slash path relative to root
}

// Generate returns the contents of docs/codemap.md for the module at root.
func Generate(root string) ([]byte, error) {
	modPath, err := modulePath(root)
	if err != nil {
		return nil, err
	}
	p := &parsed{fset: token.NewFileSet(), files: map[string][]*ast.File{}, docFiles: map[string][]*ast.File{}, names: map[*ast.File]string{}}
	var dirs []string
	for _, top := range []string{"cmd", "internal", "tools"} {
		base := filepath.Join(root, top)
		if _, err := os.Stat(base); err != nil {
			continue
		}
		err := filepath.WalkDir(base, func(fp string, d os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if d.Name() == "testdata" || strings.HasPrefix(d.Name(), ".") {
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(d.Name(), ".go") || strings.HasSuffix(d.Name(), "_test.go") {
				return nil
			}
			f, err := parser.ParseFile(p.fset, fp, nil, parser.ParseComments)
			if err != nil {
				return err
			}
			df, err := parser.ParseFile(p.fset, fp, nil, parser.ParseComments)
			if err != nil {
				return err
			}
			rel, _ := filepath.Rel(root, fp)
			rel = filepath.ToSlash(rel)
			dir := path.Dir(rel)
			if _, ok := p.files[dir]; !ok {
				dirs = append(dirs, dir)
			}
			p.files[dir] = append(p.files[dir], f)
			p.docFiles[dir] = append(p.docFiles[dir], df)
			p.names[f] = rel
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	sort.Strings(dirs)
	var pkgs []*pkgInfo
	for _, dir := range dirs {
		pkgs = append(pkgs, buildPackage(p, modPath, dir))
	}
	pkgs = sortByDeps(pkgs)
	idx := buildIndex(p, modPath, dirs)
	for level := 0; level <= 2; level++ {
		out := render(modPath, pkgs, idx, level)
		if bytes.Count(out, []byte("\n")) <= maxLines || level == 2 {
			return out, nil
		}
	}
	return nil, nil
}

func modulePath(root string) (string, error) {
	b, err := os.ReadFile(filepath.Join(root, "go.mod"))
	if err != nil {
		return "", err
	}
	for _, l := range strings.Split(string(b), "\n") {
		if rest, ok := strings.CutPrefix(strings.TrimSpace(l), "module "); ok {
			return strings.Trim(strings.TrimSpace(rest), `"`), nil
		}
	}
	return "", fmt.Errorf("no module line in go.mod under %s", root)
}

func firstSentence(text string) string {
	var p doc.Package
	s := p.Synopsis(text)
	return strings.Join(strings.Fields(s), " ")
}

func buildPackage(p *parsed, modPath, dir string) *pkgInfo {
	files := p.files[dir]
	sort.Slice(files, func(i, j int) bool { return p.names[files[i]] < p.names[files[j]] })
	ip := modPath + "/" + dir
	info := &pkgInfo{ImportPath: ip, Dir: dir}
	if dp, err := doc.NewFromFiles(p.fset, p.docFiles[dir], ip); err == nil {
		info.Synopsis = firstSentence(dp.Doc)
	}
	imports := map[string]bool{}
	for _, f := range files {
		fi := fileInfo{Name: path.Base(p.names[f])}
		for _, im := range f.Imports {
			v, _ := strconv.Unquote(im.Path.Value)
			if strings.HasPrefix(v, modPath+"/") && v != ip {
				imports[v] = true
			}
		}
		for _, decl := range f.Decls {
			switch d := decl.(type) {
			case *ast.FuncDecl:
				if !d.Name.IsExported() {
					continue
				}
				if d.Recv == nil {
					fi.Symbols = append(fi.Symbols, symbol{"func", d.Name.Name, firstSentence(d.Doc.Text())})
					continue
				}
				recv, ptr := recvName(d.Recv.List[0].Type)
				if !ast.IsExported(recv) {
					continue
				}
				name := recv
				if ptr {
					name = "*" + recv
				}
				fi.Symbols = append(fi.Symbols, symbol{"method", "(" + name + ")." + d.Name.Name, firstSentence(d.Doc.Text())})
			case *ast.GenDecl:
				for _, spec := range d.Specs {
					switch s := spec.(type) {
					case *ast.TypeSpec:
						if s.Name.IsExported() {
							fi.Symbols = append(fi.Symbols, symbol{"type", s.Name.Name, firstSentence(pick(s.Doc, d.Doc, len(d.Specs) == 1).Text())})
						}
					case *ast.ValueSpec:
						kind := "var"
						if d.Tok == token.CONST {
							kind = "const"
						}
						for _, n := range s.Names {
							if n.IsExported() {
								g := s.Doc
								if g == nil {
									g = d.Doc
								}
								fi.Symbols = append(fi.Symbols, symbol{kind, n.Name, firstSentence(g.Text())})
							}
						}
					}
				}
			}
		}
		if len(fi.Symbols) > 0 {
			info.Files = append(info.Files, fi)
		}
	}
	for k := range imports {
		info.Imports = append(info.Imports, k)
	}
	sort.Strings(info.Imports)
	return info
}

func pick(own, group *ast.CommentGroup, single bool) *ast.CommentGroup {
	if own != nil || !single {
		return own
	}
	return group
}

func recvName(e ast.Expr) (string, bool) {
	switch t := e.(type) {
	case *ast.StarExpr:
		n, _ := recvName(t.X)
		return n, true
	case *ast.IndexExpr:
		return recvName(t.X)
	case *ast.IndexListExpr:
		return recvName(t.X)
	case *ast.Ident:
		return t.Name, false
	}
	return "", false
}

// sortByDeps orders packages so every package comes after the internal
// packages it imports; ties break by import path.
func sortByDeps(pkgs []*pkgInfo) []*pkgInfo {
	byPath := map[string]*pkgInfo{}
	for _, p := range pkgs {
		byPath[p.ImportPath] = p
	}
	done := map[string]bool{}
	visiting := map[string]bool{}
	var out []*pkgInfo
	var visit func(p *pkgInfo)
	visit = func(p *pkgInfo) {
		if done[p.ImportPath] || visiting[p.ImportPath] {
			return
		}
		visiting[p.ImportPath] = true
		for _, im := range p.Imports {
			if d := byPath[im]; d != nil {
				visit(d)
			}
		}
		done[p.ImportPath] = true
		out = append(out, p)
	}
	sorted := append([]*pkgInfo(nil), pkgs...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].ImportPath < sorted[j].ImportPath })
	for _, p := range sorted {
		visit(p)
	}
	return out
}

// --- the "where is X" index ---

func buildIndex(p *parsed, modPath string, dirs []string) index {
	var idx index
	consts := map[string]string{}
	funcFile := map[string]string{} // dir + "\x00" + func name -> file
	for _, dir := range dirs {
		for _, f := range p.files[dir] {
			for _, decl := range f.Decls {
				switch d := decl.(type) {
				case *ast.FuncDecl:
					if d.Recv == nil {
						funcFile[dir+"\x00"+d.Name.Name] = p.names[f]
					}
				case *ast.GenDecl:
					if d.Tok != token.CONST {
						continue
					}
					for _, s := range d.Specs {
						vs := s.(*ast.ValueSpec)
						if len(vs.Names) == 1 && len(vs.Values) == 1 {
							if bl, ok := vs.Values[0].(*ast.BasicLit); ok && bl.Kind == token.STRING {
								consts[vs.Names[0].Name], _ = strconv.Unquote(bl.Value)
							}
						}
					}
				}
			}
		}
	}
	parentOf := map[string]string{} // constructor func name -> parent command
	for _, dir := range dirs {
		for _, f := range p.files[dir] {
			for _, decl := range f.Decls {
				if fd, ok := decl.(*ast.FuncDecl); ok && fd.Body != nil {
					for _, kid := range groupKids(fd) {
						parentOf[kid] = groupUse(fd)
					}
				}
			}
		}
	}
	for _, dir := range dirs {
		for _, f := range p.files[dir] {
			rel := p.names[f]
			for _, decl := range f.Decls {
				fd, ok := decl.(*ast.FuncDecl)
				if !ok || fd.Body == nil {
					continue
				}
				idx.Commands = append(idx.Commands, cobraCommands(p, fd, rel, parentOf[fd.Name.Name])...)
				idx.Messages = append(idx.Messages, messageHandlers(p, fd, rel)...)
				if fd.Name.Name == "Info" && fd.Recv != nil {
					if name := infoName(fd); name != "" {
						idx.Modules = append(idx.Modules, indexEntry{Key: name, Where: dir, Note: path.Base(rel)})
					}
				}
			}
			idx.Kinds = append(idx.Kinds, driverKinds(p, f, dir, rel, consts, funcFile)...)
		}
	}
	for _, l := range []*[]indexEntry{&idx.Commands, &idx.Messages, &idx.Modules, &idx.Kinds} {
		sort.Slice(*l, func(i, j int) bool {
			a, b := (*l)[i], (*l)[j]
			if a.Key != b.Key {
				return a.Key < b.Key
			}
			return a.Where < b.Where
		})
	}
	return idx
}

func isCobraLit(e ast.Expr) (*ast.CompositeLit, bool) {
	if u, ok := e.(*ast.UnaryExpr); ok {
		e = u.X
	}
	cl, ok := e.(*ast.CompositeLit)
	if !ok {
		return nil, false
	}
	sel, ok := cl.Type.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != "Command" {
		return nil, false
	}
	if x, ok := sel.X.(*ast.Ident); !ok || x.Name != "cobra" {
		return nil, false
	}
	return cl, true
}

func useOf(cl *ast.CompositeLit) string {
	for _, el := range cl.Elts {
		kv, ok := el.(*ast.KeyValueExpr)
		if !ok {
			continue
		}
		if k, ok := kv.Key.(*ast.Ident); ok && k.Name == "Use" {
			if bl, ok := kv.Value.(*ast.BasicLit); ok {
				s, _ := strconv.Unquote(bl.Value)
				if f := strings.Fields(s); len(f) > 0 {
					return f[0]
				}
			}
		}
	}
	return ""
}

// cobraCommands finds `Use:` strings in one function. A literal assigned to
// `c` in a function that calls c.AddCommand is treated as the parent group of
// the other commands built in that function ("agent start").
func cobraCommands(p *parsed, fd *ast.FuncDecl, rel, outer string) []indexEntry {
	type found struct {
		use  string
		line int
		isC  bool
	}
	var all []found
	hasAdd := false
	ast.Inspect(fd.Body, func(n ast.Node) bool {
		switch t := n.(type) {
		case *ast.AssignStmt:
			if len(t.Lhs) == 1 && len(t.Rhs) == 1 {
				if cl, ok := isCobraLit(t.Rhs[0]); ok {
					id, isId := t.Lhs[0].(*ast.Ident)
					all = append(all, found{useOf(cl), p.fset.Position(cl.Pos()).Line, isId && id.Name == "c"})
					return false
				}
			}
		case *ast.CallExpr:
			if sel, ok := t.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "AddCommand" {
				if x, ok := sel.X.(*ast.Ident); ok && x.Name == "c" {
					hasAdd = true
				}
			}
		case *ast.CompositeLit:
			if cl, ok := isCobraLit(t); ok {
				all = append(all, found{useOf(cl), p.fset.Position(cl.Pos()).Line, false})
			}
		}
		return true
	})
	parent := outer
	if hasAdd {
		for _, f := range all {
			if f.isC {
				parent = f.use
			}
		}
	}
	var out []indexEntry
	seen := map[int]bool{}
	for _, f := range all {
		if f.use == "" || f.use == "agentctl" || seen[f.line] {
			continue
		}
		seen[f.line] = true
		name := f.use
		if parent != "" && !f.isC {
			name = parent + " " + f.use
		} else if f.isC && outer != "" {
			name = outer + " " + f.use
		}
		out = append(out, indexEntry{Key: name, Where: rel, Note: fd.Name.Name})
	}
	return out
}

func funcLabel(fd *ast.FuncDecl) string {
	if fd.Recv == nil {
		return fd.Name.Name
	}
	r, ptr := recvName(fd.Recv.List[0].Type)
	if ptr {
		r = "*" + r
	}
	return "(" + r + ")." + fd.Name.Name
}

// messageHandlers finds `x.Handlers["type"] = ...` and
// `x.OpHandlers["type"] = ...` assignments.
func messageHandlers(p *parsed, fd *ast.FuncDecl, rel string) []indexEntry {
	var out []indexEntry
	ast.Inspect(fd.Body, func(n ast.Node) bool {
		as, ok := n.(*ast.AssignStmt)
		if !ok || len(as.Lhs) != 1 {
			return true
		}
		ix, ok := as.Lhs[0].(*ast.IndexExpr)
		if !ok {
			return true
		}
		sel, ok := ix.X.(*ast.SelectorExpr)
		if !ok || (sel.Sel.Name != "Handlers" && sel.Sel.Name != "OpHandlers") {
			return true
		}
		bl, ok := ix.Index.(*ast.BasicLit)
		if !ok || bl.Kind != token.STRING {
			return true
		}
		key, _ := strconv.Unquote(bl.Value)
		who := "agent"
		if sel.Sel.Name == "OpHandlers" {
			who = "operator"
		}
		out = append(out, indexEntry{Key: key, Where: rel, Note: who + ", in " + funcLabel(fd)})
		return true
	})
	return out
}

func infoName(fd *ast.FuncDecl) string {
	name := ""
	ast.Inspect(fd.Body, func(n ast.Node) bool {
		kv, ok := n.(*ast.KeyValueExpr)
		if !ok || name != "" {
			return true
		}
		if k, ok := kv.Key.(*ast.Ident); ok && k.Name == "Name" {
			if bl, ok := kv.Value.(*ast.BasicLit); ok && bl.Kind == token.STRING {
				name, _ = strconv.Unquote(bl.Value)
			}
		}
		return true
	})
	return name
}

// driverKinds finds the `factories` registry: a map literal or
// `factories[model.KindX] = newX` assignments.
func driverKinds(p *parsed, f *ast.File, dir, rel string, consts map[string]string, funcFile map[string]string) []indexEntry {
	var out []indexEntry
	add := func(key ast.Expr, val ast.Expr) {
		var kind string
		switch k := key.(type) {
		case *ast.SelectorExpr:
			kind = consts[k.Sel.Name]
		case *ast.Ident:
			kind = consts[k.Name]
		case *ast.BasicLit:
			kind, _ = strconv.Unquote(k.Value)
		}
		id, ok := val.(*ast.Ident)
		if kind == "" || !ok {
			return
		}
		where := funcFile[dir+"\x00"+id.Name]
		if where == "" {
			return
		}
		out = append(out, indexEntry{Key: kind, Where: where, Note: id.Name})
	}
	ast.Inspect(f, func(n ast.Node) bool {
		switch t := n.(type) {
		case *ast.ValueSpec:
			for i, nm := range t.Names {
				if nm.Name != "factories" || i >= len(t.Values) {
					continue
				}
				if cl, ok := t.Values[i].(*ast.CompositeLit); ok {
					for _, el := range cl.Elts {
						if kv, ok := el.(*ast.KeyValueExpr); ok {
							add(kv.Key, kv.Value)
						}
					}
				}
			}
		case *ast.AssignStmt:
			if len(t.Lhs) == 1 && len(t.Rhs) == 1 {
				if ix, ok := t.Lhs[0].(*ast.IndexExpr); ok {
					if id, ok := ix.X.(*ast.Ident); ok && id.Name == "factories" {
						add(ix.Index, t.Rhs[0])
					}
				}
			}
		}
		return true
	})
	return out
}

// --- rendering ---

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return strings.TrimRight(string(r[:n-1]), " ,;:.") + "…"
}

func table(b *strings.Builder, title, c1, c2 string, rows []indexEntry, note bool) {
	if len(rows) == 0 {
		return
	}
	fmt.Fprintf(b, "\n**%s**\n\n| %s | %s |\n|---|---|\n", title, c1, c2)
	for _, r := range rows {
		w := "`" + r.Where + "`"
		if note && r.Note != "" {
			w += " (" + r.Note + ")"
		}
		fmt.Fprintf(b, "| `%s` | %s |\n", r.Key, w)
	}
}

func render(modPath string, pkgs []*pkgInfo, idx index, level int) []byte {
	var b strings.Builder
	b.WriteString("<!-- Code generated by `go run ./tools/codemap`; DO NOT EDIT. -->\n")
	b.WriteString("# Code map\n\n")
	fmt.Fprintf(&b, "Module `%s`. Packages are listed from low to high in the dependency order; each lists its exported names by file. Regenerate with `go run ./tools/codemap` (CI runs `-check`).\n", modPath)
	b.WriteString("\n## Where is X\n")
	table(&b, "CLI command to defining file", "command", "file (function)", idx.Commands, true)
	table(&b, "Control protocol message type to handler", "type", "file (who, enclosing function)", idx.Messages, true)
	table(&b, "Module name to package", "module", "package (file)", idx.Modules, true)
	table(&b, "Managed agent kind to driver", "kind", "file (constructor)", idx.Kinds, true)
	b.WriteString("\n## Packages\n")
	docCap := map[int]int{0: 100, 1: 60, 2: 0}[level]
	for _, p := range pkgs {
		fmt.Fprintf(&b, "\n### `%s`\n\n", p.ImportPath)
		if p.Synopsis != "" {
			b.WriteString(p.Synopsis + "\n\n")
		}
		if len(p.Imports) > 0 {
			var short []string
			for _, im := range p.Imports {
				short = append(short, "`"+strings.TrimPrefix(im, modPath+"/")+"`")
			}
			b.WriteString("Imports: " + strings.Join(short, ", ") + "\n\n")
		}
		for _, f := range p.Files {
			if level == 2 {
				var names []string
				for _, s := range f.Symbols {
					names = append(names, s.Name)
				}
				fmt.Fprintf(&b, "- `%s`: %s\n", f.Name, strings.Join(names, ", "))
				continue
			}
			fmt.Fprintf(&b, "- `%s`\n", f.Name)
			for _, s := range f.Symbols {
				fmt.Fprintf(&b, "  - %s `%s`", s.Kind, s.Name)
				if s.Doc != "" {
					b.WriteString(" - " + truncate(s.Doc, docCap))
				}
				b.WriteString("\n")
			}
		}
	}
	return []byte(b.String())
}

// groupUse is the Use word of the cobra literal assigned to `c` in fd.
func groupUse(fd *ast.FuncDecl) string {
	use := ""
	ast.Inspect(fd.Body, func(n ast.Node) bool {
		if as, ok := n.(*ast.AssignStmt); ok && len(as.Lhs) == 1 && len(as.Rhs) == 1 {
			if id, ok := as.Lhs[0].(*ast.Ident); ok && id.Name == "c" {
				if cl, ok := isCobraLit(as.Rhs[0]); ok && use == "" {
					use = useOf(cl)
				}
			}
		}
		return true
	})
	return use
}

// groupKids lists the constructor functions passed to c.AddCommand(...) in fd.
func groupKids(fd *ast.FuncDecl) []string {
	var kids []string
	ast.Inspect(fd.Body, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok || sel.Sel.Name != "AddCommand" {
			return true
		}
		if x, ok := sel.X.(*ast.Ident); !ok || x.Name != "c" {
			return true
		}
		for _, a := range call.Args {
			if c, ok := a.(*ast.CallExpr); ok {
				if id, ok := c.Fun.(*ast.Ident); ok {
					kids = append(kids, id.Name)
				}
			}
		}
		return true
	})
	return kids
}
