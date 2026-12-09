package app

// R30-1: POST /api/problems/resolve promises order/length preservation and the
// contract caps urls at 50. More than 50 combined inputs must be 400, never a
// silent truncation.

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"jufe-algo/internal/platform/problem"
)

func TestResolveCapsInputsAt50(t *testing.T) {
	svc := NewResolveService()
	urls := make([]string, maxResolveInputs)
	for i := range urls {
		urls[i] = fmt.Sprintf("https://codeforces.com/problemset/problem/%d/A", i+1)
	}
	items, err := svc.Resolve(context.Background(), urls, "")
	if err != nil {
		t.Fatalf("50 inputs rejected: %v", err)
	}
	if len(items) != maxResolveInputs {
		t.Fatalf("50 inputs: items = %d, want %d", len(items), maxResolveInputs)
	}

	_, err = svc.Resolve(context.Background(), append(urls, "https://codeforces.com/problemset/problem/51/B"), "")
	requireInvalidArgument(t, err, "51 urls")
	if !strings.Contains(err.Error(), "50") {
		t.Errorf("error must state the 50-row cap, got %q", err.Error())
	}

	// text tokens count against the same budget: 1 url + 50 tokens = 51.
	tokens := strings.Repeat("https://codeforces.com/problemset/problem/1/A ", maxResolveInputs)
	_, err = svc.Resolve(context.Background(), []string{"https://atcoder.jp/contests/abc300/tasks/abc300_a"}, tokens)
	requireInvalidArgument(t, err, "1 url + 50 text tokens")
}

func requireInvalidArgument(t *testing.T, err error, what string) {
	t.Helper()
	perr := problem.AsError(err)
	if perr == nil || perr.Status != 400 || perr.Code != problem.InvalidArgument {
		t.Fatalf("%s: err = %v, want 400 INVALID_ARGUMENT", what, err)
	}
}
