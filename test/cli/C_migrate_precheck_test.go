package cli_test

// Group C (PR tier) — migrate CLI must fail hard on a wrong/empty migration
// directory. This is the regression fence for the P1 defect fixed in task-20:
// before the fix, running migrate from a wrong cwd exited 0 while the database
// stayed empty, silently deferring the failure to serve time.
//
// Spec: task-20 acceptance a/b + 《数据长什么样》 (goose single directory) + 《本地跑起来》
// The assertions below are derived from the acceptance text, not from the code
// paths: exit code, absolute path, cwd, remedy hint, and the ordering guarantee
// that directory validation happens before config/DB (no DATABASE_URL error).

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"jufe-algo/test/testutil"
)

// containsPath reports whether out mentions p. The CLI renders paths with %q, which
// on Windows doubles every backslash (C:\\Users\\...), so the raw path is compared
// against its Go-quoted form as well. Both spellings still prove the absolute path and
// cwd reach the operator, which is what task-20 acceptance (a) requires.
func containsPath(out, p string) bool {
	if p == "" {
		return true
	}
	candidates := []string{p, strings.ReplaceAll(p, "\\", "\\\\"), filepath.ToSlash(p)}
	quoted := strconv.Quote(p)
	candidates = append(candidates, strings.Trim(quoted, "\""))
	for _, candidate := range candidates {
		if candidate != "" && strings.Contains(out, candidate) {
			return true
		}
	}
	return false
}

// requireDirFailure asserts the non-zero exit plus the four message elements that
// task-20 requires, and the ordering guarantee.
func requireDirFailure(t *testing.T, result testutil.RunResult, wantAbsDir, wantCwd string) {
	t.Helper()
	if result.ExitCode == 0 {
		t.Fatalf("exit code = 0, want non-zero: a missing/empty migrations dir must never report success\nstdout=%s\nstderr=%s",
			result.Stdout, result.Stderr)
	}
	combined := result.Combined()
	if !containsPath(combined, wantAbsDir) {
		t.Fatalf("stderr must contain the resolved absolute directory %q (task-20 a); got:\n%s", wantAbsDir, combined)
	}
	if !containsPath(combined, wantCwd) {
		t.Fatalf("stderr must contain the current working directory %q (task-20 a); got:\n%s", wantCwd, combined)
	}
	if !strings.Contains(combined, "run from the repository root") {
		t.Fatalf("stderr must contain the \"run from the repository root\" hint (task-20 a); got:\n%s", combined)
	}
	if !strings.Contains(combined, "-migrations") || !strings.Contains(combined, "MIGRATIONS_DIR") {
		t.Fatalf("stderr must offer both remedies -migrations / MIGRATIONS_DIR (task-20 a); got:\n%s", combined)
	}
	// Ordering guarantee: directory validation runs before config load, so the
	// missing DATABASE_URL must not surface and mask the real fault (task-20 §2).
	if strings.Contains(combined, "DATABASE_URL is required") {
		t.Fatalf("DATABASE_URL error must not mask the directory error — validation must run first (task-20 §2); got:\n%s", combined)
	}
}

// TestMigrateWrongCwdHardFails covers task-20 acceptance (a): a cwd with no
// migrations/ directory must exit non-zero. This is the original P1 regression.
func TestMigrateWrongCwdHardFails(t *testing.T) {
	bin := testutil.Binary(t)
	dir := t.TempDir()

	result := testutil.Run(t, bin, dir, nil, "migrate")

	wantAbs, err := filepath.Abs(filepath.Join(dir, "migrations"))
	if err != nil {
		t.Fatalf("abs: %v", err)
	}
	requireDirFailure(t, result, wantAbs, dir)
}

// TestMigrateFromRepoSubdirFails covers the project owner-confirmed stricter case (Q1):
// running from a subdirectory of the repository root must also fail, because the
// default "migrations" is resolved relative to cwd (migrations/migrations).
func TestMigrateFromRepoSubdirFails(t *testing.T) {
	bin := testutil.Binary(t)
	root := testutil.ModuleRoot(t)
	subdir := filepath.Join(root, "migrations")
	if stat, err := os.Stat(subdir); err != nil || !stat.IsDir() {
		t.Fatalf("precondition: %q must exist to exercise the subdirectory case: %v", subdir, err)
	}

	result := testutil.Run(t, bin, subdir, nil, "migrate")

	if result.ExitCode == 0 {
		t.Fatalf("exit code = 0 from the repository subdirectory %q: a wrong cwd must fail even inside the repo\nstdout=%s\nstderr=%s",
			subdir, result.Stdout, result.Stderr)
	}
	if !strings.Contains(result.Combined(), "run from the repository root") {
		t.Fatalf("stderr must explain how to fix the cwd; got:\n%s", result.Combined())
	}
}

// TestMigrateFromSiblingRepoFails covers the project owner-requested case: the sibling
// frontend repository is the most likely wrong cwd in practice.
func TestMigrateFromSiblingRepoFails(t *testing.T) {
	bin := testutil.Binary(t)
	root := testutil.ModuleRoot(t)
	sibling := filepath.Join(filepath.Dir(root), "juxfe-algo-frontend")
	if stat, err := os.Stat(sibling); err != nil || !stat.IsDir() {
		// No skip: assert the equivalent wrong-cwd property on a temp dir instead and
		// record why (a missing sibling checkout must not weaken the fence).
		t.Logf("sibling repository %q not present in this checkout; asserting on a temp dir instead", sibling)
		sibling = t.TempDir()
	}

	result := testutil.Run(t, bin, sibling, nil, "migrate")

	if result.ExitCode == 0 {
		t.Fatalf("exit code = 0 from cwd %q: a wrong cwd must fail\nstdout=%s\nstderr=%s", sibling, result.Stdout, result.Stderr)
	}
	requireDirFailure(t, result, "", sibling)
}

