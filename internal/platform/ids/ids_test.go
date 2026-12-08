package ids

import (
	"testing"
	"time"

	"github.com/google/uuid"

	"jufe-algo/internal/platform/clock"
)

func TestNewUUIDv7LayoutAndClock(t *testing.T) {
	t.Parallel()
	base := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	tests := []struct {
		name      string
		advance   time.Duration
		wantMilli int64
	}{
		{name: "base time", wantMilli: base.UnixMilli()},
		{name: "after advance", advance: 1500 * time.Millisecond, wantMilli: base.UnixMilli() + 1500},
	}
	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			clk := clock.NewFixed(base)
			if tc.advance != 0 {
				clk.Advance(tc.advance)
			}
			id, err := New(clk).New()
			if err != nil {
				t.Fatalf("New() error: %v", err)
			}
			if id.Version() != 7 {
				t.Fatalf("version = %d, want 7", id.Version())
			}
			if id.Variant() != uuid.RFC4122 {
				t.Fatalf("variant = %v, want RFC4122", id.Variant())
			}
			ts, err := Timestamp(id)
			if err != nil {
				t.Fatalf("Timestamp() error: %v", err)
			}
			if got := ts.UnixMilli(); got != tc.wantMilli {
				t.Fatalf("timestamp = %d, want %d", got, tc.wantMilli)
			}
		})
	}
}

func TestNewUUIDv7MonotonicWithinSameMillisecond(t *testing.T) {
	t.Parallel()
	clk := clock.NewFixed(time.UnixMilli(1_800_000_000_000))
	gen := New(clk)
	prev := uuid.Nil
	for i := 0; i < 4096; i++ {
		id, err := gen.New()
		if err != nil {
			t.Fatalf("New() error: %v", err)
		}
		if i > 0 && id.String() <= prev.String() {
			t.Fatalf("id[%d] = %s is not greater than %s", i, id, prev)
		}
		prev = id
	}
}

func TestNewUUIDv7CounterOverflowBorrowsNextMillisecond(t *testing.T) {
	t.Parallel()
	clk := clock.NewFixed(time.UnixMilli(1_800_000_000_000))
	gen := New(clk)
	// Exhaust the 12-bit per-millisecond counter (4096 values, first uses seq 0).
	for i := 0; i < 4096; i++ {
		if _, err := gen.New(); err != nil {
			t.Fatalf("New() error: %v", err)
		}
	}
	id, err := gen.New()
	if err != nil {
		t.Fatalf("New() error: %v", err)
	}
	ts, err := Timestamp(id)
	if err != nil {
		t.Fatalf("Timestamp() error: %v", err)
	}
	if got, want := ts.UnixMilli(), time.UnixMilli(1_800_000_000_000).UnixMilli()+1; got != want {
		t.Fatalf("overflow timestamp = %d, want %d", got, want)
	}
}

func TestTimestampRejectsNonV7(t *testing.T) {
	t.Parallel()
	if _, err := Timestamp(uuid.New()); err == nil {
		t.Fatal("Timestamp(v4) = nil error, want error")
	}
}

func TestGeneratorConcurrentUnique(t *testing.T) {
	t.Parallel()
	gen := New(clock.NewFixed(time.UnixMilli(1_800_000_000_000)))
	const workers = 8
	const perWorker = 200
	results := make(chan uuid.UUID, workers*perWorker)
	for i := 0; i < workers; i++ {
		go func() {
			for j := 0; j < perWorker; j++ {
				results <- gen.MustNew()
			}
		}()
	}
	seen := make(map[uuid.UUID]struct{}, workers*perWorker)
	for i := 0; i < workers*perWorker; i++ {
		id := <-results
		if _, dup := seen[id]; dup {
			t.Fatalf("duplicate uuid %s", id)
		}
		seen[id] = struct{}{}
	}
}
