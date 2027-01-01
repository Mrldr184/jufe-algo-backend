package testutil

// Shared in-memory scs.Store for session middleware tests. It mirrors the
// production platform.sessions predicate "expiry > now()" so time-based session
// behavior can be exercised without PostgreSQL.

import (
	"sync"
	"time"
)

// MemStoreEntry is one stored session row returned by MemStore.Entry.
type MemStoreEntry struct {
	Body    []byte
	Expires time.Time
}

// MemStoreOption configures a MemStore.
type MemStoreOption func(*MemStore)

// WithMemStoreClock makes Find compare expiry against now instead of wall time.
func WithMemStoreClock(now func() time.Time) MemStoreOption {
	return func(s *MemStore) { s.now = now }
}

// WithMemStoreKey transforms a raw token before indexing it (for example
// session.TokenHash) so tests can verify hashed-key storage.
func WithMemStoreKey(key func(string) string) MemStoreOption {
	return func(s *MemStore) { s.key = key }
}

// MemStore is a concurrency-safe in-memory scs.Store (Find/Commit/Delete).
type MemStore struct {
	mu      sync.Mutex
	now     func() time.Time
	key     func(string) string
	entries map[string]MemStoreEntry
}

// NewMemStore builds an empty store; the defaults use the wall clock and raw tokens.
func NewMemStore(opts ...MemStoreOption) *MemStore {
	s := &MemStore{
		now:     time.Now,
		key:     func(token string) string { return token },
		entries: make(map[string]MemStoreEntry),
	}
	for _, opt := range opts {
		opt(s)
	}
	return s
}

// Find returns the stored body when the row exists and has not expired.
func (s *MemStore) Find(token string) ([]byte, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry, ok := s.entries[s.key(token)]
	if !ok || !entry.Expires.After(s.now()) {
		return nil, false, nil
	}
	return append([]byte(nil), entry.Body...), true, nil
}

// Commit stores a copy of body under token with the given absolute expiry.
func (s *MemStore) Commit(token string, body []byte, expires time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.entries[s.key(token)] = MemStoreEntry{Body: append([]byte(nil), body...), Expires: expires}
	return nil
}

// Delete removes the row for token; deleting a missing row is a no-op.
func (s *MemStore) Delete(token string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.entries, s.key(token))
	return nil
}

// Entry reports the stored row regardless of expiry.
func (s *MemStore) Entry(token string) (MemStoreEntry, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry, ok := s.entries[s.key(token)]
	if !ok {
		return MemStoreEntry{}, false
	}
	entry.Body = append([]byte(nil), entry.Body...)
	return entry, true
}

// Has reports whether a row exists regardless of expiry.
func (s *MemStore) Has(token string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.entries[s.key(token)]
	return ok
}

// Len returns the number of stored rows regardless of expiry.
func (s *MemStore) Len() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.entries)
}
