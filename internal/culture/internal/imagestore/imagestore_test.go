package imagestore_test

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"jufe-algo/internal/culture/internal/imagestore"
)

// Magic-byte fixtures. Bytes after the signature are arbitrary because Sniff
// only reads the header, exactly like the real upload path.
var (
	jpegData = []byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10, 'J', 'F', 'I', 'F', 0x00, 0x01}
	pngSig   = []byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A}
	pngData  = append(append([]byte{}, pngSig...), []byte("payload")...)
	webpData = []byte{'R', 'I', 'F', 'F', 0x24, 0x00, 0x00, 0x00, 'W', 'E', 'B', 'P', 'V', 'P', '8', ' '}
)

func TestSniff(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		in      []byte
		want    imagestore.Kind
		wantErr error
	}{
		{name: "jpeg", in: jpegData, want: imagestore.KindJPEG},
		{name: "png", in: pngData, want: imagestore.KindPNG},
		{name: "webp", in: webpData, want: imagestore.KindWebP},
		{name: "text pretending to be png", in: []byte("this is not a png"), wantErr: imagestore.ErrUnsupported},
		{name: "gif", in: []byte("GIF89a-not-allowed"), wantErr: imagestore.ErrUnsupported},
		{name: "empty", in: nil, wantErr: imagestore.ErrUnsupported},
		{name: "truncated jpeg two bytes", in: jpegData[:2], wantErr: imagestore.ErrUnsupported},
		{name: "truncated png four bytes", in: pngSig[:4], wantErr: imagestore.ErrUnsupported},
		{name: "truncated png seven bytes", in: pngSig[:7], wantErr: imagestore.ErrUnsupported},
		{name: "riff wave is not webp", in: []byte{'R', 'I', 'F', 'F', 0x24, 0x00, 0x00, 0x00, 'W', 'A', 'V', 'E'}, wantErr: imagestore.ErrUnsupported},
		{name: "riff header only", in: []byte("RIFF"), wantErr: imagestore.ErrUnsupported},
		{name: "png signature not at offset zero", in: append([]byte("x"), pngSig...), wantErr: imagestore.ErrUnsupported},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			kind, mime, ext, err := imagestore.Sniff(tt.in)
			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("Sniff() err = %v, want %v", err, tt.wantErr)
				}
				if kind != "" || mime != "" || ext != "" {
					t.Fatalf("Sniff() on error = (%q,%q,%q), want zero values", kind, mime, ext)
				}
				return
			}
			if err != nil {
				t.Fatalf("Sniff() unexpected err = %v", err)
			}
			if kind != tt.want {
				t.Fatalf("Sniff() kind = %q, want %q", kind, tt.want)
			}
			if mime != kind.MIME() || ext != kind.Ext() {
				t.Fatalf("Sniff() = (%q,%q), want (%q,%q)", mime, ext, kind.MIME(), kind.Ext())
			}
		})
	}
}

func TestKindAccessors(t *testing.T) {
	t.Parallel()
	cases := []struct {
		kind     imagestore.Kind
		wantMIME string
		wantExt  string
	}{
		{imagestore.KindJPEG, "image/jpeg", "jpg"},
		{imagestore.KindPNG, "image/png", "png"},
		{imagestore.KindWebP, "image/webp", "webp"},
		{imagestore.Kind("bmp"), "", ""},
	}
	for _, tc := range cases {
		if got := tc.kind.MIME(); got != tc.wantMIME {
			t.Errorf("%q.MIME() = %q, want %q", tc.kind, got, tc.wantMIME)
		}
		if got := tc.kind.Ext(); got != tc.wantExt {
			t.Errorf("%q.Ext() = %q, want %q", tc.kind, got, tc.wantExt)
		}
	}
}

type failingReader struct{}

func (failingReader) Read([]byte) (int, error) { return 0, errBoom }

var errBoom = errors.New("boom")

