package org_test

// The session port is required, not optional: a composition root that forgets it
// must fail at startup instead of serving management writes without a real
// principal (same fail-fast precedent as httpapi's session_version gate).

import (
	"strings"
	"testing"

	"jufe-algo/internal/org"
)

func TestNewPanicsWithoutSessions(t *testing.T) {
	defer func() {
		recovered := recover()
		if recovered == nil {
			t.Fatal("org.New must panic when Deps.Sessions is nil")
		}
		msg, ok := recovered.(string)
		if !ok || !strings.Contains(msg, "Deps.Sessions") {
			t.Fatalf("panic = %v, want a message naming Deps.Sessions", recovered)
		}
	}()
	// Database/Clock are irrelevant: the session gate must reject before wiring.
	org.New(org.Deps{})
}
