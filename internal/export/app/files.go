package app

// EXP-owned filesystem access on top of platform/storage.
//
// Layout: EXPORT_DIR/<requester>/<job>/<display-name>. Storing one directory per
// job keeps cleanup exact, and the requester directory lets the account-deletion
// file purger remove everything after commit without touching the database
// (08 §2.18: 事务内零文件 IO).
//
// file_path in the database is the RELATIVE path; every open re-validates it
// through storage.Store.Path, which rejects absolute paths, ".." escapes and
// symlinked components (defence against a tampered row).

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/google/uuid"

	"jufe-algo/internal/platform/storage"
)

// Files is the EXP export store (EXPORT_DIR).
type Files struct {
	store *storage.Store
}

// FileStat is the metadata needed to serve one artifact.
type FileStat struct {
	Size    int64
	ModTime time.Time
}

// NewFiles opens (creating when needed) the export directory.
func NewFiles(dir string) (*Files, error) {
	store, err := storage.New(dir)
	if err != nil {
		return nil, fmt.Errorf("export: open export dir: %w", err)
	}
	return &Files{store: store}, nil
}

// Root returns the absolute export directory.
func (f *Files) Root() string { return f.store.Root() }

// Path resolves a relative path inside EXPORT_DIR.
func (f *Files) Path(rel string) (string, error) { return f.store.Path(rel) }

// Write streams r into rel atomically (0600 + fsync + rename).
func (f *Files) Write(ctx context.Context, rel string, r io.Reader) (int64, error) {
	return f.store.Write(ctx, rel, r)
}

// Delete removes rel; a missing file is not an error (idempotent cleanup).
func (f *Files) Delete(ctx context.Context, rel string) error {
	if rel == "" {
		return nil
	}
	return f.store.Delete(ctx, rel)
}

// Stat reports the size/modtime of rel, or an error wrapping os.ErrNotExist.
func (f *Files) Stat(rel string) (FileStat, error) {
	abs, err := f.store.Path(rel)
	if err != nil {
		return FileStat{}, err
	}
	info, err := os.Stat(abs)
	if err != nil {
		return FileStat{}, err
	}
	if !info.Mode().IsRegular() {
		return FileStat{}, fmt.Errorf("export: %q is not a regular file", rel)
	}
	return FileStat{Size: info.Size(), ModTime: info.ModTime()}, nil
}

// Exists reports whether rel is an existing regular file.
func (f *Files) Exists(rel string) bool {
	if rel == "" {
		return false
	}
	_, err := f.Stat(rel)
	return err == nil
}

// Open opens rel for reading (confined to EXPORT_DIR).
func (f *Files) Open(rel string) (*os.File, error) {
	abs, err := f.store.Path(rel)
	if err != nil {
		return nil, err
	}
	file, err := os.Open(abs) //nolint:gosec // path confined by Store.Path
	if err != nil {
		return nil, err
	}
	info, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return nil, err
	}
	if !info.Mode().IsRegular() {
		_ = file.Close()
		return nil, fmt.Errorf("export: %q is not a regular file", rel)
	}
	return file, nil
}

// DeleteUserDir removes every artifact of one requester (account deletion).
//
// Called after commit by IAM's FilePurger; userID is validated as a UUID so the
// removed path can only be "<EXPORT_DIR>/<uuid>".
func (f *Files) DeleteUserDir(ctx context.Context, userID string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if _, err := uuid.Parse(userID); err != nil {
		return fmt.Errorf("export: purge invalid user id %q: %w", userID, err)
	}
	abs, err := f.store.Path(userID)
	if err != nil {
		return err
	}
	if err := os.RemoveAll(abs); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("export: remove user export dir: %w", err)
	}
	return nil
}

// JobRelDir is the relative directory of one job's artifacts.
func JobRelDir(requester, jobID uuid.UUID) string {
	return filepath.ToSlash(filepath.Join(requester.String(), jobID.String()))
}

// DisplayName extracts the sanitized download filename from a stored path.
func DisplayName(rel string) string { return filepath.Base(filepath.FromSlash(rel)) }
