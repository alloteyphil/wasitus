package bundle

import (
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// otherAttrUses are the uses of an Attrs field that do not read an event
// attribute for the analysis, each as "function: expression" and keyed by
// file. Listed one expression at a time, not whole functions, so a new read
// inside one of these functions is still caught. The match is on source
// text, not types: an event variable that happens to have the listed name
// (s inside toFingerprintSamples) would get through, so keep these
// functions free of events.
var otherAttrUses = map[string][]string{
	// Error samples' attributes, which a bundle keeps only for the keys user
	// rules read (ADR-0017 decision 4).
	"cmd/wasitus/analyze.go":        {"toFingerprintSamples: s.Attrs"},
	"internal/fingerprint/rules.go": {"matches: in.s.Attrs"}, // attr_equals
	// Output: redacts every attribute for display, decides nothing.
	"internal/render/format.go": {"redactTimeline: e.Attrs"},
	// The bundle itself: filters and redacts attributes (by EventAttrs and
	// the rules' keys) and lists the IP addresses they hold in its header.
	"internal/bundle/redact.go": {"Redact: e.Attrs", "Redact: s.Attrs", "header: e.Attrs", "header: s.Attrs"},
}

// use is one use of an Attrs field that no allow-list entry covers.
type use struct {
	where string // file:line
	key   string // the attribute read, "" when it is not a constant
}

// TestEventAttrsCoverTheAnalysis fails when any package of the module reads
// an event attribute that EventAttrs does not name, or uses Attrs in any
// other way (a range, a variable key, passing the map on) outside
// otherAttrUses. Every package, not only the analysis ones: a helper in a
// collector package can be called by the analysis.
func TestEventAttrsCoverTheAnalysis(t *testing.T) {
	root := filepath.Join("..", "..")
	consts := stringConsts(t, root)
	var uses []use
	for _, dir := range goDirs(t, root) {
		uses = append(uses, attrUses(t, root, dir, consts, otherAttrUses)...)
	}
	if len(uses) == 0 {
		t.Fatal("found no event attribute reads; the scan is broken")
	}
	for _, u := range uses {
		if u.key == "" {
			t.Errorf("%s: Attrs used other than with a constant key; name the attributes it reads in EventAttrs, or add the expression to otherAttrUses if they are not an event's", u.where)
			continue
		}
		if _, ok := EventAttrs[u.key]; !ok {
			t.Errorf("%s: the analysis reads event attribute %q, which EventAttrs does not name: a bundle would drop it and replay would differ", u.where, u.key)
		}
	}
}

// The scan must find a new read, a variable key and a range, and leave
// writes and the listed uses alone, but still catch an unlisted read inside
// a function that has a listed one.
func TestAttrUsesFindsNewReads(t *testing.T) {
	src := `package demo
import "x/statuspage"
const local = "sha"
func reads(e Event) {
	_ = e.Attrs["state"]
	_ = e.Attrs[local]
	_ = e.Attrs[statuspage.AttrHosts]
	k := "x"
	_ = e.Attrs[k]
	for range e.Attrs {}
	e.Attrs["written"] = "v"
}
func matches(s Sample, e Event) bool { return s.Attrs["anything"] != "" && e.Attrs["author"] != "" }
`
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "demo"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "demo", "demo.go"), []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	allowed := map[string][]string{"demo/demo.go": {"matches: s.Attrs"}}

	consts := map[string]string{"demo.local": "sha", "statuspage.AttrHosts": "hosts"}
	var got []string
	for _, u := range attrUses(t, dir, "demo", consts, allowed) {
		got = append(got, u.key)
	}
	if want := []string{"state", "sha", "hosts", "", "", "author"}; !slices.Equal(got, want) {
		t.Errorf("keys %q, want %q", got, want)
	}
}

func TestAttrKindString(t *testing.T) {
	for k, want := range map[AttrKind]string{Structural: "structural", FreeText: "free text", 0: "unknown"} {
		if got := k.String(); got != want {
			t.Errorf("%d: %q, want %q", k, got, want)
		}
	}
}

// goFiles parses dir's non-test Go files.
func goFiles(t *testing.T, root, dir string) (*token.FileSet, map[string]*ast.File) {
	t.Helper()
	fset := token.NewFileSet()
	paths, err := filepath.Glob(filepath.Join(root, dir, "*.go"))
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]*ast.File{}
	for _, p := range paths {
		if strings.HasSuffix(p, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, p, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		files[filepath.ToSlash(filepath.Join(dir, filepath.Base(p)))] = f
	}
	if len(files) == 0 {
		t.Fatalf("no Go files in %s", dir)
	}
	return fset, files
}

