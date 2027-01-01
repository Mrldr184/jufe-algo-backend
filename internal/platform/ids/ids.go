// Package ids is the UUIDv7 generator seam (ADR-008: UUIDv7 primary keys).
//
// UUIDv7 layout (RFC 9562 §5.7): 48-bit unix_ts_ms | ver=7 | 12-bit rand_a |
// var=0b10 | 62-bit rand_b. We keep the generator monotonic within the same
// millisecond via the rand_a counter, so IDs sort by creation order even when
// the clock resolution is coarser than the emission rate.
package ids

import (
	"crypto/rand"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/google/uuid"

	"jufe-algo/internal/platform/clock"
)

// Generator produces UUIDv7 identifiers. It is safe for concurrent use.
type Generator struct {
	clock clock.Clock
	mu    sync.Mutex
	last  int64 // last unix_ts_ms
	seq   uint16
}

// New builds a generator bound to the given clock.
func New(clk clock.Clock) *Generator {
	if clk == nil {
		clk = clock.System{}
	}
	return &Generator{clock: clk}
}

// Source is the shared id-generation seam. *Generator is the production
// implementation; tests may inject deterministic fakes without depending on
// crypto/rand. Domains reference this one type instead of declaring their own.
type Source interface {
	New() (uuid.UUID, error)
}

// New returns the next UUIDv7.
func (g *Generator) New() (uuid.UUID, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[6:]); err != nil {
		return uuid.Nil, fmt.Errorf("generate uuidv7: read random: %w", err)
	}
	ts, seq := g.nextTimestamp()
	if err := writeUUIDv7(raw[:], ts, seq); err != nil {
		return uuid.Nil, err
	}
	return uuid.UUID(raw), nil
}

// MustNew is a convenience for call sites that cannot handle an error
// (composition root only). It panics when the system entropy source fails.
func (g *Generator) MustNew() uuid.UUID {
	id, err := g.New()
	if err != nil {
		panic(err)
	}
	return id
}

// nextTimestamp returns a monotonically non-decreasing unix_ts_ms plus the
// 12-bit rand_a counter value.
func (g *Generator) nextTimestamp() (int64, uint16) {
	g.mu.Lock()
	defer g.mu.Unlock()
	now := g.clock.Now().UnixMilli()
	if now <= g.last {
		now = g.last
		g.seq++
		if g.seq > 0x0fff {
			// 12-bit counter exhausted within one millisecond: borrow the next one.
			now++
			g.last = now
			g.seq = 0
			return now, 0
		}
		return now, g.seq
	}
	g.last = now
	g.seq = 0
	return now, 0
}

func writeUUIDv7(raw []byte, unixMilli int64, seq uint16) error {
	if len(raw) != 16 {
		return errors.New("uuidv7: buffer must be 16 bytes")
	}
	if unixMilli < 0 || unixMilli > 0xffffffffffff {
		return fmt.Errorf("uuidv7: timestamp %d out of 48-bit range", unixMilli)
	}
	raw[0] = byte(unixMilli >> 40)
	raw[1] = byte(unixMilli >> 32)
	raw[2] = byte(unixMilli >> 24)
	raw[3] = byte(unixMilli >> 16)
	raw[4] = byte(unixMilli >> 8)
	raw[5] = byte(unixMilli)
	raw[6] = 0x70 | byte(seq>>8)&0x0f // version 7 + rand_a high nibble
	raw[7] = byte(seq)
	raw[8] = (raw[8] & 0x3f) | 0x80 // variant 0b10, keep the random rand_b bits
	return nil
}

// Timestamp extracts the embedded UUIDv7 unix millisecond timestamp.
func Timestamp(id uuid.UUID) (time.Time, error) {
	if id.Version() != 7 {
		return time.Time{}, fmt.Errorf("uuid %s is not version 7", id)
	}
	ms := int64(id[0])<<40 | int64(id[1])<<32 | int64(id[2])<<24 |
		int64(id[3])<<16 | int64(id[4])<<8 | int64(id[5])
	return time.UnixMilli(ms).UTC(), nil
}
