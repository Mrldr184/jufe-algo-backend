package storage

import (
	"os"
	"path/filepath"
	"testing"

	"jufe-algo/internal/platform/config"
)

func TestOpenUploadAndExportUseConfiguredDirs(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	cfg := config.Config{
		DataDir:   root,
		UploadDir: filepath.Join(root, "uploads"),
		ExportDir: filepath.Join(root, "exports"),
	}
	up, err := OpenUpload(cfg)
	if err != nil {
		t.Fatalf("OpenUpload: %v", err)
	}
	exp, err := OpenExport(cfg)
	if err != nil {
		t.Fatalf("OpenExport: %v", err)
	}
	if up.Root() != cfg.UploadDir || exp.Root() != cfg.ExportDir {
		t.Fatalf("roots = %q / %q", up.Root(), exp.Root())
	}
	for _, dir := range []string{cfg.UploadDir, cfg.ExportDir} {
		info, err := os.Stat(dir)
		if err != nil || !info.IsDir() {
			t.Fatalf("dir %q not created: %v", dir, err)
		}
	}
}

func TestOpenUploadRejectsEmptyDir(t *testing.T) {
	t.Parallel()
	if _, err := OpenUpload(config.Config{}); err == nil {
		t.Fatal("OpenUpload(empty) = nil error, want error")
	}
	if _, err := OpenExport(config.Config{}); err == nil {
		t.Fatal("OpenExport(empty) = nil error, want error")
	}
}
