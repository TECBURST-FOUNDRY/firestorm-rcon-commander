// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package api

import (
	"fmt"
	"go/ast"
	"go/parser"
	gotoken "go/token"
	"go/types"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// This scan guards against accidental unguarded routes: a handler, a listener or a branch on the request path that
// slips past the permission declarations. It is not a defence against adversarial code; that is the job of code
// review.
//
// The route scan of TestEveryRouteIsDeclared keeps handlers out of the way of the permission declarations
// (review 2, I-C). Here: nothing else may serve, wrap, listen or branch on the path, in any package of the module
// (review 3, m-a); scanModule has the module-wide rules and TestTheScanCatchesFourBypasses proves them.

// walkStack calls visit for every node with its ancestors (nearest last).
func walkStack(root ast.Node, visit func(n ast.Node, stack []ast.Node)) {
	var stack []ast.Node
	ast.Inspect(root, func(n ast.Node) bool {
		if n == nil {
			stack = stack[:len(stack)-1]
			return true
		}
		visit(n, stack)
		stack = append(stack, n)
		return true
	})
}

// bypassNames can serve, wrap or listen outside the declared routes.
var bypassNames = map[string]bool{"HandlerFunc": true, "Handler": true, "ListenAndServe": true, "ListenAndServeTLS": true,
	"Serve": true, "ServeTLS": true, "ServeFile": true, "ServeContent": true, "FileServer": true}

// allowedBypass: function body -> the names it may use.
// ServeHTTP asks the mux which declared pattern a request matches (s.mux.Handler: it only reports the pattern, the
// request is still served by the mux itself) to find out whether that route is public.
var allowedBypass = map[string]map[string]bool{"Server.securityHeaders": {"HandlerFunc": true}, "Server.ServeHTTP": {"Handler": true}}

// allowedServeHTTP: function -> receivers on which it may call ServeHTTP.
var allowedServeHTTP = map[string]string{"Server.ServeHTTP": "s.mux", "Server.securityHeaders": "next"}

// pathUse says whether a use of the request path at this place is allowed: the "/api/" prefix check in
// ServeHTTP, and string building (routeKey, the audit text of a denial, serveUI's file name).
func pathUse(fn string, stack []ast.Node) bool {
	parent := stack[len(stack)-1]
	if bin, ok := parent.(*ast.BinaryExpr); ok && bin.Op == gotoken.ADD && (fn == "routeKey" || fn == "Server.denied" || fn == "Server.serveUI") {
		// a concatenation must itself be an argument or an operand of another concatenation, never compared
		for i := len(stack) - 1; i >= 0; i-- {
			switch p := stack[i].(type) {
			case *ast.BinaryExpr:
				if p.Op != gotoken.ADD {
					return false
				}
			case *ast.CallExpr, *ast.ReturnStmt:
				return true
			default:
				return false
			}
		}
		return false
	}
	if call, ok := parent.(*ast.CallExpr); ok && fn == "Server.ServeHTTP" && len(call.Args) == 2 &&
		types.ExprString(call.Fun) == "strings.HasPrefix" {
		lit, ok := call.Args[1].(*ast.BasicLit)
		return ok && lit.Value == `"/api/"`
	}
	return false
}

// scanRoutes returns the problems found in the non-test files of the packages in dirs.
func scanRoutes(t *testing.T, root string) []string {
	apiDir, cmdDir := filepath.Join(root, "internal/api"), filepath.Join(root, "cmd/rcon-commander")
	var bad []string
	report := func(f string, n ast.Node, msg string, a ...any) {
		bad = append(bad, f+": "+fmt.Sprintf(msg, a...))
	}
	for name, f := range parseNonTest(t, apiDir) {
		// types: no field may hold a handler, a wrapper or a mux, except Server.mux
		for _, d := range f.Decls {
			gd, ok := d.(*ast.GenDecl)
			if !ok {
				continue
			}
			ast.Inspect(gd, func(n ast.Node) bool {
				ts, ok := n.(*ast.TypeSpec)
				if !ok {
					return true
				}
				if st, ok := ts.Type.(*ast.StructType); ok {
					for _, fl := range st.Fields.List {
						ty := types.ExprString(fl.Type)
						if (strings.Contains(ty, "Handler") || strings.Contains(ty, "ServeMux")) && !(ts.Name.Name == "Server" && len(fl.Names) == 1 && fl.Names[0].Name == "mux") {
							report(name, fl, "%s.%v has the type %s: a handler is held outside the declared routes", ts.Name.Name, fl.Names, ty)
						}
					}
				}
				return true
			})
			if gd.Tok == gotoken.VAR || gd.Tok == gotoken.CONST { // package-level initialisers
				walkStack(gd, func(n ast.Node, stack []ast.Node) {
					if sel, ok := n.(*ast.SelectorExpr); ok && (bypassNames[sel.Sel.Name] || sel.Sel.Name == "ServeHTTP") {
						report(name, n, "package-level %s", sel.Sel.Name)
					}
				})
			}
		}
		for _, d := range f.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			key := funcKey(fn)
			walkStack(fn.Body, func(n ast.Node, stack []ast.Node) {
				sel, ok := n.(*ast.SelectorExpr)
				if !ok {
					if as, ok := n.(*ast.AssignStmt); ok { // an assignment to a field named handler
						for _, l := range as.Lhs {
							if s2, ok := l.(*ast.SelectorExpr); ok && strings.EqualFold(s2.Sel.Name, "handler") {
								report(name, n, "%s assigns %s", key, types.ExprString(s2))
							}
						}
					}
					return
				}
				switch {
				case bypassNames[sel.Sel.Name] && !allowedBypass[key][sel.Sel.Name]:
					report(name, n, "%s uses %s", key, types.ExprString(sel))
				case sel.Sel.Name == "ServeHTTP":
					if allowedServeHTTP[key] != types.ExprString(sel.X) {
						report(name, n, "%s calls %s", key, types.ExprString(sel))
					}
				case sel.Sel.Name == "Path" || sel.Sel.Name == "RawPath" || sel.Sel.Name == "RequestURI" || sel.Sel.Name == "EscapedPath" || sel.Sel.Name == "Opaque":
					if x, ok := sel.X.(*ast.Ident); ok && x.Name == "path" { // package path
						return
					}
					if types.ExprString(sel.X) != "r.URL" || sel.Sel.Name != "Path" || !pathUse(key, stack) {
						report(name, n, "%s reads %s (only the /api/ prefix check and string building may)", key, types.ExprString(sel))
					}
				case sel.Sel.Name == "URL":
					if p, ok := stack[len(stack)-1].(*ast.SelectorExpr); !ok || (p.Sel.Name != "Path" && p.Sel.Name != "Query") {
						report(name, n, "%s uses %s other than its Path or Query", key, types.ExprString(sel))
					}
				}
			})
		}
	}
	// cmd: one http.Server whose Handler is api.New(...), one srv.Serve(listener), nothing else that serves
	servers, listens := 0, 0
	for name, f := range parseNonTest(t, cmdDir) {
		walkStack(f, func(n ast.Node, stack []ast.Node) {
			switch x := n.(type) {
			case *ast.SelectorExpr:
				switch {
				case x.Sel.Name == "Serve" && types.ExprString(x.X) == "srv":
					listens++
				case bypassNames[x.Sel.Name]:
					if kv, ok := stack[len(stack)-1].(*ast.KeyValueExpr); !ok || kv.Key == nil {
						report(name, n, "cmd uses %s", types.ExprString(x))
					}
				case registrationNames[x.Sel.Name], x.Sel.Name == "ServeHTTP":
					report(name, n, "cmd uses %s", types.ExprString(x))
				}
			case *ast.CompositeLit:
				if sel, ok := x.Type.(*ast.SelectorExpr); ok && types.ExprString(sel) == "http.Server" {
					servers++
					found := false
					for _, el := range x.Elts {
						kv, ok := el.(*ast.KeyValueExpr)
						if !ok || types.ExprString(kv.Key) != "Handler" {
							continue
						}
						if c, ok := kv.Value.(*ast.CallExpr); ok && types.ExprString(c.Fun) == "api.New" {
							found = true
						}
					}
					if !found {
						report(name, n, "the http.Server's Handler must be api.New(...)")
					}
				}
			}
		})
	}
	if servers != 1 || listens != 1 {
		bad = append(bad, "cmd: want exactly one http.Server and one srv.Serve(), got "+strconv.Itoa(servers)+" and "+strconv.Itoa(listens))
	}
	// imports that add handlers of their own, anywhere in the module's Go code
	for _, dir := range []string{"cmd", "internal"} {
		filepath.WalkDir(filepath.Join(root, dir), func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
				return nil
			}
			src, err := os.ReadFile(p)
			if err != nil {
				return nil
			}
			f, err := parser.ParseFile(gotoken.NewFileSet(), p, src, parser.ImportsOnly)
			if err != nil {
				return nil
			}
			for _, im := range f.Imports {
				if v, _ := strconv.Unquote(im.Path.Value); strings.HasSuffix(v, "/internal/idp/idptest") && !strings.Contains(filepath.ToSlash(p), "/idp/idptest/") {
					bad = append(bad, p+": imports the fake providers of the tests")
				}
				if v, _ := strconv.Unquote(im.Path.Value); strings.HasSuffix(v, "/internal/chatmod/chatmodtest") && !strings.Contains(filepath.ToSlash(p), "/chatmod/chatmodtest/") {
					bad = append(bad, p+": imports the fake service of the tests")
				}
				if v, _ := strconv.Unquote(im.Path.Value); v == "net/http/pprof" || v == "expvar" {
					bad = append(bad, p+": imports "+v+" (registers handlers on the default mux)")
				}
			}
			return nil
		})
	}
	return append(bad, scanModule(t, root)...)
}

