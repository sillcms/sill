package httpapi

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strings"
	"testing"
)

// TestPublicAPIQueryAccessUsesSharedContract keeps every query read of a public
// API route on a parameter that route's shared contract lists, whichever file
// of this package the read is in. The runtime accessor panics on a mismatch
// too; this test names the mismatch before a request has to find it.
func TestPublicAPIQueryAccessUsesSharedContract(t *testing.T) {
	names, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	var files []*ast.File
	for _, name := range names {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, file)
	}
	for _, problem := range publicAPIQueryProblems(fset, files, publicAPIRouteQueryConstants(t)) {
		t.Error(problem)
	}
}

func TestPublicAPIQueryProblemsFollowHelpers(t *testing.T) {
	const register = `package httpapi
func registerPublicAPIRoutes(app *fiber.App, d Deps) {
	api := app.Group(publicapi.Prefix)
	api.Use(shared)
	get := func(route publicapi.Route, handler fiber.Handler) { api.Get(route.Path, handler) }
	get(publicapi.EntriesRoute, func(c fiber.Ctx) error { return list(c) })
	get(publicapi.TermsRoute, terms)
}
`
	const clean = `func shared(c fiber.Ctx) error { return c.Next() }
func terms(c fiber.Ctx) error { return nil }
`
	routes := map[string]map[string]bool{"EntriesRoute": {"QueryLang": true}, "TermsRoute": {"QueryOffset": true}}
	for _, tc := range []struct {
		name, helpers, want string
	}{
		{"listed parameter", clean + `func list(c fiber.Ctx) error { publicapi.Query(c, publicapi.QueryLang); return nil }`, ""},
		{"admin route reads its own query", clean + `func list(c fiber.Ctx) error { return nil }
func admin(c fiber.Ctx) error { c.Query("sort"); return nil }`, ""},
		{"unlisted parameter", clean + `func list(c fiber.Ctx) error { publicapi.Query(c, publicapi.QueryType); return nil }`, "EntriesRoute reads QueryType"},
		{"parameter of another route", clean + `func list(c fiber.Ctx) error { publicapi.HasQuery(c, publicapi.QueryOffset); return nil }`, "EntriesRoute reads QueryOffset"},
		{"direct read", clean + `func list(c fiber.Ctx) error { c.Query("sort"); return nil }`, "EntriesRoute reads the query with Query"},
		{"direct generic read", clean + `func list(c fiber.Ctx) error { fiber.Query[int](c, "page"); return nil }`, "EntriesRoute reads the query with Query"},
		{"read through a method", clean + `func list(c fiber.Ctx) error { return reader{}.read(c) }
func (reader) read(c fiber.Ctx) error { c.Queries(); return nil }`, "EntriesRoute reads the query with Queries"},
		{"method promoted from an embedded type", clean + `type innerReader struct{}
type reader struct{ innerReader }
func list(c fiber.Ctx) error { return reader{}.read(c) }
func (innerReader) read(c fiber.Ctx) error { c.Queries(); return nil }`, "EntriesRoute reads the query with Queries"},
		{"an outer method shadows the embedded type's method", clean + `type innerReader struct{}
type reader struct{ innerReader }
func list(c fiber.Ctx) error { return reader{}.read(c) }
func (reader) read(c fiber.Ctx) error { return nil }
func (innerReader) read(c fiber.Ctx) error { c.Queries(); return nil }`, ""},
		{"a nearer embedded method shadows a deeper one", clean + `type innerReader struct{}
type middleReader struct{ innerReader }
type reader struct{ middleReader }
func list(c fiber.Ctx) error { return reader{}.read(c) }
func (middleReader) read(c fiber.Ctx) error { return nil }
func (innerReader) read(c fiber.Ctx) error { c.Queries(); return nil }`, ""},
		{"method on a variable", clean + `func list(c fiber.Ctx) error { r := reader{}; return r.read(c) }
func (reader) read(c fiber.Ctx) error { c.Queries(); return nil }`, "EntriesRoute reads the query with Queries"},
		{"same method name on another type", clean + `func list(c fiber.Ctx) error { return reader{}.read(c) }
func (reader) read(c fiber.Ctx) error { return nil }
func (unrelated) read(c fiber.Ctx) error { c.Queries(); return nil }`, ""},
		{"parameter without a constant", clean + `func list(c fiber.Ctx) error { publicapi.Query(c, "lang"); return nil }`, "without a publicapi.Query* constant"},
		{"read in middleware", `func shared(c fiber.Ctx) error { publicapi.Query(c, publicapi.QueryLang); return nil }
func list(c fiber.Ctx) error { return nil }
func terms(c fiber.Ctx) error { return nil }`, "code outside a route registration reads QueryLang"},
		{"public route registered elsewhere", clean + `func list(c fiber.Ctx) error { return nil }
func more(app *fiber.App) { app.Get(publicapi.Prefix+"/more", nil) }`, "outside registerPublicAPIRoutes"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fset := token.NewFileSet()
			var files []*ast.File
			for name, src := range map[string]string{"publicapi.go": register, "helpers.go": "package httpapi\n" + tc.helpers} {
				file, err := parser.ParseFile(fset, name, src, 0)
				if err != nil {
					t.Fatal(err)
				}
				files = append(files, file)
			}
			got := strings.Join(publicAPIQueryProblems(fset, files, routes), "\n")
			if tc.want == "" && got != "" || !strings.Contains(got, tc.want) {
				t.Fatalf("problems = %q, want %q", got, tc.want)
			}
		})
	}
}

