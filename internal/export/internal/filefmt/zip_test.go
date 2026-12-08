package filefmt

import (
	"archive/zip"
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeString(body string) func(io.Writer) error {
	return func(w io.Writer) error {
		_, err := io.WriteString(w, body)
		return err
	}
}

func readZipNames(t *testing.T, path string) []string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read zip: %v", err)
	}
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatalf("open zip: %v", err)
	}
	names := make([]string, 0, len(zr.File))
	for _, f := range zr.File {
		names = append(names, f.Name)
	}
	return names
}

func readZipFile(t *testing.T, path, name string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read zip: %v", err)
	}
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatalf("open zip: %v", err)
	}
	for _, f := range zr.File {
		if f.Name != name {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			t.Fatalf("open entry %q: %v", name, err)
		}
		defer rc.Close()
		body, err := io.ReadAll(rc)
		if err != nil {
			t.Fatalf("read entry %q: %v", name, err)
		}
		return string(body)
	}
	t.Fatalf("entry %q not found", name)
	return ""
}

func TestWriteZipAtomic(t *testing.T) {
	dir := t.TempDir()
	zipName := ZipName("计算机2301班", time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC))
	entries := []ZipEntry{
		{Name: "2023000001-张三.csv", Write: writeString("a,b\n")},
		{Name: "2023000001-张三.csv", Write: writeString("second\n")},
		{Name: "b.txt", Write: writeString("plain")},
	}
	path, size, err := WriteZipAtomic(dir, zipName, entries, 0o600)
	if err != nil {
		t.Fatalf("WriteZipAtomic: %v", err)
	}
	wantPath := filepath.Join(dir, zipName)
	if path != wantPath {
		t.Fatalf("path = %q, want %q", path, wantPath)
	}
	if size <= 0 {
		t.Fatalf("size = %d, want > 0", size)
	}
	if info, err := os.Stat(path); err != nil {
		t.Fatalf("stat target: %v", err)
	} else if info.Size() != size {
		t.Fatalf("size = %d, stat size = %d", size, info.Size())
	}
	names := readZipNames(t, path)
	wantNames := []string{"2023000001-张三.csv", "2023000001-张三-2.csv", "b.txt"}
	if len(names) != len(wantNames) {
		t.Fatalf("entry count = %d, want %d (%v)", len(names), len(wantNames), names)
	}
	for i := range wantNames {
		if names[i] != wantNames[i] {
			t.Fatalf("entry[%d] = %q, want %q (all: %v)", i, names[i], wantNames[i], names)
		}
	}
	if got := readZipFile(t, path, "2023000001-张三.csv"); got != "a,b\n" {
		t.Fatalf("first entry body = %q", got)
	}
	dirEntries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read dir: %v", err)
	}
	if len(dirEntries) != 1 {
		t.Fatalf("dir should contain only the zip, got %d entries", len(dirEntries))
	}
	if strings.Contains(dirEntries[0].Name(), ".tmp-") {
		t.Fatalf("temporary file left behind: %q", dirEntries[0].Name())
	}
}

func TestWriteZipAtomicReplacesExisting(t *testing.T) {
	dir := t.TempDir()
	first, _, err := WriteZipAtomic(dir, "record.zip", []ZipEntry{{Name: "x.csv", Write: writeString("old")}}, 0o600)
	if err != nil {
		t.Fatalf("first write: %v", err)
	}
	second, _, err := WriteZipAtomic(dir, "record.zip", []ZipEntry{{Name: "x.csv", Write: writeString("new")}}, 0o600)
	if err != nil {
		t.Fatalf("second write: %v", err)
	}
	if first != second {
		t.Fatalf("path changed: %q != %q", first, second)
	}
	if got := readZipFile(t, second, "x.csv"); got != "new" {
		t.Fatalf("overwritten entry body = %q, want new", got)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read dir: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("dir should contain only the zip, got %d entries", len(entries))
	}
}

func TestWriteZipAtomicRemovesTempOnEntryError(t *testing.T) {
	dir := t.TempDir()
	boom := errors.New("boom")
	_, _, err := WriteZipAtomic(dir, "x.zip", []ZipEntry{
		{Name: "a.csv", Write: func(io.Writer) error { return boom }},
	}, 0o600)
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v, want %v", err, boom)
	}
	entries, readErr := os.ReadDir(dir)
	if readErr != nil {
		t.Fatalf("read dir: %v", readErr)
	}
	if len(entries) != 0 {
		t.Fatalf("temporary file left behind: %v", entries)
	}
}

func TestWriteZipAtomicEmptyEntries(t *testing.T) {
	path, size, err := WriteZipAtomic(t.TempDir(), "empty.zip", nil, 0o600)
	if err != nil {
		t.Fatalf("WriteZipAtomic: %v", err)
	}
	if size <= 0 {
		t.Fatalf("empty zip size = %d", size)
	}
	if names := readZipNames(t, path); len(names) != 0 {
		t.Fatalf("empty zip has entries: %v", names)
	}
}

func TestWriteZipAtomicStripsEntryDirectories(t *testing.T) {
	dir := t.TempDir()
	path, _, err := WriteZipAtomic(dir, "x.zip", []ZipEntry{
		{Name: "../../evil.csv", Write: writeString("x")},
		{Name: "sub/dir/b.csv", Write: writeString("y")},
	}, 0o600)
	if err != nil {
		t.Fatalf("WriteZipAtomic: %v", err)
	}
	names := readZipNames(t, path)
	want := []string{"evil.csv", "b.csv"}
	for i := range want {
		if names[i] != want[i] {
			t.Fatalf("entry names = %v, want %v", names, want)
		}
	}
}

func TestWriteZipAtomicSuppliesBaseNameForEmptyZipName(t *testing.T) {
	dir := t.TempDir()
	path, _, err := WriteZipAtomic(dir, "", []ZipEntry{{Name: "a.csv", Write: writeString("x")}}, 0o600)
	if err != nil {
		t.Fatalf("WriteZipAtomic: %v", err)
	}
	if filepath.Base(path) != "export.zip" {
		t.Fatalf("base name = %q, want export.zip", filepath.Base(path))
	}
}