// TestMigrateNonexistentMigrationsDirFails covers task-20 acceptance (b): an env
// override that points at a nonexistent directory is a hard failure.
func TestMigrateNonexistentMigrationsDirFails(t *testing.T) {
	bin := testutil.Binary(t)
	root := testutil.ModuleRoot(t)
	missing := filepath.Join(t.TempDir(), "does-not-exist", "migrations")

	result := testutil.Run(t, bin, root, testutil.EnvWith("MIGRATIONS_DIR="+missing), "migrate")

	if result.ExitCode == 0 {
		t.Fatalf("exit code = 0 for a nonexistent MIGRATIONS_DIR: must fail (task-20 b)\nstdout=%s\nstderr=%s", result.Stdout, result.Stderr)
	}
	if !containsPath(result.Combined(), missing) {
		t.Fatalf("stderr must name the resolved directory %q; got:\n%s", missing, result.Combined())
	}
}

// TestMigratePathIsFileFails covers the boundary where the configured path exists but
// is a regular file, not a directory.
func TestMigratePathIsFileFails(t *testing.T) {
	bin := testutil.Binary(t)
	root := testutil.ModuleRoot(t)
	filePath := filepath.Join(t.TempDir(), "not-a-dir.sql")
	if err := os.WriteFile(filePath, []byte("-- not a directory\n"), 0o600); err != nil {
		t.Fatalf("write fixture: %v", err)
	}

	result := testutil.Run(t, bin, root, testutil.EnvWith("MIGRATIONS_DIR="+filePath), "migrate")

	if result.ExitCode == 0 {
		t.Fatalf("exit code = 0 when the migrations path is a file: must fail\nstdout=%s\nstderr=%s", result.Stdout, result.Stderr)
	}
}

// TestMigrateEmptyDirFails covers task-20's "directory exists but holds no *.sql":
// reporting success without applying anything is the defect being fenced.
func TestMigrateEmptyDirFails(t *testing.T) {
	bin := testutil.Binary(t)
	root := testutil.ModuleRoot(t)
	empty := t.TempDir()

	result := testutil.Run(t, bin, root, nil, "migrate", "-migrations", empty)

	if result.ExitCode == 0 {
		t.Fatalf("exit code = 0 for an empty migrations dir: must fail\nstdout=%s\nstderr=%s", result.Stdout, result.Stderr)
	}
	if !strings.Contains(result.Combined(), "no *.sql files") {
		t.Fatalf("stderr must explain that no *.sql files were found; got:\n%s", result.Combined())
	}
}

// TestMigrateDirWithOnlyNonSQLFails covers the boundary: a README alone still means
// "nothing to apply" and must fail.
func TestMigrateDirWithOnlyNonSQLFails(t *testing.T) {
	bin := testutil.Binary(t)
	root := testutil.ModuleRoot(t)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("# no migrations\n"), 0o600); err != nil {
		t.Fatalf("write fixture: %v", err)
	}

	result := testutil.Run(t, bin, root, nil, "migrate", "-migrations", dir)

	if result.ExitCode == 0 {
		t.Fatalf("exit code = 0 for a dir with only non-SQL files: must fail\nstdout=%s\nstderr=%s", result.Stdout, result.Stderr)
	}
	if !strings.Contains(result.Combined(), "no *.sql files") {
		t.Fatalf("stderr must explain that no *.sql files were found; got:\n%s", result.Combined())
	}
}

// TestMigrateUnknownFlagFails covers task-20's hardening: a typo must be an error,
// never a silent fallback to the default directory. Run from the repository root so
// the default directory WOULD succeed — proving the flag error wins.
func TestMigrateUnknownFlagFails(t *testing.T) {
	bin := testutil.Binary(t)
	root := testutil.ModuleRoot(t)

	result := testutil.Run(t, bin, root, nil, "migrate", "-bogus", "x")

	if result.ExitCode == 0 {
		t.Fatalf("exit code = 0 for an unknown flag from the repository root: must fail, not silently use the default dir\nstdout=%s\nstderr=%s", result.Stdout, result.Stderr)
	}
	combined := result.Combined()
	if !strings.Contains(combined, "flag provided but not defined") {
		t.Fatalf("stderr must report the unknown flag; got:\n%s", combined)
	}
	if !strings.Contains(combined, "-bogus") {
		t.Fatalf("stderr must name the offending flag -bogus; got:\n%s", combined)
	}
}

// TestMigrateUnexpectedArgsFails covers the boundary: stray positional arguments are
// rejected instead of being ignored.
func TestMigrateUnexpectedArgsFails(t *testing.T) {
	bin := testutil.Binary(t)
	root := testutil.ModuleRoot(t)

	result := testutil.Run(t, bin, root, nil, "migrate", "extra")

	if result.ExitCode == 0 {
		t.Fatalf("exit code = 0 with an unexpected positional argument: must fail\nstdout=%s\nstderr=%s", result.Stdout, result.Stderr)
	}
}

// TestUnknownSubcommandFails covers 《本地跑起来》: only serve/migrate/seed exist.
func TestUnknownSubcommandFails(t *testing.T) {
	bin := testutil.Binary(t)
	root := testutil.ModuleRoot(t)

	result := testutil.Run(t, bin, root, nil, "definitely-not-a-command")

	if result.ExitCode == 0 {
		t.Fatalf("exit code = 0 for an unknown subcommand: must fail\nstdout=%s\nstderr=%s", result.Stdout, result.Stderr)
	}
	if !strings.Contains(result.Combined(), "serve") || !strings.Contains(result.Combined(), "migrate") {
		t.Fatalf("stderr should list the supported subcommands; got:\n%s", result.Combined())
	}
}