type methodName struct {
	receiver, name string
}

// queryContractEmbeddedTypes names the types embedded in one struct type. The
// package's embeddings are small and same-package, so a promoted method lookup
// needs no import resolution.
func queryContractEmbeddedTypes(decls []ast.Decl) map[string][]string {
	embedded := map[string][]string{}
	for _, decl := range decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok || gen.Tok != token.TYPE {
			continue
		}
		for _, spec := range gen.Specs {
			typeSpec, ok := spec.(*ast.TypeSpec)
			if !ok {
				continue
			}
			structure, ok := typeSpec.Type.(*ast.StructType)
			if !ok {
				continue
			}
			for _, field := range structure.Fields.List {
				if len(field.Names) != 0 {
					continue
				}
				if name := queryContractTypeName(field.Type); name != "" {
					embedded[typeSpec.Name.Name] = append(embedded[typeSpec.Name.Name], name)
				}
			}
		}
	}
	return embedded
}

func queryContractMethodBodies(receiver, name string, methods map[methodName][]ast.Node, embedded map[string][]string) []ast.Node {
	if receiver == "" {
		var bodies []ast.Node
		for method, more := range methods {
			if method.name == name {
				bodies = append(bodies, more...)
			}
		}
		return bodies
	}
	seen := map[string]bool{receiver: true}
	current := []string{receiver}
	for len(current) != 0 {
		var bodies []ast.Node
		var next []string
		for _, owner := range current {
			bodies = append(bodies, methods[methodName{receiver: owner, name: name}]...)
			for _, inner := range embedded[owner] {
				if !seen[inner] {
					seen[inner] = true
					next = append(next, inner)
				}
			}
		}
		if len(bodies) != 0 {
			return bodies
		}
		current = next
	}
	return nil
}

// queryContractTypeName names the type of a method's declared receiver.
func queryContractTypeName(expr ast.Expr) string {
	switch expr := expr.(type) {
	case *ast.Ident:
		return expr.Name
	case *ast.StarExpr:
		return queryContractTypeName(expr.X)
	}
	return ""
}

