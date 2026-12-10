package testutil

// Schema bootstrap for the assembled stacks.
//
// Why not the built binary: NewOrgStack must stay usable while cmd/server is being
// edited by another workstream (and a syntax error there would otherwise mask an
// ORG test result). The migration files are plain SQL apart from the goose
// markers, so they are applied directly through pgx in filename order.

import (
	"context"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// ApplyMigrations executes every migrations/*.sql file against dsn in filename
// order, stripping the goose control comments (the remaining statements are
// plain SQL).
func ApplyMigrations(t *testing.T, dsn string) {
	t.Helper()
	root := ModuleRoot(t)
	paths, err := filepath.Glob(filepath.Join(root, "migrations", "*.sql"))
	if err != nil {
		t.Fatalf("find migrations: %v", err)
	}
	if len(paths) == 0 {
		t.Fatalf("no migrations found under %s", filepath.Join(root, "migrations"))
	}
	sort.Strings(paths)

	var sb strings.Builder
	for _, path := range paths {
		raw, readErr := os.ReadFile(path)
		if readErr != nil {
			t.Fatalf("read migration %s: %v", path, readErr)
		}
		for _, line := range strings.Split(string(raw), "\n") {
			trimmed := strings.TrimSpace(line)
			if strings.HasPrefix(trimmed, "-- +goose") || strings.HasPrefix(trimmed, "--+goose") {
				continue
			}
			sb.WriteString(line)
			sb.WriteString("\n")
		}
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
		t.Fatalf("apply migrations: %v", err)
	}
}
