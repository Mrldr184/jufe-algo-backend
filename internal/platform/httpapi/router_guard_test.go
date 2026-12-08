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