// queryContractLiteralType names the type of a composite literal or its
// address. Any other expression is "": a name alone may be a variable.
func queryContractLiteralType(expr ast.Expr) string {
	switch expr := expr.(type) {
	case *ast.CompositeLit:
		return queryContractTypeName(expr.Type)
	case *ast.UnaryExpr:
		return queryContractLiteralType(expr.X)
	}
	return ""
}

// publicAPIQueryProblems reports the query reads that break the shared
// contract in the code each public API route can reach. A method call on a
// composite literal follows the nearest method through its embedded types; any
// other receiver follows every method of the package with that name.
func publicAPIQueryProblems(fset *token.FileSet, files []*ast.File, routeQueries map[string]map[string]bool) []string {
	var problems []string
	report := func(n ast.Node, format string, args ...any) {
		problems = append(problems, fset.Position(n.Pos()).String()+" "+fmt.Sprintf(format, args...))
	}
	functionBodies := map[string][]ast.Node{}
	methodBodies := map[methodName][]ast.Node{}
	embeddedTypes := map[string][]string{}
	var functions []*ast.FuncDecl
	var register *ast.FuncDecl
	for _, file := range files {
		for name, names := range queryContractEmbeddedTypes(file.Decls) {
			embeddedTypes[name] = append(embeddedTypes[name], names...)
		}
		for _, decl := range file.Decls {
			switch decl := decl.(type) {
			case *ast.FuncDecl:
				functions = append(functions, decl)
				switch {
				case decl.Name.Name == "registerPublicAPIRoutes":
					register = decl
				case decl.Body == nil:
				case decl.Recv != nil:
					receiver := ""
					if len(decl.Recv.List) != 0 {
						receiver = queryContractTypeName(decl.Recv.List[0].Type)
					}
					methodBodies[methodName{receiver: receiver, name: decl.Name.Name}] = append(methodBodies[methodName{receiver: receiver, name: decl.Name.Name}], decl.Body)
				default:
					functionBodies[decl.Name.Name] = append(functionBodies[decl.Name.Name], decl.Body)
				}
			case *ast.GenDecl:
				for _, spec := range decl.Specs {
					values, ok := spec.(*ast.ValueSpec)
					if !ok || decl.Tok != token.VAR {
						continue
					}
					for _, name := range values.Names {
						for _, value := range values.Values {
							functionBodies[name.Name] = append(functionBodies[name.Name], value)
						}
					}
				}
			}
		}
	}
	if register == nil {
		return []string{"found no registerPublicAPIRoutes; the check is looking in the wrong place"}
	}

	reached := map[ast.Node]bool{}
	check := func(who string, allowed map[string]bool, root ast.Node, skip map[ast.Node]bool) {
		seen := map[ast.Node]bool{}
		var visit func(ast.Node)
		visit = func(root ast.Node) {
			if seen[root] {
				return
			}
			seen[root], reached[root] = true, true
			withConstant := map[ast.Expr]bool{}
			selected := map[*ast.Ident]bool{}
			ast.Inspect(root, func(n ast.Node) bool {
				if skip[n] {
					return false
				}
				switch n := n.(type) {
				case *ast.CallExpr:
					if name, ok := publicAPIContractRead(n); ok {
						withConstant[n.Fun] = true
						if !allowed[name] {
							report(n, "%s reads %s, which its shared query contract does not list", who, name)
						}
					}
				case *ast.SelectorExpr:
					selected[n.Sel] = true
					receiver := queryContractLiteralType(n.X)
					for _, body := range queryContractMethodBodies(receiver, n.Sel.Name, methodBodies, embeddedTypes) {
						visit(body)
					}
					switch n.Sel.Name {
					case "Query", "HasQuery", "Queries", "QueryArgs", "QueryString", "OriginalURL", "RequestURI":
						if !isPublicAPIPackage(n.X) {
							report(n, "%s reads the query with %s; use publicapi.Query or publicapi.HasQuery so the cache contract must list the parameter", who, n.Sel.Name)
						} else if !withConstant[n] {
							report(n, "%s uses publicapi.%s without a publicapi.Query* constant", who, n.Sel.Name)
						}
					}
				case *ast.Ident:
					if selected[n] {
						return true
					}
					for _, body := range functionBodies[n.Name] {
						visit(body)
					}
				}
				return true
			})
		}
		visit(root)
	}

	registrations := map[ast.Node]bool{}
	ast.Inspect(register.Body, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok || !isIdent(call.Fun, "get") {
			return true
		}
		registrations[call] = true
		if len(call.Args) < 2 {
			report(call, "route registration has no handler")
			return false
		}
		route, ok := call.Args[0].(*ast.SelectorExpr)
		if !ok || !isPublicAPIPackage(route.X) || routeQueries[route.Sel.Name] == nil {
			report(call, "route registration does not use a route of the shared contract")
			return false
		}
		for _, handler := range call.Args[1:] {
			check(route.Sel.Name, routeQueries[route.Sel.Name], handler, nil)
		}
		return false
	})
	if len(registrations) == 0 {
		report(register, "found no public API route registrations; the check is looking in the wrong place")
	}
	check("code outside a route registration", nil, register.Body, registrations)

	for _, function := range functions {
		if function.Body == nil || reached[function.Body] {
			continue
		}
		ast.Inspect(function.Body, func(n ast.Node) bool {
			if ident, ok := n.(*ast.Ident); ok && (ident.Name == "publicapi" || ident.Name == "publicAPIBasePath") {
				report(ident, "%s uses the public API contract outside registerPublicAPIRoutes and the code its routes reach", function.Name.Name)
			}
			return true
		})
	}
	return problems
}

