package diag

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// Parse every build target (including mobile-only files). Inspect selectors,
// not source text, so comments and strings cannot trigger or mask a violation.
func TestNoFreeFormLogging(t *testing.T) {
	root := filepath.Join("..", "..", "..")
	for _, dir := range []string{"core", "internal", "cmd/amadeus-nsgo"} {
		count := 0
		err := filepath.WalkDir(filepath.Join(root, dir), func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			count++
			fset := token.NewFileSet()
			f, err := parser.ParseFile(fset, path, nil, 0)
			if err != nil {
				return err
			}
			for _, pos := range unsafeLogging(f) {
				t.Errorf("%v: use structured diagnostics", fset.Position(pos))
			}
			checkCodes(t, fset, f)
			return nil
		})
		if err != nil || count == 0 {
			t.Fatalf("scan %s (%d files): %v", dir, count, err)
		}
	}
}

func unsafeLogging(f *ast.File) []token.Pos {
	var bad []token.Pos
	imports := map[string]string{}
	for _, imp := range f.Imports {
		path, _ := strconv.Unquote(imp.Path.Value)
		name := filepath.Base(path)
		if imp.Name != nil {
			name = imp.Name.Name
		}
		imports[name] = path
		if name == "." && (path == "log" || path == "log/slog" || path == "fmt" || path == "os" || strings.HasSuffix(path, "/diag")) {
			bad = append(bad, imp.Pos())
		}
	}
	ast.Inspect(f, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.SelectorExpr:
			if x.Sel.Name == "Warnf" {
				bad = append(bad, x.Pos())
				return true
			}
			id, _ := ast.Unparen(x.X).(*ast.Ident)
			if id == nil || id.Obj != nil {
				return true
			}
			pkg := imports[id.Name]
			name := x.Sel.Name
			if pkg == "log" && (strings.HasPrefix(name, "Print") || strings.HasPrefix(name, "Fatal") || strings.HasPrefix(name, "Panic") || name == "Output") ||
				pkg == "log/slog" && (name == "Log" || name == "Debug" || name == "Info" || name == "Warn" || name == "Error") ||
				pkg == "fmt" && strings.HasPrefix(name, "Print") ||
				strings.HasSuffix(pkg, "/diag") && (name == "Debugf" || name == "Infof") {
				bad = append(bad, x.Pos())
			}
		case *ast.CallExpr:
			switch fn := ast.Unparen(x.Fun).(type) {
			case *ast.Ident:
				if fn.Name == "Warnf" || fn.Name == "print" || fn.Name == "println" {
					bad = append(bad, x.Pos())
				}
			case *ast.SelectorExpr:
				if len(x.Args) == 0 || !strings.HasPrefix(fn.Sel.Name, "Fprint") {
					break
				}
				pkg, _ := ast.Unparen(fn.X).(*ast.Ident)
				dest, _ := ast.Unparen(x.Args[0]).(*ast.SelectorExpr)
				if pkg == nil || imports[pkg.Name] != "fmt" || dest == nil {
					break
				}
				obj, _ := dest.X.(*ast.Ident)
				if obj != nil && imports[obj.Name] == "os" && (dest.Sel.Name == "Stderr" || dest.Sel.Name == "Stdout") {
					bad = append(bad, x.Pos())
				}
			}
		}
		return true
	})
	return bad
}

func checkCodes(t *testing.T, set *token.FileSet, f *ast.File) {
	check := func(arg ast.Expr, safe func(string) string) {
		if lit, ok := arg.(*ast.BasicLit); ok {
			v, _ := strconv.Unquote(lit.Value)
			if safe(v) != v {
				t.Errorf("%v: unregistered diagnostic code %q", set.Position(lit.Pos()), v)
			}
		}
	}
	ast.Inspect(f, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok || len(call.Args) == 0 {
			return true
		}
		fn, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		switch fn.Sel.Name {
		case "logReason", "logf", "onLog", "debugf":
			if len(call.Args) != 1 {
				t.Errorf("%v: log hooks take only a reason", set.Position(fn.Pos()))
			}
			check(call.Args[0], safeReason)
		case "Warn", "Info", "Debug", "Timing", "Crash", "Callback":
			if id, ok := fn.X.(*ast.Ident); ok && id.Name == "diag" {
				check(call.Args[0], safePhase)
				if len(call.Args) > 1 {
					check(call.Args[1], safeReason)
				}
			}
		}
		return true
	})
}

func TestLoggingScanner(t *testing.T) {
	f, err := parser.ParseFile(token.NewFileSet(), "example.go", `package example
 import (l "log"; f "fmt"; o "os"; d "repo/core/internal/diag")
 func test() {
 // log.Println(text)
 _ = "d.Warnf()"
 l.Print(text); l.Printf(text); l.Println(text); l.Fatalf(text)
 _ = l.Printf
 f.Fprintf(o.Stderr,text)
 d.Warnf(text)
 }
 `, 0)
	if err != nil {
		t.Fatal(err)
	}
	if got := len(unsafeLogging(f)); got != 7 {
		t.Fatalf("scanner flagged %d locations", got)
	}
}

func TestDiagnosticsNoNetworkImports(t *testing.T) {
	for _, dir := range []string{".", "../../diag"} {
		files, err := filepath.Glob(filepath.Join(dir, "*.go"))
		if err != nil || len(files) == 0 {
			t.Fatal("missing diagnostic package", err)
		}
		for _, path := range files {
			if strings.HasSuffix(path, "_test.go") {
				continue
			}
			f, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
			if err != nil {
				t.Fatal(err)
			}
			for _, imp := range f.Imports {
				pkg, _ := strconv.Unquote(imp.Path.Value)
				switch pkg {
				case "bytes", "context", "encoding/json", "errors", "io", "log", "log/slog", "os", "path/filepath", "regexp", "sync", "time", "github.com/ai-poet/amadeus-system-new/core/internal/diag":
				default:
					t.Errorf("%s: unexpected dependency %s in offline diagnostics", path, pkg)
				}
			}
		}
	}
}