func TestNothingServesOutsideTheDeclaredRoutes(t *testing.T) {
	t.Parallel()
	for _, b := range scanRoutes(t, "../..") {
		t.Error(b)
	}
}

// ---- module-wide rules (review 3, m-a) ----

// goFiles are the non-test Go files under cmd and internal of root, parsed, by path.
func goFiles(t *testing.T, root string) map[string]*ast.File {
	t.Helper()
	out := map[string]*ast.File{}
	fset := gotoken.NewFileSet()
	for _, dir := range []string{"cmd", "internal"} {
		err := filepath.WalkDir(filepath.Join(root, dir), func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
				return err
			}
			if strings.Contains(filepath.ToSlash(p), "/idp/idptest/") || strings.Contains(filepath.ToSlash(p), "/chatmod/chatmodtest/") {
				return nil // fake providers and a fake service for tests; the import check below keeps them out of the binary
			}
			f, err := parser.ParseFile(fset, p, nil, 0)
			if err != nil {
				return err
			}
			out[p] = f
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return out
}

// httpName is the local name of net/http in a file ("" if it does not import it).
func httpName(f *ast.File) string {
	for _, im := range f.Imports {
		if v, _ := strconv.Unquote(im.Path.Value); v == "net/http" {
			if im.Name != nil {
				return im.Name.Name
			}
			return "http"
		}
	}
	return ""
}

// allowedHTTPFields are the struct fields that may hold a response writer or a request: "Type.field".
var allowedHTTPFields = map[string]bool{"sseWriter.w": true}

// allowedDerivedCalls are the calls that may take a value derived from the request path (the ones serveUI uses to
// read the embedded UI); strings.HasPrefix only with these prefixes.
var allowedDerivedCalls = map[string]bool{"fs.Stat": true, "path.Ext": true, "path.Clean": true, "strings.TrimPrefix": true, "http.ServeFileFS": true}
var allowedPrefixes = map[string]bool{`"assets/"`: true, `"/api/"`: true}

// allowedDerivedCompare are the literals a path-derived value may be compared with.
var allowedDerivedCompare = map[string]bool{`""`: true, `"index.html"`: true}

// pathDerived reports whether e reads the request path or the routeKey, or an identifier derived from it. A map or
// slice index yields a different value and ends the chain.
func pathDerived(e ast.Node, derived map[string]bool) bool {
	found := false
	ast.Inspect(e, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.IndexExpr:
			found = found || pathDerived(x.X, derived)
			return false
		case *ast.SelectorExpr:
			if types.ExprString(x) == "r.URL.Path" {
				found = true
			}
		case *ast.CallExpr:
			if types.ExprString(x.Fun) == "routeKey" {
				found = true
			}
		case *ast.Ident:
			if derived[x.Name] {
				found = true
			}
		}
		return !found
	})
	return found
}

