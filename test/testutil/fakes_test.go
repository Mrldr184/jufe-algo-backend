package testutil

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"

	"jufe-algo/internal/platform/audit"
)

func TestFixedIDsReturnsConfiguredID(t *testing.T) {
	want := uuid.MustParse("0192f0c4-7a3b-7c4d-8e9f-000000000001")
	got, err := FixedIDs{ID: want}.New()
	if err != nil || got != want {
		t.Fatalf("New = %v, %v; want %v", got, err, want)
	}
}

func TestRecordingAuditWriterRecordsAndReportsError(t *testing.T) {
	writer := &RecordingAuditWriter{}
	first := audit.Entry{Action: "admin.class.create"}
	if err := writer.Write(context.Background(), first); err != nil {
		t.Fatalf("Write: %v", err)
	}
	if got := writer.Single(t); got.Action != first.Action {
		t.Fatalf("Single = %+v", got)
	}
	failure := errors.New("audit down")
	writer.Err = failure
	second := audit.Entry{Action: "admin.class.update"}
	if err := writer.Write(context.Background(), second); !errors.Is(err, failure) {
		t.Fatalf("Write err = %v, want %v", err, failure)
	}
	if writer.Len() != 2 || len(writer.Entries()) != 2 {
		t.Fatalf("entries = %d, want 2", writer.Len())
	}
	actions := writer.Actions()
	if len(actions) != 2 || actions[0] != first.Action || actions[1] != second.Action {
		t.Fatalf("Actions = %v", actions)
	}
	entries := writer.Entries()
	entries[0].Action = "mutated"
	if writer.Entries()[0].Action != first.Action {
		t.Fatal("Entries must return a copy")
	}

	_, message := failureMessage(t, func(r *fakeReporter) { writer.Single(r) })
	if !strings.Contains(message, "audit entries = 2, want 1") {
		t.Fatalf("Single failure = %q", message)
	}
}

func TestRecordingAuditWriterIsConcurrencySafe(t *testing.T) {
	writer := &RecordingAuditWriter{}
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				_ = writer.Write(context.Background(), audit.Entry{Action: "x"})
				_ = writer.Entries()
				_ = writer.Actions()
				_ = writer.Len()
			}
		}()
	}
	wg.Wait()
	if writer.Len() != 16*20 {
		t.Fatalf("entries = %d, want %d", writer.Len(), 16*20)
	}
}
