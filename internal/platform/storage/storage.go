// Package storage owns the filesystem seam described in 《代码怎么组织》:
//
//   - DATA_DIR is the root; CUL owns UPLOAD_DIR and EXP owns EXPORT_DIR.
//   - Writes are atomic (temp file + fsync + rename), so a failed upload never
//     leaves a half-written target file.
//   - Reads/deletes are confined to the root: absolute paths, ".." escapes and
//     symlinked components are rejected (path traversal defence).
//
// The package performs real file IO; callers must not invoke it inside a DB
// transaction (《代码怎么组织》: 事务内零文件 IO) — use db.AfterCommit for cleanup.
package storage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"jufe-algo/internal/platform/config"
)

// Sentinel errors callers can map to problem+json codes.
var (
	ErrInvalidPath = errors.New("storage: invalid path")
	ErrNotFile     = errors.New("storage: not a regular file")
)

// Store is a directory-confined file store. It is safe for concurrent use
// (all operations are plain filesystem calls on distinct temp names).
type Store struct {
	root string
}

// New opens (creating when needed) a store rooted at dir with 0700.
func New(dir string) (*Store, error) {
	if strings.TrimSpace(dir) == "" {
		return nil, fmt.Errorf("%w: empty root", ErrInvalidPath)
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, fmt.Errorf("storage: resolve root %q: %w", dir, err)
	}
	if err := os.MkdirAll(abs, 0o700); err != nil {
		return nil, fmt.Errorf("storage: create root %q: %w", abs, err)
	}
	return &Store{root: abs}, nil
}

// Root returns the absolute store root.
func (s *Store) Root() string { return s.root }

// Path resolves rel to an absolute path and verifies it stays inside the root.
// It does not require the target to exist, but it does resolve symlinks of the
// deepest existing ancestor to defeat symlink escapes.
func (s *Store) Path(rel string) (string, error) {
	clean, err := s.cleanRel(rel)
	if err != nil {
		return "", err
	}
	abs := filepath.Join(s.root, clean)
	if err := s.assertNoEscape(abs); err != nil {
		return "", err
	}
	return abs, nil
}

// Write streams r into rel atomically. It returns the number of bytes written.
// A failure mid-stream removes the temp file and leaves any existing target
// untouched.
func (s *Store) Write(ctx context.Context, rel string, r io.Reader) (int64, error) {
	if r == nil {
		return 0, fmt.Errorf("%w: nil reader", ErrInvalidPath)
	}
	abs, err := s.Path(rel)
	if err != nil {
		return 0, err
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if err := os.MkdirAll(filepath.Dir(abs), 0o700); err != nil {
		return 0, fmt.Errorf("storage: create parent: %w", err)
	}
	tmp, err := os.CreateTemp(filepath.Dir(abs), ".upload-*")
	if err != nil {
		return 0, fmt.Errorf("storage: create temp: %w", err)
	}
	tmpName := tmp.Name()
	defer func() {
		_ = tmp.Close()
		_ = os.Remove(tmpName) // no-op after a successful rename
	}()

	written, err := io.Copy(tmp, &ctxReader{ctx: ctx, r: r})
	if err != nil {
		return written, fmt.Errorf("storage: write %q: %w", rel, err)
	}
	if err := tmp.Sync(); err != nil {
		return written, fmt.Errorf("storage: sync %q: %w", rel, err)
	}
	if err := tmp.Close(); err != nil {
		return written, fmt.Errorf("storage: close %q: %w", rel, err)
	}
	if err := os.Chmod(tmpName, 0o600); err != nil {
		return written, fmt.Errorf("storage: chmod %q: %w", rel, err)
	}
	if err := os.Rename(tmpName, abs); err != nil {
		return written, fmt.Errorf("storage: rename %q: %w", rel, err)
	}
	return written, nil
}

// Read returns the whole file content of rel.
func (s *Store) Read(ctx context.Context, rel string) ([]byte, error) {
	abs, err := s.Path(rel)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	info, err := os.Lstat(abs)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: %q", ErrNotFile, rel)
	}
	return os.ReadFile(abs) //nolint:gosec // path already confined by Path()
}

// Delete removes rel. A missing file is not an error (Purger must be idempotent,
// 《用户与登录》).
func (s *Store) Delete(ctx context.Context, rel string) error {
	abs, err := s.Path(rel)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := os.Remove(abs); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("storage: delete %q: %w", rel, err)
	}
	return nil
}