func TestReadUpload(t *testing.T) {
	t.Parallel()
	exactLimit := make([]byte, imagestore.MaxBytes)
	copy(exactLimit, pngSig)
	overLimit := make([]byte, imagestore.MaxBytes+1)
	copy(overLimit, pngSig)

	tests := []struct {
		name     string
		reader   io.Reader
		declared string
		wantErr  error
		wantLen  int
		wantKind imagestore.Kind
		wantMIME string
	}{
		{name: "exactly at the limit passes", reader: bytes.NewReader(exactLimit), declared: "image/png", wantLen: imagestore.MaxBytes, wantKind: imagestore.KindPNG, wantMIME: "image/png"},
		{name: "one byte over the limit", reader: bytes.NewReader(overLimit), declared: "image/png", wantErr: imagestore.ErrTooLarge},
		{name: "gif declared as gif", reader: strings.NewReader("GIF89a-not-allowed"), declared: "image/gif", wantErr: imagestore.ErrUnsupported},
		{name: "png declared as jpeg", reader: bytes.NewReader(pngData), declared: "image/jpeg", wantErr: imagestore.ErrMismatch},
		{name: "empty declaration trusts bytes", reader: bytes.NewReader(jpegData), wantLen: len(jpegData), wantKind: imagestore.KindJPEG, wantMIME: "image/jpeg"},
		{name: "declaration with parameters and case", reader: bytes.NewReader(pngData), declared: " IMAGE/PNG; charset=binary ", wantLen: len(pngData), wantKind: imagestore.KindPNG, wantMIME: "image/png"},
		{name: "unsupported declaration with valid content", reader: bytes.NewReader(pngData), declared: "image/gif", wantErr: imagestore.ErrUnsupported},
		{name: "whitespace declaration trusts bytes", reader: bytes.NewReader(webpData), declared: "   ", wantLen: len(webpData), wantKind: imagestore.KindWebP, wantMIME: "image/webp"},
		{name: "truncated png header", reader: bytes.NewReader(pngSig[:6]), declared: "image/png", wantErr: imagestore.ErrUnsupported},
		{name: "nil reader", reader: nil, wantErr: imagestore.ErrRead},
		{name: "reader error is wrapped", reader: failingReader{}, declared: "image/png", wantErr: imagestore.ErrRead},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			data, kind, mime, err := imagestore.ReadUpload(tt.reader, tt.declared)
			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("ReadUpload() err = %v, want %v", err, tt.wantErr)
				}
				if data != nil || kind != "" || mime != "" {
					t.Fatalf("ReadUpload() on error = (%d bytes,%q,%q), want zero values", len(data), kind, mime)
				}
				return
			}
			if err != nil {
				t.Fatalf("ReadUpload() unexpected err = %v", err)
			}
			if len(data) != tt.wantLen {
				t.Fatalf("ReadUpload() len = %d, want %d", len(data), tt.wantLen)
			}
			if kind != tt.wantKind || mime != tt.wantMIME {
				t.Fatalf("ReadUpload() = (%q,%q), want (%q,%q)", kind, mime, tt.wantKind, tt.wantMIME)
			}
		})
	}
}

func TestReadUploadPreservesUnderlyingReadError(t *testing.T) {
	t.Parallel()
	_, _, _, err := imagestore.ReadUpload(failingReader{}, "")
	if !errors.Is(err, imagestore.ErrRead) || !errors.Is(err, errBoom) {
		t.Fatalf("ReadUpload() err = %v, want chain containing ErrRead and errBoom", err)
	}
}

func TestRandomNameUnique(t *testing.T) {
	t.Parallel()
	const draws = 100
	seen := make(map[string]struct{}, draws)
	for i := 0; i < draws; i++ {
		name, err := imagestore.RandomName("png")
		if err != nil {
			t.Fatalf("RandomName() err = %v", err)
		}
		if !strings.HasSuffix(name, ".png") {
			t.Fatalf("RandomName() = %q, want .png suffix", name)
		}
		hexPart := strings.TrimSuffix(name, ".png")
		if len(hexPart) != 32 {
			t.Fatalf("RandomName() hex length = %d, want 32 (%q)", len(hexPart), name)
		}
		for _, c := range hexPart {
			if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
				t.Fatalf("RandomName() = %q, want lowercase hex only", name)
			}
		}
		if _, dup := seen[name]; dup {
			t.Fatalf("RandomName() returned duplicate %q in %d draws", name, draws)
		}
		seen[name] = struct{}{}
	}
}

func TestRandomNameExtensionRules(t *testing.T) {
	t.Parallel()
	valid := map[string]string{
		"jpg":   ".jpg",
		"JPG":   ".jpg",
		".jpeg": ".jpeg",
		" PNG ": ".png",
		"webp":  ".webp",
	}
	for in, wantSuffix := range valid {
		name, err := imagestore.RandomName(in)
		if err != nil {
			t.Fatalf("RandomName(%q) err = %v", in, err)
		}
		if !strings.HasSuffix(name, wantSuffix) {
			t.Fatalf("RandomName(%q) = %q, want suffix %q", in, name, wantSuffix)
		}
	}
	nul := string(rune(0))
	for _, in := range []string{"", "gif", "bmp", "png.exe", "../png", "png/../x", "jpeg;png", nul} {
		if _, err := imagestore.RandomName(in); !errors.Is(err, imagestore.ErrUnsupported) {
			t.Fatalf("RandomName(%q) err = %v, want ErrUnsupported", in, err)
		}
	}
}

