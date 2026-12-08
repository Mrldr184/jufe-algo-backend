package testutil

// Schema bootstrap for the assembled stacks.
//
// Why not the built binary: NewOrgStack must stay usable while cmd/server is being
// edited by another workstream (and a syntax error there would otherwise mask an
// ORG test result). The baseline migration is plain SQL apart from the goose marker,
// so it is applied directly through pgx.

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// ApplyMigrations executes migrations/00001_init.sql against dsn.
func ApplyMigrations(t *testing.T, dsn string) {
	t.Helper()
	root := ModuleRoot(t)
	raw, err := os.ReadFile(filepath.Join(root, "migrations", "00001_init.sql"))
	if err != nil {
		t.Fatalf("read baseline migration: %v", err)
	}
	// Strip goose control comments; the remaining statements are plain SQL.
	var sb strings.Builder
	for _, line := range strings.Split(string(raw), "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "-- +goose") || strings.HasPrefix(trimmed, "--+goose") {
			continue
		}
		sb.WriteString(line)
		sb.WriteString("\n")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("connect %s: %v", dsn, err)
	}
	defer conn.Close(ctx)
	// Simple protocol (no args) allows the multi-statement script in one round trip.
	if _, err := conn.Exec(ctx, sb.String()); err != nil {
		t.Fatalf("apply baseline migration: %v", err)
	}
}
