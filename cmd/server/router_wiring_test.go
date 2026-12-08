package main

// Composition-root regression lock for the session_version gap (F-1).
//
// The earlier W1 test passed because it rebuilt the middleware chain by hand: that
// copy contained RequireCurrentVersion while the assembled binary did not. This test
// calls the SAME builder cmd/server uses and asserts two things: the builder carries a
// version reader, and the router it feeds actually builds (NewRouterPlatform refuses
// deps that would silently skip the check).

import (
	"context"
	"io"
	"log/slog"
	"testing"

	"github.com/alexedwards/scs/v2/memstore"

	"jufe-algo/internal/platform/httpapi"
	"jufe-algo/internal/platform/session"
)

// staticVersions implements session.VersionReader for the wiring test.
type staticVersions int

// SessionVersion reports a fixed version.
func (s staticVersions) SessionVersion(context.Context, string) (int, error) { return int(s), nil }

// TestRouterDepsWireSessionVersion is the combination-root lock.
func TestRouterDepsWireSessionVersion(t *testing.T) {
	manager := session.NewManager(memstore.New(), session.Options{})
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))

	deps := newRouterDeps(nil, nil, nil, manager, staticVersions(0), logger, nil)
	if deps.Versions == nil {
		t.Fatal("newRouterDeps dropped Versions: session revocation would be skipped")
	}
	if deps.Sessions == nil {
		t.Fatal("newRouterDeps dropped Sessions")
	}
	// Panics if the deps would build a router without session_version enforcement.
	_ = httpapi.NewRouterPlatform(deps)
}
