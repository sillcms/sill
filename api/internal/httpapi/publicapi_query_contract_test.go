package httpapi

import (
	"go/ast"
	"go/parser"
	"go/token"
	"strings"
	"testing"
)

// TestPublicAPIQueryAccessUsesSharedContract keeps every public API query read
// inside the registration of a route whose shared contract lists that
// parameter. The runtime accessor panics on a mismatch too; this test names
// the mismatch before a request has to find it.
func TestPublicAPIQueryAccessUsesSharedContract(t *testing.T) {
	routeQueries := publicAPIRouteQueryConstants(t)
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "publicapi.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}

	inRoute := map[token.Pos]bool{}
	registrations := 0
	ast.Inspect(file, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok || !isIdent(call.Fun, "get") {
			return true
		}
		registrations++
		if len(call.Args) < 2 {
			t.Errorf("%s route registration has no handler", fset.Position(call.Pos()))
			return true
		}
		route, ok := call.Args[0].(*ast.SelectorExpr)
		if !ok || !isPublicAPIPackage(route.X) {
			t.Errorf("%s route registration does not use a publicapi route", fset.Position(call.Pos()))
			return true
		}
		allowed := routeQueries[route.Sel.Name]
		if allowed == nil {
			t.Errorf("%s uses %s, which the shared route contract does not define", fset.Position(call.Pos()), route.Sel.Name)
			return true
		}
		ast.Inspect(call, func(inner ast.Node) bool {
			read, ok := inner.(*ast.CallExpr)
			if !ok {
				return true
			}
			name, ok := publicAPIContractRead(read)
			if !ok {
				return true
			}
			inRoute[read.Pos()] = true
			if !allowed[name] {
				t.Errorf("%s reads %s on %s, whose shared query contract does not list it", fset.Position(read.Pos()), name, route.Sel.Name)
			}
			return true
		})
		return true
	})
	if registrations == 0 {
		t.Fatal("found no public API route registrations; the test is looking in the wrong place")
	}

	ast.Inspect(file, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		if _, ok := publicAPIContractRead(call); ok {
			if !inRoute[call.Pos()] {
				t.Errorf("%s reads a query outside a route registration; keep the read in the handler so its route contract is visible", fset.Position(call.Pos()))
			}
		} else if isPublicAPIPackage(sel.X) && (sel.Sel.Name == "Query" || sel.Sel.Name == "HasQuery") {
			t.Errorf("%s uses %s without a publicapi.Query* constant", fset.Position(call.Pos()), sel.Sel.Name)
		}
		switch sel.Sel.Name {
		case "Query", "Queries":
			if !isPublicAPIPackage(sel.X) {
				t.Errorf("%s reads a query directly; use publicapi.Query so the cache contract must list the parameter", fset.Position(call.Pos()))
			}
		case "QueryArgs":
			t.Errorf("%s reads query arguments directly; use publicapi.Query or publicapi.HasQuery so the cache contract must list the parameter", fset.Position(call.Pos()))
		}
		return true
	})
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
