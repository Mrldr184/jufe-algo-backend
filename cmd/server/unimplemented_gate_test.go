package main

// Gate for the remaining W3 temporary adapter (public_unimplemented.go).
//
// Slice A removed the private adapter entirely (plugin authorizations now have a real
// handler). The public adapter still covers the three plugin sync-session operations of
// slice B; its danger is silent growth, so these tests fail when a method is ADDED.
// Shrinking is the expected direction, and W3 close-out deletes both the file and this
// test (grep for `unimplementedPublicPlugin` must return nothing).

import (
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"testing"

	publicapi "jufe-algo/api/gen/go/public"
	"jufe-algo/internal/platform/problem"
)

// w3UnimplementedPublicAllowed is the frozen set of PUBLIC plugin operations still stubbed.
var w3UnimplementedPublicAllowed = map[string]struct{}{
	"PostPluginSyncSession":     {},
	"PostPluginSyncSessionPage": {},
	"GetPluginSyncSession":      {},
}

// adapterMethodNames parses one adapter file and returns its method names.
func adapterMethodNames(t *testing.T, file, receiver string) []string {
	t.Helper()
	parsed, err := parser.ParseFile(token.NewFileSet(), file, nil, 0)
	if err != nil {
		t.Fatalf("parse %s: %v", file, err)
	}
	var names []string
	for _, decl := range parsed.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Recv == nil || len(fn.Recv.List) == 0 {
			continue
		}
		star, ok := fn.Recv.List[0].Type.(*ast.StarExpr)
		if !ok {
			continue
		}
		ident, ok := star.X.(*ast.Ident)
		if !ok || ident.Name != receiver {
			continue
		}
		names = append(names, fn.Name.Name)
	}
	return names
}

// TestPublicAdapterOnlyShrinks locks the public plugin adapter.
func TestPublicAdapterOnlyShrinks(t *testing.T) {
	names := adapterMethodNames(t, "public_unimplemented.go", "unimplementedPublicPlugin")
	if len(names) == 0 {
		t.Fatalf("public_unimplemented.go has no methods; delete it and this test")
	}
	for _, name := range names {
		if _, ok := w3UnimplementedPublicAllowed[name]; !ok {
			t.Fatalf("%s was added to public_unimplemented.go; implement it or open a task "+
				"instead of parking real work behind a 503", name)
		}
	}
}

// TestAdaptersAnswerUnavailable pins the response shape: 503 UNAVAILABLE, never success.
func TestAdaptersAnswerUnavailable(t *testing.T) {
	_, err := newUnimplementedPublicPlugin().PostPluginSyncSession(context.Background(),
		publicapi.PostPluginSyncSessionRequestObject{})
	if err == nil {
		t.Fatal("stub must return an error, not a success response")
	}
	problemErr := problem.AsError(err)
	if problemErr == nil {
		t.Fatalf("stub must return a problem error, got %v", err)
	}
	if problemErr.Code != problem.Unavailable {
		t.Fatalf("code = %s, want UNAVAILABLE", problemErr.Code)
	}
	if status := problem.StatusFor(problemErr.Code); status != 503 {
		t.Fatalf("status = %d, want 503", status)
	}
}
