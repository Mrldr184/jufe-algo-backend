package imagestore

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"path/filepath"
	"strings"
	"unicode"
)

// randomNameBytes is the entropy of a stored name: 16 bytes = 128 bits,
// rendered as 32 lowercase hex characters.
const randomNameBytes = 16

// RandomName returns a server-chosen stored name: 32 lowercase hex characters
// and the given extension (".jpg" form). The extension is case-insensitive and
// a single leading dot is accepted; only jpeg/jpg/png/webp are allowed.
//
// Collisions are left to the culture.assets.stored_name UNIQUE constraint; at
// 128 bits they are not a practical concern. The name never contains user input.
func RandomName(ext string) (string, error) {
	normalized, ok := normalizeExt(ext)
	if !ok {
		return "", fmt.Errorf("%w: extension %q", ErrUnsupported, ext)
	}
	buf := make([]byte, randomNameBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("imagestore: random name: %w", err)
	}
	return hex.EncodeToString(buf) + "." + normalized, nil
}

func normalizeExt(ext string) (string, bool) {
	ext = strings.ToLower(strings.TrimSpace(ext))
	ext = strings.TrimPrefix(ext, ".")
	switch ext {
	case "jpeg", "jpg", "png", "webp":
		return ext, true
	default:
		return "", false
	}
}

// SafePath resolves storedName under root and returns the absolute file path.
//
// The security decision is the resolved-prefix check (filepath.Clean/Join then
// filepath.Rel), not the shape rules: the shape rules reject early with a clear
// error, while the Rel check is what keeps every accepted name inside root.
// Names are single portable segments, so a stored name may not contain a path
// separator: date sharding, if wanted, belongs in root, not in storedName.
//
// Validation is OS-independent on purpose: Windows drive/UNC shapes are
// rejected on Linux too, because the same input must stay invalid if the
// service moves hosts. SafePath touches no files and creates nothing.
func SafePath(root, storedName string) (string, error) {
	if strings.TrimSpace(root) == "" {
		return "", fmt.Errorf("%w: empty root", ErrInvalidPath)
	}
	if err := validateStoredName(storedName); err != nil {
		return "", err
	}
	rootAbs, err := filepath.Abs(root)
	if err != nil {
		return "", fmt.Errorf("%w: resolve root %q: %v", ErrInvalidPath, root, err)
	}
	fullPath := filepath.Join(rootAbs, storedName)
	rel, err := filepath.Rel(rootAbs, fullPath)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", fmt.Errorf("%w: %q escapes the root", ErrInvalidPath, storedName)
	}
	return fullPath, nil
}

// validateStoredName accepts one portable file-name segment.
func validateStoredName(name string) error {
	if name == "" || strings.TrimSpace(name) == "" {
		return fmt.Errorf("%w: empty stored name", ErrInvalidPath)
	}
	if strings.ContainsRune(name, 0) {
		return fmt.Errorf("%w: %q contains NUL", ErrInvalidPath, name)
	}
	if strings.ContainsAny(name, "/\\") {
		return fmt.Errorf("%w: %q contains a path separator", ErrInvalidPath, name)
	}
	if name == "." || name == ".." {
		return fmt.Errorf("%w: %q is a parent/current segment", ErrInvalidPath, name)
	}
	if hasWindowsDrivePrefix(name) {
		return fmt.Errorf("%w: %q has a drive prefix", ErrInvalidPath, name)
	}
	if strings.ContainsAny(name, "<>:\"|?*") || hasControlRune(name) {
		return fmt.Errorf("%w: %q is not a portable file name", ErrInvalidPath, name)
	}
	return nil
}

// hasWindowsDrivePrefix reports a drive-letter prefix such as "C:" or "c:/x".
func hasWindowsDrivePrefix(name string) bool {
	if len(name) < 2 || name[1] != ':' {
		return false
	}
	c := name[0]
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}

func hasControlRune(name string) bool {
	for _, r := range name {
		if unicode.IsControl(r) {
			return true
		}
	}
	return false
}
