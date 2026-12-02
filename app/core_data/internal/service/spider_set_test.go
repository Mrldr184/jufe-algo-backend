package service

import (
	stderrors "errors"
	"fmt"
	"strings"
	"testing"
)

type fakeSQLStateError struct {
	code string
}

func (e fakeSQLStateError) Error() string    { return "pg error " + e.code }
func (e fakeSQLStateError) SQLState() string { return e.code }

func TestIsDuplicateBindingError(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{name: "nil", err: nil, want: false},
		{name: "pgx sqlstate 23505", err: fakeSQLStateError{code: "23505"}, want: true},
		{name: "foreign key 23503", err: fakeSQLStateError{code: "23503"}, want: false},
		{name: "wrapped 23505", err: fmt.Errorf("insert platform: %w", fakeSQLStateError{code: "23505"}), want: true},
		{name: "constraint name fallback", err: stderrors.New(`ERROR: duplicate key value violates unique constraint "uq_platforms_platform_username"`), want: true},
		{name: "plain error", err: stderrors.New("connection refused"), want: false},
	}
	for _, tt := range cases {
		if got := isDuplicateBindingError(tt.err); got != tt.want {
			t.Fatalf("%s: isDuplicateBindingError(%v) = %v, want %v", tt.name, tt.err, got, tt.want)
		}
	}
}

func TestBindingUsernameChanged(t *testing.T) {
	cases := []struct {
		previous string
		next     string
		want     bool
	}{
		{previous: "tourist", next: "tourist", want: false},
		{previous: "Tourist", next: "tourist", want: false},
		{previous: " tourist ", next: "tourist", want: false},
		{previous: "tourist", next: "newtourist", want: true},
		{previous: "", next: "tourist", want: true},
	}
	for _, tt := range cases {
		if got := bindingUsernameChanged(tt.previous, tt.next); got != tt.want {
			t.Fatalf("bindingUsernameChanged(%q,%q) = %v, want %v", tt.previous, tt.next, got, tt.want)
		}
	}
}

// TestPlatformBindingUpsertSQLIsAtomic 锁死"单事务原子 Upsert"的实现口径，
// 防止以后又退回"事务外先 Delete 再 Save"或丢掉换绑版本号/待同步标记。
func TestPlatformBindingUpsertSQLIsAtomic(t *testing.T) {
	sql := strings.ToUpper(platformBindingUpsertSQL)
	if strings.Contains(sql, "DELETE") {
		t.Fatal("platformBindingUpsertSQL 不允许包含 DELETE：绑定更新必须是原子 Upsert")
	}
	for _, want := range []string{
		"INSERT INTO PLATFORMS",
		"ON CONFLICT (USER_ID, PLATFORM) DO UPDATE",
		"LOWER(PLATFORMS.USERNAME) = LOWER(EXCLUDED.USERNAME)",
		"BINDING_VERSION + 1",
		"PENDING_FULL_SYNC",
	} {
		if !strings.Contains(sql, want) {
			t.Fatalf("platformBindingUpsertSQL 缺少 %q", want)
		}
	}
}

func TestPlatformSyncStatusResetSQL(t *testing.T) {
	sql := strings.ToUpper(platformSyncStatusResetSQL)
	for _, want := range []string{
		"INSERT INTO SPIDER_SYNC_STATUSES",
		"ON CONFLICT (USER_ID, PLATFORM) DO UPDATE",
		"STATUS = 'NEVER'",
		"LAST_SUCCESS_AT = NULL",
		"CONSECUTIVE_FAILURE = 0",
	} {
		if !strings.Contains(sql, want) {
			t.Fatalf("platformSyncStatusResetSQL 缺少 %q", want)
		}
	}
}
