package imagestore

import (
	"fmt"
	"io"
	"strings"
)

// Sniff identifies an image from its leading magic bytes. The declared
// Content-Type is deliberately not an input: clients can lie about it.
//
// Recognised headers (all complete, so a truncated header is unsupported):
//   - jpeg: FF D8 FF
//   - png:  89 50 4E 47 0D 0A 1A 0A (the 8-byte signature, not just "PNG")
//   - webp: "RIFF" .... "WEBP" (bytes 0..3 and 8..11)
//
// On success it returns the Kind, the canonical MIME type and the stored
// extension. Unknown or truncated input returns ErrUnsupported.
func Sniff(b []byte) (Kind, string, string, error) {
	switch {
	case isJPEG(b):
		return KindJPEG, KindJPEG.MIME(), KindJPEG.Ext(), nil
	case isPNG(b):
		return KindPNG, KindPNG.MIME(), KindPNG.Ext(), nil
	case isWebP(b):
		return KindWebP, KindWebP.MIME(), KindWebP.Ext(), nil
	default:
		return "", "", "", ErrUnsupported
	}
}

func isJPEG(b []byte) bool {
	return len(b) >= 3 && b[0] == 0xFF && b[1] == 0xD8 && b[2] == 0xFF
}

func isPNG(b []byte) bool {
	return len(b) >= 8 &&
		b[0] == 0x89 && b[1] == 'P' && b[2] == 'N' && b[3] == 'G' &&
		b[4] == 0x0D && b[5] == 0x0A && b[6] == 0x1A && b[7] == 0x0A
}

func isWebP(b []byte) bool {
	return len(b) >= 12 &&
		string(b[0:4]) == "RIFF" &&
		string(b[8:12]) == "WEBP"
}

// ReadUpload consumes r (at most MaxBytes+1 bytes) and validates both the
// actual bytes and, when non-empty, the declared media type.
//
// Error precedence: ErrTooLarge > ErrUnsupported > ErrMismatch. Size wins
// because the handler maps it to 413 and must not buffer further; sniffing
// wins over the declaration because an unsupported actual format is 415
// regardless of what the client claimed. An empty declaredMIME means "trust
// the bytes only" (the sniff result is authoritative either way).
func ReadUpload(r io.Reader, declaredMIME string) (data []byte, kind Kind, mime string, err error) {
	if r == nil {
		return nil, "", "", fmt.Errorf("%w: nil reader", ErrRead)
	}
	data, err = io.ReadAll(io.LimitReader(r, MaxBytes+1))
	if err != nil {
		return nil, "", "", fmt.Errorf("%w: %w", ErrRead, err)
	}
	if len(data) > MaxBytes {
		return nil, "", "", fmt.Errorf("%w: limit %d bytes", ErrTooLarge, MaxBytes)
	}
	kind, mime, _, err = Sniff(data)
	if err != nil {
		return nil, "", "", err
	}
	declared := normalizeMIME(declaredMIME)
	if declared == "" {
		return data, kind, mime, nil
	}
	if !supportedMIME(declared) {
		return nil, "", "", fmt.Errorf("%w: declared %q", ErrUnsupported, declared)
	}
	if declared != mime {
		return nil, "", "", fmt.Errorf("%w: declared %q, content %q", ErrMismatch, declared, mime)
	}
	return data, kind, mime, nil
}

// normalizeMIME lowercases, trims and drops media-type parameters
// ("IMAGE/PNG; charset=binary" -> "image/png").
func normalizeMIME(value string) string {
	value = strings.TrimSpace(value)
	if i := strings.IndexByte(value, ';'); i >= 0 {
		value = strings.TrimSpace(value[:i])
	}
	return strings.ToLower(value)
}

func supportedMIME(mime string) bool {
	switch mime {
	case KindJPEG.MIME(), KindPNG.MIME(), KindWebP.MIME():
		return true
	default:
		return false
	}
}