func TestSafePathAcceptsPortableNames(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	rootAbs, err := filepath.Abs(root)
	if err != nil {
		t.Fatalf("Abs: %v", err)
	}
	for _, name := range []string{"a1b2.jpg", "图片.webp", ".hidden", "a b.png", "..."} {
		full, err := imagestore.SafePath(root, name)
		if err != nil {
			t.Fatalf("SafePath(%q) err = %v", name, err)
		}
		want := filepath.Join(rootAbs, name)
		if full != want {
			t.Fatalf("SafePath(%q) = %q, want %q", name, full, want)
		}
		if !strings.HasPrefix(full, rootAbs+string(filepath.Separator)) {
			t.Fatalf("SafePath(%q) = %q, not under %q", name, full, rootAbs)
		}
	}
}

func TestSafePathRejectsTraversalAndBadShapes(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	bs := string(rune(92))
	nul := string(rune(0))
	invalid := []string{
		"",
		"   ",
		".",
		"..",
		"../x",
		".." + bs + "x",
		"C:" + bs + "x",
		"C:",
		"c:/x",
		"/etc/passwd",
		bs + bs + "server" + bs + "share" + bs + "x",
		"a/b",
		"a" + bs + "b",
		"a" + nul + "b",
		"a*b.png",
		"a:b.png",
		"a?b",
		"a<b",
		"a|b",
		"a" + string(rune(34)) + "b",
	}
	for _, name := range invalid {
		if _, err := imagestore.SafePath(root, name); !errors.Is(err, imagestore.ErrInvalidPath) {
			t.Fatalf("SafePath(%q) err = %v, want ErrInvalidPath", name, err)
		}
	}
	for _, badRoot := range []string{"", "   "} {
		if _, err := imagestore.SafePath(badRoot, "x.png"); !errors.Is(err, imagestore.ErrInvalidPath) {
			t.Fatalf("SafePath(root=%q) err = %v, want ErrInvalidPath", badRoot, err)
		}
	}
}

func TestSafePathDoesNotCreateRoot(t *testing.T) {
	t.Parallel()
	root := filepath.Join(t.TempDir(), "absent")
	if _, err := imagestore.SafePath(root, "x.png"); err != nil {
		t.Fatalf("SafePath() err = %v", err)
	}
	if _, err := os.Stat(root); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("SafePath created the root: stat err = %v", err)
	}
}

func TestWriteAtomicWritesReadableFileWithoutTempResidue(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	full, err := imagestore.WriteAtomic(root, "photo.png", pngData, 0)
	if err != nil {
		t.Fatalf("WriteAtomic() err = %v", err)
	}
	wantPath := filepath.Join(mustAbs(t, root), "photo.png")
	if full != wantPath {
		t.Fatalf("WriteAtomic() path = %q, want %q", full, wantPath)
	}
	got, err := os.ReadFile(full)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if !bytes.Equal(got, pngData) {
		t.Fatalf("content = %q, want %q", got, pngData)
	}
	entries := readDir(t, root)
	if len(entries) != 1 || entries[0].Name() != "photo.png" {
		t.Fatalf("root entries = %v, want exactly photo.png", entryNames(entries))
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(full)
		if err != nil {
			t.Fatalf("Stat: %v", err)
		}
		if perm := info.Mode().Perm(); perm != 0o600 {
			t.Fatalf("perm = %o, want 600", perm)
		}
	} else {
		t.Log("0600 mode assertion skipped on Windows: os.Chmod only toggles the read-only bit")
	}
}

func TestWriteAtomicCustomPerm(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX permission bits are not observable on Windows")
	}
	root := t.TempDir()
	full, err := imagestore.WriteAtomic(root, "photo.jpg", jpegData, 0o640)
	if err != nil {
		t.Fatalf("WriteAtomic() err = %v", err)
	}
	info, err := os.Stat(full)
	if err != nil {
		t.Fatalf("Stat: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o640 {
		t.Fatalf("perm = %o, want 640", perm)
	}
}

func TestWriteAtomicOverwritesAtomically(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	if _, err := imagestore.WriteAtomic(root, "same.png", []byte("first"), 0); err != nil {
		t.Fatalf("first WriteAtomic() err = %v", err)
	}
	if _, err := imagestore.WriteAtomic(root, "same.png", pngData, 0); err != nil {
		t.Fatalf("second WriteAtomic() err = %v", err)
	}
	got, err := os.ReadFile(filepath.Join(root, "same.png"))
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if !bytes.Equal(got, pngData) {
		t.Fatalf("content = %q, want the second payload", got)
	}
	if entries := readDir(t, root); len(entries) != 1 {
		t.Fatalf("root entries = %v, want exactly one file", entryNames(entries))
	}
}

