package app

import (
	"context"
	"testing"

	"jufe-algo/internal/platform/problem"
)

// TestClassCreateAuditUsesTraceIDAsRequestID pins that the audit row written by
// an ORG management write carries the request trace id from problem.TraceID.
func TestClassCreateAuditUsesTraceIDAsRequestID(t *testing.T) {
	writer := &fakeAuditWriter{}
	svc := NewClassService(newMemClasses(), newPlacementFor(newMemStudents(), newMemMembers()),
		immediateTx{}, newTestClock(), writer, testLogger())
	ctx := problem.WithTraceID(context.Background(), "req-org-audit-1")
	if _, err := svc.Create(ctx, testAdminActor(), CreateClassInput{Type: "ADMIN", Name: "审计班"}); err != nil {
		t.Fatalf("Create: %v", err)
	}
	entries := writer.snapshot()
	if len(entries) != 1 {
		t.Fatalf("audit entries = %d, want 1", len(entries))
	}
	entry := entries[0]
	if entry.RequestID != "req-org-audit-1" || entry.RequestID != problem.TraceID(ctx) {
		t.Fatalf("audit request_id = %q, want %q (problem.TraceID)", entry.RequestID, problem.TraceID(ctx))
	}
	if entry.Action != "admin.class.create" {
		t.Fatalf("audit action = %q, want admin.class.create", entry.Action)
	}
}
