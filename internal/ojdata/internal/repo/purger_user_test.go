package repo_test

import (
	"context"
	"strings"
	"testing"

	"jufe-algo/internal/ojdata/internal/repo"
)

// A malformed id must fail before any statement runs; the zero Repo proves no DB
// access happens on that path.
func TestDeleteUserDataRejectsMalformedUserID(t *testing.T) {
	var store repo.Repo
	err := store.DeleteUserData(context.Background(), "not-a-uuid")
	if err == nil || !strings.Contains(err.Error(), "purge user id") {
		t.Fatalf("malformed user id: err=%v", err)
	}
}