// goDirs returns every directory under internal/ and cmd/ that holds a
// non-test Go file, relative to root.
func goDirs(t *testing.T, root string) []string {
	t.Helper()
	var dirs []string
	for _, top := range []string{"internal", "cmd"} {
		err := filepath.WalkDir(filepath.Join(root, top), func(p string, d os.DirEntry, err error) error {
			if err != nil || !d.IsDir() {
				return err
			}
			m, _ := filepath.Glob(filepath.Join(p, "*.go"))
			if !slices.ContainsFunc(m, func(f string) bool { return !strings.HasSuffix(f, "_test.go") }) {
				return nil
			}
			rel, err := filepath.Rel(root, p)
			if err != nil {
				return err
			}
			dirs = append(dirs, filepath.ToSlash(rel))
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if len(dirs) < 10 {
		t.Fatalf("found only %d package directories under %s; the walk is broken", len(dirs), root)
	}
	return dirs
}

// stringConsts returns every string constant under internal/ and cmd/, keyed
// "package.Name".
func stringConsts(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, dir := range goDirs(t, root) {
		_, files := goFiles(t, root, dir)
		for _, f := range files {
			for _, decl := range f.Decls {
				gd, ok := decl.(*ast.GenDecl)
				if !ok || gd.Tok != token.CONST {
					continue
				}
				for _, spec := range gd.Specs {
					vs := spec.(*ast.ValueSpec)
					for i, name := range vs.Names {
						if i < len(vs.Values) {
							if s, ok := stringLit(vs.Values[i]); ok {
								out[f.Name.Name+"."+name.Name] = s
							}
						}
					}
				}
			}
		}
	}
	return out
}

// attrUses returns each use of a field named Attrs in dir's non-test files,
// outside the allowed expressions ("function: expression", keyed by file)
// and assignments to one of its keys, in source order.
func attrUses(t *testing.T, root, dir string, consts map[string]string, allowed map[string][]string) []use {
	t.Helper()
	fset, files := goFiles(t, root, dir)
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	slices.Sort(names)
	var out []use
	for _, name := range names {
		f := files[name]
		for _, decl := range f.Decls {
			fn := ""
			if fd, ok := decl.(*ast.FuncDecl); ok {
				fn = fd.Name.Name
			}
			isAllowed := func(sel *ast.SelectorExpr) bool {
				return slices.Contains(allowed[name], fn+": "+types.ExprString(sel))
			}
			written := map[ast.Expr]bool{}
			ast.Inspect(decl, func(n ast.Node) bool {
				if as, ok := n.(*ast.AssignStmt); ok {
					for _, lhs := range as.Lhs {
						written[lhs] = true
					}
				}
				return true
			})
			at := func(n ast.Node) string { return name + ":" + strconv.Itoa(fset.Position(n.Pos()).Line) }
			handled := map[*ast.SelectorExpr]bool{} // the X of an index read, reported with its key
			ast.Inspect(decl, func(n ast.Node) bool {
				switch x := n.(type) {
				case *ast.IndexExpr:
					sel, ok := x.X.(*ast.SelectorExpr)
					if !ok || sel.Sel.Name != "Attrs" {
						return true
					}
					handled[sel] = true
					if !written[x] && !isAllowed(sel) {
						out = append(out, use{where: at(x), key: constKey(x.Index, f.Name.Name, consts)})
					}
				case *ast.SelectorExpr:
					if x.Sel.Name == "Attrs" && !handled[x] && !isAllowed(x) {
						out = append(out, use{where: at(x)})
					}
				}
				return true
			})
		}
	}
	return out
}

// constKey resolves an index expression to the attribute it names: a string
// literal, or a string constant of this package or another. "" otherwise.
func constKey(e ast.Expr, pkg string, consts map[string]string) string {
	if s, ok := stringLit(e); ok {
		return s
	}
	switch x := e.(type) {
	case *ast.Ident:
		return consts[pkg+"."+x.Name]
	case *ast.SelectorExpr:
		if id, ok := x.X.(*ast.Ident); ok {
			return consts[id.Name+"."+x.Sel.Name]
		}
	}
	return ""
}

func stringLit(e ast.Expr) (string, bool) {
	lit, ok := e.(*ast.BasicLit)
	if !ok || lit.Kind != token.STRING {
		return "", false
	}
	s, err := strconv.Unquote(lit.Value)
	return s, err == nil
}
