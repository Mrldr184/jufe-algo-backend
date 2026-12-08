package imagestore

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// WriteAtomic writes data to root/storedName via a sibling temp file:
// write -> fsync -> close -> rename. Readers therefore see either the old file
// or the complete new one, never a half-written image; a failed write leaves no
// target and no temp file behind.
//
// The parent directory is created with 0700 when missing. perm defaults to
// 0600 when zero. An existing target is replaced atomically (last rename wins);
// callers that need no-clobber semantics must use unique names, which RandomName
// already guarantees.
//
// The returned path is the SafePath result. Callers must not run this inside a
// DB transaction (03 §1.2).
func WriteAtomic(root, storedName string, data []byte, perm os.FileMode) (string, error) {
	if perm == 0 {
		perm = 0o600
	}
	fullPath, err := SafePath(root, storedName)
	if err != nil {
		return "", err
	}
	dir := filepath.Dir(fullPath)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("imagestore: create %q: %w", dir, err)
	}
	tmp, err := os.CreateTemp(dir, filepath.Base(fullPath)+".tmp-*")
	if err != nil {
		return "", fmt.Errorf("imagestore: create temp in %q: %w", dir, err)
	}
	tmpName := tmp.Name()
	defer func() {
		_ = tmp.Close()
		_ = os.Remove(tmpName) // no-op after a successful rename
	}()
	if _, err := tmp.Write(data); err != nil {
		return "", fmt.Errorf("imagestore: write temp %q: %w", tmpName, err)
	}
	if err := tmp.Sync(); err != nil {
		return "", fmt.Errorf("imagestore: sync temp %q: %w", tmpName, err)
	}
	if err := tmp.Chmod(perm); err != nil {
		return "", fmt.Errorf("imagestore: chmod temp %q: %w", tmpName, err)
	}
	if err := tmp.Close(); err != nil {
		return "", fmt.Errorf("imagestore: close temp %q: %w", tmpName, err)
	}
	if err := os.Rename(tmpName, fullPath); err != nil {
		return "", fmt.Errorf("imagestore: rename to %q: %w", storedName, err)
	}
	return fullPath, nil
}

// Remove deletes root/storedName. A missing file (or a missing root) is not an
// error: the account/article purgers must be idempotent (08 §2.18). An invalid
// stored name is still rejected, so a bad name can never reach outside root.
func Remove(root, storedName string) error {
	fullPath, err := SafePath(root, storedName)
	if err != nil {
		return err
	}
	if err := os.Remove(fullPath); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("imagestore: remove %q: %w", storedName, err)
	}
	return nil
}