// cleanRel normalizes rel and rejects absolute paths, empties and ".." escapes.
//
// Validation is deliberately platform-independent: Windows drive-letter paths
// (C:\x, c:/x) and backslash-separated ".." segments are rejected on every OS,
// not just on Windows. A service that only rejects what its current OS considers
// absolute would accept an escape-shaped path when later moved to another OS or
// fed untrusted input, so the rules here are defensive by design.
func (s *Store) cleanRel(rel string) (string, error) {
	trimmed := strings.TrimSpace(rel)
	if trimmed == "" || trimmed == "." {
		return "", fmt.Errorf("%w: empty path", ErrInvalidPath)
	}
	if isAbsoluteLike(trimmed) {
		return "", fmt.Errorf("%w: absolute path %q", ErrInvalidPath, rel)
	}
	if hasParentSegment(trimmed) {
		return "", fmt.Errorf("%w: path escapes root %q", ErrInvalidPath, rel)
	}
	return filepath.Clean(trimmed), nil
}

// isAbsoluteLike rejects POSIX absolute paths, UNC paths and Windows drive-letter
// paths, regardless of the host OS. Drive letters are rejected because the same
// input must stay invalid on Linux (where filepath.IsAbs("C:\\x") is false).
func isAbsoluteLike(p string) bool {
	// POSIX root and backslash-rooted (UNC) forms.
	if strings.HasPrefix(p, "/") || strings.HasPrefix(p, "\\") {
		return true
	}
	if filepath.IsAbs(p) {
		return true
	}
	return hasWindowsDrivePrefix(p)
}

// hasWindowsDrivePrefix reports whether p starts with a drive letter followed by
// a separator (or ends right after the colon): C:\x, c:/x, C:
func hasWindowsDrivePrefix(p string) bool {
	if len(p) < 2 || p[1] != ':' {
		return false
	}
	c := p[0]
	if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z') {
		return false
	}
	if len(p) == 2 {
		return true
	}
	return p[2] == '\\' || p[2] == '/'
}

// hasParentSegment reports whether any path segment is exactly "..", treating
// both '/' and '\\' as separators so "..\\x" is rejected on Linux too.
func hasParentSegment(p string) bool {
	for _, segment := range strings.FieldsFunc(p, func(r rune) bool { return r == '/' || r == '\\' }) {
		if segment == ".." {
			return true
		}
	}
	return false
}

// assertNoEscape verifies that abs stays under root after resolving the symlinks
// of its deepest existing ancestor (prevents symlink-based traversal).
func (s *Store) assertNoEscape(abs string) error {
	existing := abs
	for {
		if _, err := os.Lstat(existing); err == nil {
			break
		}
		parent := filepath.Dir(existing)
		if parent == existing {
			break
		}
		existing = parent
	}
	resolved, err := filepath.EvalSymlinks(existing)
	if err != nil {
		return fmt.Errorf("storage: resolve %q: %w", existing, err)
	}
	resolvedRoot, err := filepath.EvalSymlinks(s.root)
	if err != nil {
		resolvedRoot = s.root
	}
	if !isWithin(resolvedRoot, resolved) {
		return fmt.Errorf("%w: path escapes root via symlink", ErrInvalidPath)
	}
	return nil
}

// isWithin reports whether target is root or inside it (case-insensitive on Windows).
func isWithin(root, target string) bool {
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	return !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && rel != ".."
}

// ctxReader aborts long streams when the request context is cancelled.
type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (c *ctxReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}

// The two ownership-scoped stores from 《代码怎么组织》
//
// File ownership is explicit so domains cannot silently write to shared paths:
//   - UPLOAD_DIR belongs to CUL (culture images);
//   - EXPORT_DIR belongs to EXP (export archives).
//
// Both are derived from DATA_DIR by platform/config; composition root opens each
// store once and injects it into the owning domain only.

// OpenUpload opens the CUL-owned upload store (DATA_DIR/uploads by default).
func OpenUpload(cfg config.Config) (*Store, error) {
	store, err := New(cfg.UploadDir)
	if err != nil {
		return nil, fmt.Errorf("open upload store: %w", err)
	}
	return store, nil
}

// OpenExport opens the EXP-owned export store (DATA_DIR/exports by default).
func OpenExport(cfg config.Config) (*Store, error) {
	store, err := New(cfg.ExportDir)
	if err != nil {
		return nil, fmt.Errorf("open export store: %w", err)
	}
	return store, nil
}