// scanModule applies the rules that hold for every package of the module:
//   - in a file that imports net/http: no handler, listener, file server or ServeHTTP outside internal/api and cmd
//     (those have their own allow-lists above);
//   - a func init may not use net/http;
//   - no struct field holds an http.ResponseWriter or *http.Request (except allowedHTTPFields);
//   - in internal/api, the routeKey and a value derived from r.URL.Path are used only as a map index, or in the
//     allow-listed calls and comparisons (serveUI's file name): never compared, never switched on.
func scanModule(t *testing.T, root string) []string {
	var bad []string
	for name, f := range goFiles(t, root) {
		rel, _ := filepath.Rel(root, name)
		rel = filepath.ToSlash(rel)
		hn := httpName(f)
		inAPI := strings.HasPrefix(rel, "internal/api/")
		inCmd := strings.HasPrefix(rel, "cmd/")
		report := func(msg string, a ...any) { bad = append(bad, rel+": "+fmt.Sprintf(msg, a...)) }
		ast.Inspect(f, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.TypeSpec:
				if st, ok := x.Type.(*ast.StructType); ok {
					for _, fl := range st.Fields.List {
						ty := types.ExprString(fl.Type)
						if !strings.Contains(ty, "http.ResponseWriter") && !strings.Contains(ty, "http.Request") {
							continue
						}
						for _, nm := range fl.Names {
							if !allowedHTTPFields[x.Name.Name+"."+nm.Name] {
								report("%s.%s has the type %s: a request or response writer is held outside a handler", x.Name.Name, nm.Name, ty)
							}
						}
					}
				}
			case *ast.FuncDecl:
				if x.Name.Name == "init" && x.Recv == nil && x.Body != nil && hn != "" {
					ast.Inspect(x.Body, func(m ast.Node) bool {
						if sel, ok := m.(*ast.SelectorExpr); ok {
							if id, ok := sel.X.(*ast.Ident); ok && id.Name == hn {
								report("func init uses %s.%s (a package must not serve or call out at import time)", hn, sel.Sel.Name)
							}
						}
						return true
					})
				}
			}
			return true
		})
		if hn != "" && !inAPI && !inCmd {
			ast.Inspect(f, func(n ast.Node) bool {
				if sel, ok := n.(*ast.SelectorExpr); ok {
					if bypassNames[sel.Sel.Name] || sel.Sel.Name == "ServeHTTP" || registrationNames[sel.Sel.Name] {
						report("uses %s", types.ExprString(sel))
					}
				}
				return true
			})
		}
		if !inAPI {
			continue
		}
		for _, d := range f.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok || fn.Body == nil || funcKey(fn) == "routeKey" {
				continue
			}
			derived := map[string]bool{}
			for changed := true; changed; { // identifiers assigned from the path, until nothing new
				changed = false
				ast.Inspect(fn.Body, func(n ast.Node) bool {
					if as, ok := n.(*ast.AssignStmt); ok && len(as.Lhs) == len(as.Rhs) {
						for i, l := range as.Lhs {
							if id, ok := l.(*ast.Ident); ok && !derived[id.Name] && pathDerived(as.Rhs[i], derived) {
								derived[id.Name], changed = true, true
							}
						}
					}
					return true
				})
			}
			lhs := map[ast.Node]bool{}
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				if as, ok := n.(*ast.AssignStmt); ok {
					for _, l := range as.Lhs {
						lhs[l] = true
					}
				}
				return true
			})
			key := funcKey(fn)
			walkStack(fn.Body, func(n ast.Node, stack []ast.Node) {
				var what string
				switch x := n.(type) {
				case *ast.Ident:
					if !derived[x.Name] || lhs[n] {
						return
					}
					what = x.Name
				case *ast.CallExpr:
					if types.ExprString(x.Fun) != "routeKey" {
						return
					}
					what = "routeKey(...)"
				default:
					return
				}
				if len(stack) == 0 {
					return
				}
				switch par := stack[len(stack)-1].(type) {
				case *ast.IndexExpr:
					if par.Index == n {
						return // a map index
					}
				case *ast.AssignStmt:
					return // tracked above
				case *ast.BinaryExpr:
					other := par.X
					if other == n {
						other = par.Y
					}
					if lit, ok := other.(*ast.BasicLit); ok && (par.Op == gotoken.EQL || par.Op == gotoken.NEQ) && allowedDerivedCompare[lit.Value] {
						return
					}
				case *ast.CallExpr:
					fun := types.ExprString(par.Fun)
					if allowedDerivedCalls[fun] {
						return
					}
					if fun == "strings.HasPrefix" && len(par.Args) == 2 {
						if lit, ok := par.Args[1].(*ast.BasicLit); ok && allowedPrefixes[lit.Value] {
							return
						}
					}
				}
				report("%s: %s (derived from the request path) is compared, switched on or passed on: only a map index, an allow-listed call or a comparison with \"\" and \"index.html\" may use it", key, what)
			})
		}
	}
	return bad
}

