package httpapi_test

import (
	"strings"
	"testing"

	"jufe-algo/internal/platform/httpapi"
	"jufe-algo/internal/platform/session"
)

// TestNewRouterPlatformRejectsMissingVersionReader is the regression lock for the P0 gap:
// a composition root that wired sessions but forgot the session_version reader used to
// get a router that silently skipped revocation checks. It must refuse to build instead.
func TestNewRouterPlatformRejectsMissingVersionReader(t *testing.T) {
	defer func() {
		recovered := recover()
		message, ok := recovered.(string)
		if !ok {
			t.Fatalf("panic = %v, want a descriptive string", recovered)
		}
		if !strings.Contains(message, "RouterDeps.Versions") {
			t.Fatalf("panic message must name the missing field: %q", message)
		}
	}()
	_ = httpapi.NewRouterPlatform(httpapi.RouterDeps{
		// Only the non-nil check runs before the panic; no request is served, so the
		// manager never touches its store.
		Sessions: session.NewManager(nil, session.Options{}),
		Logger:   discardLogger(),
	})
	t.Fatal("NewRouterPlatform must panic when Sessions is set without Versions")
}

// TestNewRouterPlatformRejectsMissingPrincipalSource is the same fail-fast lock for
// the principal stage: a composition root that wired sessions but no PrincipalSource
// would build a router in which every private handler answers 401 to a valid session
// (the caller is resolved nowhere). It must refuse to build instead.
func TestNewRouterPlatformRejectsMissingPrincipalSource(t *testing.T) {
	defer func() {
		recovered := recover()
		message, ok := recovered.(string)
		if !ok {
			t.Fatalf("panic = %v, want a descriptive string", recovered)
		}
		if !strings.Contains(message, "RouterDeps.Principals") {
			t.Fatalf("panic message must name the missing field: %q", message)
		}
	}()
	_ = httpapi.NewRouterPlatform(httpapi.RouterDeps{
		Sessions: session.NewManager(nil, session.Options{}),
		Versions: staticVersionReader(0),
		Logger:   discardLogger(),
	})
	t.Fatal("NewRouterPlatform must panic when Sessions is set without Principals")
}

// TestNewRouterPlatformAcceptsRoutingOnlyShim keeps the test-only escape hatch
// explicit: with no session manager at all the guards stay quiet (routing tests
// pass none of the three); production always passes all of them.
func TestNewRouterPlatformAcceptsRoutingOnlyShim(t *testing.T) {
	router := httpapi.NewRouterPlatform(httpapi.RouterDeps{Logger: discardLogger()})
	if router == nil {
		t.Fatal("a routing-only composition must still build")
	}
}
