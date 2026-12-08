package main

// Gate for the W3 temporary adapters (private_unimplemented.go, public_unimplemented.go).
//
// Contract-first batches land endpoints before their handlers exist; the adapters keep the
// tree building and answer 503 UNAVAILABLE rather than faking success. Their danger is
// silent growth: parking real work behind a 503 and forgetting it. These tests fail when a
// method is ADDED to either adapter; shrinking is the expected direction, and W3 close-out
// deletes both files and these tests (grep for `unimplementedPrivate` /
// `unimplementedPublicPlugin` must return nothing).

import (
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"testing"

	privateapi "jufe-algo/api/gen/go/private"
	publicapi "jufe-algo/api/gen/go/public"
	"jufe-algo/internal/platform/problem"
)

// w3UnimplementedPrivateAllowed is the frozen set of private operations still stubbed.
var w3UnimplementedPrivateAllowed = map[string]struct{}{
	"GetClassStatistics":        {},
	"GetTeamStatistics":         {},
	"GetRankings":               {},
	"GetAchievements":           {},
	"GetContests":               {},
	"GetContestMatrix":          {},
	"GetContestCalendar":        {},
	"GetOJAccounts":             {},
	"PostOJAccount":             {},
	"PatchOJAccount":            {},
	"DeleteOJAccount":           {},
	"GetOJAccountSyncState":     {},
	"GetSyncJobs":               {},
	"PostSyncJob":               {},
	"GetSyncJob":                {},
	"GetPluginAuthorizations":   {},
	"PostPluginAuthorization":   {},
	"DeletePluginAuthorization": {},
}

// w3UnimplementedPublicAllowed is the frozen set of PUBLIC plugin operations still stubbed.
var w3UnimplementedPublicAllowed = map[string]struct{}{
	"PostPluginClaim":           {},
	"PostPluginToken":           {},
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

// assertOnlyShrinks fails when the adapter declares an operation outside its whitelist.
func assertOnlyShrinks(t *testing.T, file, receiver string, allowed map[string]struct{}) {
	t.Helper()
	names := adapterMethodNames(t, file, receiver)
	if len(names) == 0 {
		t.Fatalf("%s has no methods; delete it and this test", file)
	}
	for _, name := range names {
		if _, ok := allowed[name]; !ok {
			t.Fatalf("%s was added to %s; implement it or open a task instead of parking real "+
				"work behind a 503", name, file)
		}
	}
}

// TestPrivateAdapterOnlyShrinks locks the private adapter.
func TestPrivateAdapterOnlyShrinks(t *testing.T) {
	assertOnlyShrinks(t, "private_unimplemented.go", "unimplementedPrivate", w3UnimplementedPrivateAllowed)
}

// TestPublicAdapterOnlyShrinks locks the public plugin adapter.
func TestPublicAdapterOnlyShrinks(t *testing.T) {
	assertOnlyShrinks(t, "public_unimplemented.go", "unimplementedPublicPlugin", w3UnimplementedPublicAllowed)
}

// TestAdaptersAnswerUnavailable pins the response shape: 503 UNAVAILABLE, never success.
func TestAdaptersAnswerUnavailable(t *testing.T) {
	cases := []struct {
		name string
		err  error
	}{
		{"private", func() error {
			_, e := newUnimplementedPrivate().GetRankings(context.Background(), privateapi.GetRankingsRequestObject{})
			return e
		}()},
		{"public", func() error {
			_, e := newUnimplementedPublicPlugin().PostPluginClaim(context.Background(), publicapi.PostPluginClaimRequestObject{})
			return e
		}()},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if c.err == nil {
				t.Fatal("stub must return an error, not a success response")
			}
			problemErr := problem.AsError(c.err)
			if problemErr == nil {
				t.Fatalf("stub must return a problem error, got %v", c.err)
			}
			if problemErr.Code != problem.Unavailable {
				t.Fatalf("code = %s, want UNAVAILABLE", problemErr.Code)
			}
			if status := problem.StatusFor(problemErr.Code); status != 503 {
				t.Fatalf("status = %d, want 503", status)
			}
		})
	}
}
