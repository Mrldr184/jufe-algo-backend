// Package imagestore is the security core for culture image uploads
// (08 §2.13.4/8, 07 §3.8 culture.assets, 06 W5-02).
//
// It owns exactly five concerns and nothing else:
//
//   - Sniff identifies jpeg/png/webp by magic bytes, never by the declared
//     Content-Type (or the client file name).
//   - ReadUpload enforces the 2 MiB hard limit while reading at most
//     MaxBytes+1 bytes and rejects declarations that disagree with the bytes.
//   - RandomName produces an unguessable, server-chosen stored name.
//   - SafePath confines a stored name to the upload root and rejects
//     traversal shapes on every OS (not only the host OS).
//   - WriteAtomic/Remove persist and delete that file outside any DB
//     transaction (03 §1.2).
//
// The package is HTTP-agnostic: it performs no request parsing, no DB IO and
// no response writing. Callers map the sentinel errors to problem+json:
//
//	ErrTooLarge    -> 413 PAYLOAD_TOO_LARGE
//	ErrUnsupported -> 415 UNSUPPORTED_MEDIA_TYPE
//	ErrMismatch    -> 422 UNPROCESSABLE
//	ErrRead        -> 400 INVALID_ARGUMENT (upload body could not be read)
//	ErrInvalidPath -> caller-defined (a bad stored name is a caller/DB bug)
//
// It reads no environment variables, keeps no mutable package state and never
// calls time.Now, so tests and callers fully control naming and layout.
package imagestore

import "errors"

// MaxBytes is the hard per-image limit: 2 MiB, matching the
// culture.assets.size_bytes CHECK (size_bytes <= 2097152, 07 §3.8).
const MaxBytes = 2 << 20

// Kind is the server-detected image format. Its values are stable identifiers,
// not MIME types; use MIME to get the canonical media type.
type Kind string

const (
	KindJPEG Kind = "jpeg"
	KindPNG  Kind = "png"
	KindWebP Kind = "webp"
)

// MIME returns the canonical media type for k, or "" for an unknown Kind.
func (k Kind) MIME() string {
	switch k {
	case KindJPEG:
		return "image/jpeg"
	case KindPNG:
		return "image/png"
	case KindWebP:
		return "image/webp"
	default:
		return ""
	}
}

// Ext returns the stored file extension for k (lowercase, no dot), or "" for an
// unknown Kind. jpeg maps to "jpg" to match the v1 on-disk layout.
func (k Kind) Ext() string {
	switch k {
	case KindJPEG:
		return "jpg"
	case KindPNG:
		return "png"
	case KindWebP:
		return "webp"
	default:
		return ""
	}
}

// Sentinel errors. Wrap them, never compare error strings.
var (
	// ErrUnsupported means the bytes (or the declared media type) are not one
	// of jpeg/png/webp, or a requested extension is not on the allow-list.
	ErrUnsupported = errors.New("imagestore: unsupported image type")
	// ErrTooLarge means the upload exceeded MaxBytes.
	ErrTooLarge = errors.New("imagestore: image exceeds the size limit")
	// ErrMismatch means the declared media type disagrees with the sniffed bytes.
	ErrMismatch = errors.New("imagestore: declared media type does not match content")
	// ErrRead means the upload body could not be read; the cause is wrapped too.
	ErrRead = errors.New("imagestore: read upload")
	// ErrInvalidPath means the root or stored name is empty, escapes the root,
	// or is not a single portable path segment.
	ErrInvalidPath = errors.New("imagestore: invalid root or stored name")
)
