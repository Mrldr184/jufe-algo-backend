package httpkit

import (
	"fmt"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// File streams content as a download with an RFC 6266 disposition (00 §5.1 #9).
//
// filename is the user-facing name; it is encoded per RFC 5987 so non-ASCII
// names survive, with an ASCII fallback for old clients.
func File(w http.ResponseWriter, r *http.Request, filename string, contentType string, content []byte) {
	if contentType == "" {
		contentType = AttachmentType(filename)
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Disposition", ContentDisposition(filename))
	w.Header().Set("Content-Length", strconv.Itoa(len(content)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(content)
}

// ContentDisposition builds an RFC 6266 header with an RFC 5987 UTF-8 fallback.
func ContentDisposition(filename string) string {
	return fmt.Sprintf("attachment; filename=%q; filename*=UTF-8''%s",
		asciiFallback(filename), url.PathEscape(filename))
}

// AttachmentType guesses a content type from the extension, else octet-stream.
func AttachmentType(filename string) string {
	if ext := extensionOf(filename); ext != "" {
		if ct := mime.TypeByExtension(ext); ct != "" {
			return ct
		}
	}
	return "application/octet-stream"
}

// NotModified writes 304 and reports true when If-None-Match matches etag.
// When it does not match it sets the ETag response header and returns false.
func NotModified(w http.ResponseWriter, r *http.Request, etag string) bool {
	if etag == "" {
		return false
	}
	if matchesETag(r.Header.Get("If-None-Match"), etag) {
		w.WriteHeader(http.StatusNotModified)
		return true
	}
	w.Header().Set("ETag", etag)
	return false
}

func matchesETag(header, etag string) bool {
	if header == etag {
		return true
	}
	for _, candidate := range strings.Split(header, ",") {
		if strings.TrimSpace(candidate) == etag {
			return true
		}
	}
	return false
}

// asciiFallback replaces non-printable/non-ASCII runes so filename= stays valid.
func asciiFallback(name string) string {
	out := make([]rune, 0, len(name))
	for _, r := range name {
		if r < 0x20 || r > 0x7e || r == '"' || r == '\\' {
			out = append(out, '_')
			continue
		}
		out = append(out, r)
	}
	if len(out) == 0 {
		return "download"
	}
	return string(out)
}

// extensionOf returns the lower-case extension including the dot, or "".
func extensionOf(filename string) string {
	if i := strings.LastIndexAny(filename, "/\\"); i >= 0 {
		filename = filename[i+1:]
	}
	if i := strings.LastIndexByte(filename, '.'); i >= 0 {
		return strings.ToLower(filename[i:])
	}
	return ""
}
