package bundle

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// analysisDirs are the packages a replay runs, relative to the repository
// root. A new analysis package must be added here.
var analysisDirs = []string{
	"cmd/wasitus",
	"internal/correlate",
	"internal/event",
	"internal/fingerprint",
	"internal/traffic",
	"internal/verdict",
}

// sampleAttrUses are the functions that use an Attrs field that is not an
// event's: error samples' attributes, which a bundle keeps only for the keys
// user rules read (ADR-0017 decision 4). Keyed by file, then function.
var sampleAttrUses = map[string][]string{
	"cmd/wasitus/analyze.go":        {"toFingerprintSamples"}, // copies collector samples into fingerprint samples
	"internal/fingerprint/rules.go": {"matches"},              // attr_equals
}

// use is one use of an Attrs field outside sampleAttrUses.
type use struct {
	where string // file:line
	key   string // the attribute read, "" when it is not a constant
}

// TestEventAttrsCoverTheAnalysis fails when the analysis reads an event
// attribute that EventAttrs does not name, or uses Attrs in any other way
// (a range, a variable key, passing the map on).
func TestEventAttrsCoverTheAnalysis(t *testing.T) {
	root := filepath.Join("..", "..")
	consts := stringConsts(t, root)
	var uses []use
	for _, dir := range analysisDirs {
		uses = append(uses, attrUses(t, root, dir, consts)...)
	}
	if len(uses) == 0 {
		t.Fatal("found no event attribute reads; the scan is broken")
	}
	for _, u := range uses {
		if u.key == "" {
			t.Errorf("%s: Attrs used other than with a constant key; name the attributes it reads in EventAttrs, or add the function to sampleAttrUses if they are sample attributes", u.where)
			continue
		}
		if _, ok := EventAttrs[u.key]; !ok {
			t.Errorf("%s: the analysis reads event attribute %q, which EventAttrs does not name: a bundle would drop it and replay would differ", u.where, u.key)
		}
	}
}

// The scan must find a new read, a variable key and a range, and leave
// writes and the listed sample uses alone.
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
func matches(s Sample) bool { return s.Attrs["anything"] != "" }
`
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "demo"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "demo", "demo.go"), []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	sampleAttrUses["demo/demo.go"] = []string{"matches"}
	defer delete(sampleAttrUses, "demo/demo.go")

	consts := map[string]string{"demo.local": "sha", "statuspage.AttrHosts": "hosts"}
	var got []string
	for _, u := range attrUses(t, dir, "demo", consts) {
		got = append(got, u.key)
	}
	if want := []string{"state", "sha", "hosts", "", ""}; !slices.Equal(got, want) {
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

// stringConsts returns every string constant under internal/ and cmd/, keyed
// "package.Name".
func stringConsts(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, top := range []string{"internal", "cmd"} {
		err := filepath.WalkDir(filepath.Join(root, top), func(p string, d os.DirEntry, err error) error {
			if err != nil || !d.IsDir() {
				return err
			}
			rel, err := filepath.Rel(root, p)
			if err != nil {
				return err
			}
			if m, _ := filepath.Glob(filepath.Join(p, "*.go")); len(m) == 0 {
				return nil
			}
			_, files := goFiles(t, root, rel)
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
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return out
}

// attrUses returns each use of a field named Attrs in dir's non-test files,
// outside sampleAttrUses and assignments to it, in source order.
func attrUses(t *testing.T, root, dir string, consts map[string]string) []use {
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
			fn, ok := decl.(*ast.FuncDecl)
			if ok && slices.Contains(sampleAttrUses[name], fn.Name.Name) {
				continue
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
			ast.Inspect(decl, func(n ast.Node) bool {
				switch x := n.(type) {
				case *ast.IndexExpr:
					sel, ok := x.X.(*ast.SelectorExpr)
					if !ok || sel.Sel.Name != "Attrs" {
						return true
					}
					if !written[x] {
						out = append(out, use{where: name + ":" + strconv.Itoa(fset.Position(x.Pos()).Line), key: constKey(x.Index, f.Name.Name, consts)})
					}
					return false // the selector inside is this use, not another
				case *ast.SelectorExpr:
					if x.Sel.Name == "Attrs" {
						out = append(out, use{where: name + ":" + strconv.Itoa(fset.Position(x.Pos()).Line)})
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
