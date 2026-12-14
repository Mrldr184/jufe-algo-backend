package session_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"jufe-algo/internal/platform/session"
)

// fakeRow is a pgx.Row driven by a scan function.
type fakeRow struct {
	scan func(dest ...any) error
}

func (r fakeRow) Scan(dest ...any) error { return r.scan(dest...) }

// fakeQuerier records the SQL it received so tests can assert the contract.
type fakeQuerier struct {
	execSQL  []string
	execArgs [][]any
	execTag  pgconn.CommandTag
	execErr  error
	row      pgx.Row
}

func (f *fakeQuerier) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	f.execSQL = append(f.execSQL, sql)
	f.execArgs = append(f.execArgs, args)
	if f.execErr != nil {
		return pgconn.CommandTag{}, f.execErr
	}
	return f.execTag, nil
}

func (f *fakeQuerier) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	f.execSQL = append(f.execSQL, sql)
	f.execArgs = append(f.execArgs, args)
	return f.row
}

// TestTokenHashIsStableHex pins the platform.sessions primary key format (《数据长什么样》).
func TestTokenHashIsStableHex(t *testing.T) {
	first := session.TokenHash("abc")
	second := session.TokenHash("abc")
	if first != second {
		t.Fatalf("hash not deterministic: %q vs %q", first, second)
	}
	if first == session.TokenHash("abd") {
		t.Fatal("different tokens collided")
	}
	if len(first) != 64 {
		t.Fatalf("len = %d, want 64 hex chars", len(first))
	}
	if strings.ToLower(first) != first {
		t.Fatalf("hash must be lower-case hex: %q", first)
	}
}

// TestCommitUpsertsTokenHash verifies the store never persists the raw token.
func TestCommitUpsertsTokenHash(t *testing.T) {
	query := &fakeQuerier{execTag: pgconn.NewCommandTag("INSERT 0 1")}
	store := session.NewStore(query)
	if err := store.Commit("raw-token", []byte("data"), time.Now().Add(time.Hour)); err != nil {
		t.Fatalf("commit: %v", err)
	}
	if len(query.execSQL) != 1 {
		t.Fatalf("exec calls = %d", len(query.execSQL))
	}
	sql := strings.ToLower(query.execSQL[0])
	for _, want := range []string{"insert into platform.sessions", "on conflict (token_hash)", "expiry = excluded.expiry"} {
		if !strings.Contains(sql, want) {
			t.Fatalf("sql missing %q: %s", want, sql)
		}
	}
	if got := query.execArgs[0][0]; got != session.TokenHash("raw-token") {
		t.Fatalf("stored key = %v, want hash (raw token must never reach the DB)", got)
	}
}

// TestFindMissingSession reports absent sessions as (nil,false,nil) per scs.
func TestFindMissingSession(t *testing.T) {
	query := &fakeQuerier{row: fakeRow{scan: func(dest ...any) error { return pgx.ErrNoRows }}}
	store := session.NewStore(query)
	data, found, err := store.Find("nope")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if found {
		t.Fatal("found = true, want false")
	}
	if data != nil {
		t.Fatalf("data = %v, want nil", data)
	}
}

// TestFindReturnsData checks the happy path.
func TestFindReturnsData(t *testing.T) {
	payload := []byte("session-payload")
	query := &fakeQuerier{row: fakeRow{scan: func(dest ...any) error {
		*(dest[0].(*[]byte)) = payload
		return nil
	}}}
	store := session.NewStore(query)
	data, found, err := store.Find("token")
	if err != nil || !found {
		t.Fatalf("found=%v err=%v", found, err)
	}
	if string(data) != string(payload) {
		t.Fatalf("data = %q", data)
	}
}

// TestFindSurfacesDatabaseError proves infra failures are not silently swallowed.
func TestFindSurfacesDatabaseError(t *testing.T) {
	query := &fakeQuerier{row: fakeRow{scan: func(dest ...any) error { return errors.New("boom") }}}
	store := session.NewStore(query)
	if _, _, err := store.Find("token"); err == nil {
		t.Fatal("expected error")
	}
}

// TestDeleteIsIdempotentForMissingRows matches the scs Store contract.
func TestDeleteIsIdempotentForMissingRows(t *testing.T) {
	query := &fakeQuerier{execTag: pgconn.NewCommandTag("DELETE 0")}
	store := session.NewStore(query)
	if err := store.Delete("missing"); err != nil {
		t.Fatalf("delete missing: %v", err)
	}
	if !strings.Contains(strings.ToLower(query.execSQL[0]), "delete from platform.sessions where token_hash") {
		t.Fatalf("sql = %s", query.execSQL[0])
	}
}

// TestDeleteExpiredReportsRows covers the 每分钟清理 job.
func TestDeleteExpiredReportsRows(t *testing.T) {
	query := &fakeQuerier{execTag: pgconn.NewCommandTag("DELETE 7")}
	store := session.NewStore(query)
	deleted, err := store.DeleteExpired(context.Background())
	if err != nil {
		t.Fatalf("cleanup: %v", err)
	}
	if deleted != 7 {
		t.Fatalf("deleted = %d, want 7", deleted)
	}
	if !strings.Contains(strings.ToLower(query.execSQL[0]), "expiry < now()") {
		t.Fatalf("sql = %s", query.execSQL[0])
	}
}

// TestEqualToken covers constant-time comparison semantics.
func TestEqualToken(t *testing.T) {
	cases := []struct {
		name     string
		expected string
		actual   string
		want     bool
	}{
		{"match", "abc", "abc", true},
		{"mismatch", "abc", "abd", false},
		{"empty expected", "", "abc", false},
		{"empty actual", "abc", "", false},
		{"both empty", "", "", false},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			if got := session.EqualToken(testCase.expected, testCase.actual); got != testCase.want {
				t.Fatalf("got %v, want %v", got, testCase.want)
			}
		})
	}
}

// TestNewCSRFTokenLength pins the 32-byte / base64url shape.
func TestNewCSRFTokenLength(t *testing.T) {
	token, err := session.NewCSRFToken()
	if err != nil {
		t.Fatalf("generate: %v", err)
	}
	if len(token) != 43 {
		t.Fatalf("len = %d, want 43 (32B base64url)", len(token))
	}
	other, _ := session.NewCSRFToken()
	if token == other {
		t.Fatal("tokens must be unique")
	}
}
