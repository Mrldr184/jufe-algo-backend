package main

// W5 enqueue contract (08 §2.14 #3 / §2.15 #2).
//
// CNT broadcast fan-out and EXP job creation both write a business row and insert
// the River job as ONE unit. The adapters must therefore refuse to enqueue outside
// the caller's transaction instead of opening their own: a second transaction would
// leave an orphan job on rollback (or a job pointing at a row that never existed),
// and neither failure is visible at request time. Everything past the tx check needs
// a real River client and is covered by the integration tier.

import (
	"context"
	"strings"
	"testing"

	"github.com/google/uuid"
)

// TestContentEnqueuerRequiresAmbientTx locks the CNT enqueue precondition.
func TestContentEnqueuerRequiresAmbientTx(t *testing.T) {
	enqueuer := newW5Enqueuers().content
	err := enqueuer.EnqueueBroadcast(context.Background(), uuid.New())
	if err == nil || !strings.Contains(err.Error(), "ambient transaction") {
		t.Fatalf("err = %v, want an ambient-transaction failure", err)
	}
}

// TestExportEnqueuerRequiresAmbientTx locks the EXP enqueue precondition.
func TestExportEnqueuerRequiresAmbientTx(t *testing.T) {
	enqueuer := newW5Enqueuers().export
	if _, err := enqueuer.InsertTx(context.Background(), uuid.New()); err == nil ||
		!strings.Contains(err.Error(), "ambient transaction") {
		t.Fatalf("err = %v, want an ambient-transaction failure", err)
	}
}