// copyModule copies the non-test Go files of cmd and internal of root to dst.
func copyModule(t *testing.T, root, dst string) {
	t.Helper()
	for p := range goFiles(t, root) {
		rel, _ := filepath.Rel(root, p)
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dst, rel)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dst, rel), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// patch replaces old by new once in a file of the copy.
func patch(t *testing.T, dst, rel, old, new string) {
	t.Helper()
	p := filepath.Join(dst, rel)
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(b), old) != 1 {
		t.Fatalf("%s: anchor %q found %d times", rel, old, strings.Count(string(b), old))
	}
	if err := os.WriteFile(p, []byte(strings.Replace(string(b), old, new, 1)), 0o644); err != nil {
		t.Fatal(err)
	}
}

// m-a: the four ways review 3 found to serve without a route check each fail the scan; an untouched copy passes.
func TestTheScanCatchesFourBypasses(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		apply func(dst string)
		want  string
	}{
		{"A: compare routeKey in ServeHTTP", func(dst string) {
			patch(t, dst, "internal/api/api.go", "\ts.warnForwarded(r)\n", "\ts.warnForwarded(r)\n\tif routeKey(r) == \"GET /api/sneaky\" {\n\t\tw.WriteHeader(200)\n\t\treturn\n\t}\n")
		}, "routeKey(...)"},
		{"B: a func field with a response writer", func(dst string) {
			patch(t, dst, "internal/api/api.go", "\tpublic map[string]bool\n", "\tpublic map[string]bool\n\tpre func(http.ResponseWriter, *http.Request) bool\n")
			patch(t, dst, "internal/api/api.go", "\ts.warnForwarded(r)\n", "\ts.warnForwarded(r)\n\tif s.pre != nil && s.pre(w, r) {\n\t\treturn\n\t}\n")
		}, "Server.pre"},
		{"C: compare the file name in serveUI", func(dst string) {
			patch(t, dst, "internal/api/ui.go", "\tif s.d.UI != nil {\n", "\tif p == \"sneaky\" {\n\t\tw.Write([]byte(\"x\"))\n\t\treturn\n\t}\n\tif s.d.UI != nil {\n")
		}, "serveUI"},
		{"D: a package that serves from init", func(dst string) {
			if err := os.MkdirAll(filepath.Join(dst, "internal/debugsrv"), 0o755); err != nil {
				t.Fatal(err)
			}
			src := "package debugsrv\n\nimport \"net/http\"\n\nfunc init() { go http.ListenAndServe(\"127.0.0.1:0\", nil) }\n"
			if err := os.WriteFile(filepath.Join(dst, "internal/debugsrv/debugsrv.go"), []byte(src), 0o644); err != nil {
				t.Fatal(err)
			}
			patch(t, dst, "cmd/rcon-commander/main.go", "import (\n", "import (\n\t_ \"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/debugsrv\"\n")
		}, "func init uses http."},
	}
	clean := t.TempDir()
	copyModule(t, "../..", clean)
	if bad := scanRoutes(t, clean); len(bad) != 0 {
		t.Fatalf("an untouched copy must pass: %v", bad)
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dst := t.TempDir()
			copyModule(t, "../..", dst)
			c.apply(dst)
			found := false
			for _, b := range scanRoutes(t, dst) {
				if strings.Contains(b, c.want) {
					found = true
				}
			}
			if !found {
				t.Fatalf("the bypass passed the scan (looked for %q)", c.want)
			}
		})
	}
}