func TestWriteAtomicCreatesNestedRoot(t *testing.T) {
	t.Parallel()
	root := filepath.Join(t.TempDir(), "deep", "uploads")
	full, err := imagestore.WriteAtomic(root, "x.jpg", jpegData, 0)
	if err != nil {
		t.Fatalf("WriteAtomic() err = %v", err)
	}
	if _, err := os.Stat(full); err != nil {
		t.Fatalf("Stat: %v", err)
	}
	info, err := os.Stat(root)
	if err != nil || !info.IsDir() {
		t.Fatalf("root dir missing: %v", err)
	}
	if runtime.GOOS != "windows" {
		if perm := info.Mode().Perm(); perm != 0o700 {
			t.Fatalf("root perm = %o, want 700", perm)
		}
	}
}

func TestWriteAtomicRejectsTraversal(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	root := filepath.Join(base, "uploads")
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	bs := string(rune(92))
	for _, name := range []string{"../escape.png", ".." + bs + "escape.png", "a/b.png", "C:" + bs + "x.png", ""} {
		if _, err := imagestore.WriteAtomic(root, name, pngData, 0); !errors.Is(err, imagestore.ErrInvalidPath) {
			t.Fatalf("WriteAtomic(%q) err = %v, want ErrInvalidPath", name, err)
		}
	}
	if _, err := os.Stat(filepath.Join(base, "escape.png")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("traversal wrote outside root: stat err = %v", err)
	}
	if entries := readDir(t, root); len(entries) != 0 {
		t.Fatalf("root entries = %v, want none", entryNames(entries))
	}
}

func TestWriteAtomicConcurrentDistinctNames(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	const workers, writesPerWorker = 22, 5
	var wg sync.WaitGroup
	errs := make(chan error, workers*writesPerWorker)
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for i := 0; i < writesPerWorker; i++ {
				name := fmt.Sprintf("%02d-%02d.png", worker, i)
				data := []byte(fmt.Sprintf("payload-%02d-%02d", worker, i))
				if _, err := imagestore.WriteAtomic(root, name, data, 0); err != nil {
					errs <- err
				}
			}
		}(w)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent WriteAtomic: %v", err)
	}
	entries := readDir(t, root)
	if len(entries) != workers*writesPerWorker {
		t.Fatalf("root entries = %d, want %d", len(entries), workers*writesPerWorker)
	}
	for _, entry := range entries {
		if strings.Contains(entry.Name(), ".tmp-") {
			t.Fatalf("temp file leaked: %q", entry.Name())
		}
	}
}

func TestRemoveIsIdempotent(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	full, err := imagestore.WriteAtomic(root, "gone.png", pngData, 0)
	if err != nil {
		t.Fatalf("WriteAtomic() err = %v", err)
	}
	if err := imagestore.Remove(root, "gone.png"); err != nil {
		t.Fatalf("Remove() err = %v", err)
	}
	if _, err := os.Stat(full); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("file still exists: %v", err)
	}
	if err := imagestore.Remove(root, "gone.png"); err != nil {
		t.Fatalf("second Remove() err = %v", err)
	}
	if err := imagestore.Remove(root, "never-existed.png"); err != nil {
		t.Fatalf("Remove(missing) err = %v", err)
	}
}

func TestRemoveMissingRootIsNoop(t *testing.T) {
	t.Parallel()
	root := filepath.Join(t.TempDir(), "not-created")
	if err := imagestore.Remove(root, "x.png"); err != nil {
		t.Fatalf("Remove() err = %v", err)
	}
	if _, err := os.Stat(root); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("Remove created the root: stat err = %v", err)
	}
}

func TestRemoveRejectsInvalidName(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	for _, name := range []string{"../x.png", "a/b.png", "", ".."} {
		if err := imagestore.Remove(root, name); !errors.Is(err, imagestore.ErrInvalidPath) {
			t.Fatalf("Remove(%q) err = %v, want ErrInvalidPath", name, err)
		}
	}
}

func mustAbs(t *testing.T, path string) string {
	t.Helper()
	abs, err := filepath.Abs(path)
	if err != nil {
		t.Fatalf("Abs(%q): %v", path, err)
	}
	return abs
}

func readDir(t *testing.T, dir string) []os.DirEntry {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir(%q): %v", dir, err)
	}
	return entries
}

func entryNames(entries []os.DirEntry) []string {
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	return names
}
