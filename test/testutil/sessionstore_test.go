package testutil

import (
	"testing"
	"time"
)

func TestMemStoreRoundTripAndExpiry(t *testing.T) {
	now := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	store := NewMemStore(WithMemStoreClock(func() time.Time { return now }))
	body := []byte("session-data")
	if err := store.Commit("tok", body, now.Add(time.Minute)); err != nil {
		t.Fatalf("Commit: %v", err)
	}
	body[0] = 'X'
	got, found, err := store.Find("tok")
	if err != nil || !found || string(got) != "session-data" {
		t.Fatalf("Find = %q, %v, %v", got, found, err)
	}
	got[0] = 'Y'
	if again, _, _ := store.Find("tok"); string(again) != "session-data" {
		t.Fatalf("Find leaked the stored slice: %q", again)
	}
	entry, ok := store.Entry("tok")
	if !ok || !entry.Expires.Equal(now.Add(time.Minute)) || string(entry.Body) != "session-data" {
		t.Fatalf("Entry = %+v, %v", entry, ok)
	}
	if !store.Has("tok") || store.Len() != 1 {
		t.Fatalf("Has/Len = %v/%d", store.Has("tok"), store.Len())
	}
	now = now.Add(time.Minute)
	if _, found, _ := store.Find("tok"); found {
		t.Fatal("Find returned an expired row")
	}
	if !store.Has("tok") || store.Len() != 1 {
		t.Fatal("expiry must not delete the row")
	}
	if err := store.Delete("tok"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if err := store.Delete("missing"); err != nil {
		t.Fatalf("Delete missing: %v", err)
	}
	if store.Has("tok") || store.Len() != 0 {
		t.Fatalf("after delete Has/Len = %v/%d", store.Has("tok"), store.Len())
	}
}

func TestMemStoreKeyFuncHidesRawToken(t *testing.T) {
	store := NewMemStore(WithMemStoreKey(func(token string) string { return "h:" + token }))
	if err := store.Commit("raw", []byte("body"), time.Now().Add(time.Hour)); err != nil {
		t.Fatalf("Commit: %v", err)
	}
	store.mu.Lock()
	_, rawStored := store.entries["raw"]
	_, hashedStored := store.entries["h:raw"]
	store.mu.Unlock()
	if rawStored || !hashedStored {
		t.Fatalf("raw=%v hashed=%v, want only the transformed key", rawStored, hashedStored)
	}
	if _, found, _ := store.Find("raw"); !found {
		t.Fatal("Find must apply the same key transform")
	}
	if !store.Has("raw") {
		t.Fatal("Has must apply the same key transform")
	}
	if _, ok := store.Entry("raw"); !ok {
		t.Fatal("Entry must apply the same key transform")
	}
	if err := store.Delete("raw"); err != nil || store.Len() != 0 {
		t.Fatalf("Delete with key transform: err=%v len=%d", err, store.Len())
	}
}

func TestMemStoreConcurrentAccess(t *testing.T) {
	store := NewMemStore()
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 100; i++ {
			_ = store.Commit("tok", []byte("body"), time.Now().Add(time.Hour))
			_, _, _ = store.Find("tok")
			_ = store.Delete("tok")
			_ = store.Len()
		}
	}()
	for i := 0; i < 100; i++ {
		_, _, _ = store.Find("tok")
		_ = store.Has("tok")
		_, _ = store.Entry("tok")
	}
	<-done
}