func publicAPIRouteQueryConstants(t *testing.T) map[string]map[string]bool {
	t.Helper()
	file, err := parser.ParseFile(token.NewFileSet(), "../publicapi/routes.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	routes := map[string]map[string]bool{}
	for _, decl := range file.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok || gen.Tok != token.VAR {
			continue
		}
		for _, spec := range gen.Specs {
			values, ok := spec.(*ast.ValueSpec)
			if !ok {
				continue
			}
			for i, name := range values.Names {
				if !strings.HasSuffix(name.Name, "Route") || i >= len(values.Values) {
					continue
				}
				routes[name.Name] = queryConstantsInRoute(values.Values[i])
			}
		}
	}
	if len(routes) == 0 {
		t.Fatal("found no routes in ../publicapi/routes.go")
	}
	return routes
}

func queryConstantsInRoute(expr ast.Expr) map[string]bool {
	out := map[string]bool{}
	literal, ok := expr.(*ast.CompositeLit)
	if !ok {
		return out
	}
	for _, element := range literal.Elts {
		field, ok := element.(*ast.KeyValueExpr)
		if !ok || !isIdent(field.Key, "Query") {
			continue
		}
		list, ok := field.Value.(*ast.CompositeLit)
		if !ok {
			continue
		}
		for _, item := range list.Elts {
			if ident, ok := item.(*ast.Ident); ok {
				out[ident.Name] = true
			}
		}
	}
	return out
}

func publicAPIContractRead(call *ast.CallExpr) (string, bool) {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || !isPublicAPIPackage(sel.X) || (sel.Sel.Name != "Query" && sel.Sel.Name != "HasQuery") {
		return "", false
	}
	if len(call.Args) != 2 {
		return "", false
	}
	constant, ok := call.Args[1].(*ast.SelectorExpr)
	if !ok || !isPublicAPIPackage(constant.X) || !strings.HasPrefix(constant.Sel.Name, "Query") {
		return "", false
	}
	return constant.Sel.Name, true
}

func isPublicAPIPackage(expr ast.Expr) bool {
	return isIdent(expr, "publicapi")
}

func isIdent(expr ast.Expr, name string) bool {
	ident, ok := expr.(*ast.Ident)
	return ok && ident.Name == name
}
