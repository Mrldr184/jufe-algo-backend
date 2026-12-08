package main

// Gate for the W3 temporary adapter (private_unimplemented.go).
//
// The adapter exists so the contract can land before its implementation without breaking
// the build. Its danger is silent growth: someone could park a real endpoint behind a 503
// and forget it. This test therefore fails when a method is ADDED; deleting methods (the
// expected direction) is always allowed, and W3 close-out removes the file entirely.

import (
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"testing"

	privateapi "jufe-algo/api/gen/go/private"
	"jufe-algo/internal/platform/problem"
)

// w3UnimplementedAllowed is the frozen set of OJD operations still stubbed.
//
// Shrinking this list is the goal; growing it is a bug (a new 503 would hide unfinished
// work). W3 close-out deletes both the file and this map.
var w3UnimplementedAllowed = map[string]struct{}{
	"DeleteOJAccount":            {},
	"DeletePluginAuthorization":  {},
	"GetAchievements":            {},
	"GetClassStatistics":         {},
	"GetContestCalendar":         {},
	"GetContestMatrix":           {},
	"GetContests":                {},
	"GetOJAccountSyncState":      {},
	"GetOJAccounts":              {},
	"GetPluginAuthorizations":    {},
	"GetRankings":                {},
	"GetSubmission":              {},
	"GetSubmissions":             {},
	"GetSyncJob":                 {},
	"GetSyncJobs":                {},
	"GetTeamStatistics":          {},
	"GetUserStatistics":          {},
	"GetUserStatisticsHeatmap":   {},
	"GetUserStatisticsPlatforms": {},
	"PatchOJAccount":             {},
	"PostOJAccount":              {},
	"PostPluginAuthorization":    {},
	"PostProblemsResolve":        {},
	"PostSyncJob":                {},
}

// TestUnimplementedAdapterOnlyShrinks locks the "no new stubs" rule.
func TestUnimplementedAdapterOnlyShrinks(t *testing.T) {
	parsed, err := parser.ParseFile(token.NewFileSet(), "private_unimplemented.go", nil, 0)
	if err != nil {
		t.Fatalf("parse adapter: %v", err)
	}
	methods := 0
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
		if !ok || ident.Name != "unimplementedPrivate" {
			continue
		}
		methods++
		if _, allowed := w3UnimplementedAllowed[fn.Name.Name]; !allowed {
			t.Fatalf("%s was added to the temporary adapter; implement it or open a task "+
				"instead of parking real work behind a 503", fn.Name.Name)
		}
	}
	if methods == 0 {
		t.Fatal("adapter has no methods; delete private_unimplemented.go and this test")
	}
}

// TestUnimplementedAdapterAnswersUnavailable pins the response shape: 503 UNAVAILABLE,
// never a fake success.
func TestUnimplementedAdapterAnswersUnavailable(t *testing.T) {
	_, err := newUnimplementedPrivate().GetSubmissions(context.Background(),
		privateapi.GetSubmissionsRequestObject{})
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
