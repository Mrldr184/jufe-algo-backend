package storage

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func newStore(t *testing.T) *Store {
	t.Helper()
	s, err := New(t.TempDir())
	if err != nil {
		t.Fatalf("New(): %v", err)
	}
	return s
}

func TestWriteReadDeleteRoundTrip(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := context.Background()
	n, err := s.Write(ctx, "2026/12/photo.txt", strings.NewReader("hello"))
	if err != nil {
		t.Fatalf("Write(): %v", err)
	}
	if n != 5 {
		t.Fatalf("written = %d, want 5", n)
	}
	got, err := s.Read(ctx, "2026/12/photo.txt")
	if err != nil {
		t.Fatalf("Read(): %v", err)
	}
	if string(got) != "hello" {
		t.Fatalf("content = %q", got)
	}
	if err := s.Delete(ctx, "2026/12/photo.txt"); err != nil {
		t.Fatalf("Delete(): %v", err)
	}
	if _, err := s.Read(ctx, "2026/12/photo.txt"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Read after delete err = %v, want ErrNotExist", err)
	}
	// Deleting again must be a no-op (idempotent purger, 08 §2.18).
	if err := s.Delete(ctx, "2026/12/photo.txt"); err != nil {
		t.Fatalf("second Delete(): %v", err)
	}
}

func TestPathTraversalRejected(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	tests := []string{
		"",
		".",
		"..",
		"../escape.txt",
		"a/../../escape.txt",
		`..\\escape.txt`, // backslash-separated parent must be rejected on Linux too
		"/etc/passwd",
		`\\\\server\\share\\x`, // UNC
		`C:\\Windows\\win.ini`, // Windows drive letter (must fail on every OS)
		"c:/Windows/win.ini",   // same, forward-slash spelling
		"C:",                   // bare drive prefix
	}
	for _, rel := range tests {
		rel := rel
		t.Run(rel, func(t *testing.T) {
			t.Parallel()
			if _, err := s.Path(rel); !errors.Is(err, ErrInvalidPath) {
				t.Fatalf("Path(%q) err = %v, want ErrInvalidPath", rel, err)
			}
			if _, err := s.Write(context.Background(), rel, strings.NewReader("x")); !errors.Is(err, ErrInvalidPath) {
				t.Fatalf("Write(%q) err = %v, want ErrInvalidPath", rel, err)
			}
			if _, err := s.Read(context.Background(), rel); !errors.Is(err, ErrInvalidPath) {
				t.Fatalf("Read(%q) err = %v, want ErrInvalidPath", rel, err)
			}
		})
	}
}

func TestSymlinkEscapeRejected(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	outside := t.TempDir()
	if err := os.MkdirAll(filepath.Join(s.Root(), "linkdir"), 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	linkPath := filepath.Join(s.Root(), "linkdir", "evil")
	if err := os.Symlink(outside, linkPath); err != nil {
		t.Skipf("symlink not supported on this host: %v", err)
	}
	if _, err := s.Path(filepath.Join("linkdir", "evil", "file.txt")); !errors.Is(err, ErrInvalidPath) {
		t.Fatalf("Path via symlink err = %v, want ErrInvalidPath", err)
	}
	if _, err := s.Write(context.Background(), filepath.Join("linkdir", "evil", "file.txt"), strings.NewReader("x")); !errors.Is(err, ErrInvalidPath) {
		t.Fatalf("Write via symlink err = %v, want ErrInvalidPath", err)
	}
}

func TestHalfWriteLeavesNoTargetFile(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	failing := io.MultiReader(strings.NewReader("partial"), io.MultiReader(errReader{}))
	if _, err := s.Write(context.Background(), "half.bin", failing); err == nil {
		t.Fatal("Write() = nil error, want stream failure")
	}
	if _, err := os.Stat(filepath.Join(s.Root(), "half.bin")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("target file exists after failed write: %v", err)
	}
	entries, err := os.ReadDir(s.Root())
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".upload-") {
			t.Fatalf("temp file %q leaked after failed write", e.Name())
		}
	}
}

func TestWriteOverwritesAtomically(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := context.Background()
	if _, err := s.Write(ctx, "k.txt", strings.NewReader("old")); err != nil {
		t.Fatalf("first write: %v", err)
	}
	if _, err := s.Write(ctx, "k.txt", strings.NewReader("new-value")); err != nil {
		t.Fatalf("second write: %v", err)
	}
	got, err := s.Read(ctx, "k.txt")
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if string(got) != "new-value" {
		t.Fatalf("content = %q, want new-value", got)
	}
}

func TestReadRejectsDirectory(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	if err := os.MkdirAll(filepath.Join(s.Root(), "sub"), 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if _, err := s.Read(context.Background(), "sub"); !errors.Is(err, ErrNotFile) {
		t.Fatalf("Read(dir) err = %v, want ErrNotFile", err)
	}
}

func TestCanceledContextAbortsWrite(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := s.Write(ctx, "x.txt", strings.NewReader("x")); !errors.Is(err, context.Canceled) {
		t.Fatalf("Write(canceled) err = %v, want context.Canceled", err)
	}
}

type errReader struct{}

func (errReader) Read([]byte) (int, error) { return 0, errors.New("stream broke") }
