package http

// GET /api/export-jobs/{id}/file: ownership -> state/expiry -> conditional 304
// -> bytes.
//
// The generated file response only writes 200, so the handler returns a custom
// ResponseObject whose Visit method sets the fixed security headers and serves
// exactly one byte range (《接口怎么走》 #9, 《导出》 #3). The conditional request uses
// the generated 304 response (private.yaml If-None-Match) before opening the
// artifact, so a hit costs no file IO.

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	privateapi "jufe-algo/api/gen/go/private"
	"jufe-algo/internal/export/internal/domain"
	"jufe-algo/internal/export/internal/filefmt"
	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/httpkit"
	"jufe-algo/internal/platform/problem"
)

// GetExportJobFile serves the generated artifact of an owned succeeded job.
func (h *PrivateHandler) GetExportJobFile(ctx context.Context,
	request requestGetExportFile) (responseGetExportFile, error) {
	actor, err := authz.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	download, err := h.service.Download(ctx, actor, uuid.UUID(request.Id))
	if err != nil {
		return nil, err
	}
	// If-None-Match is evaluated before Range (RFC 9110 §13.1.2): a matching
	// validator answers 304 with no body, whatever the Range header says.
	if httpkit.IfNoneMatch(request.Params.IfNoneMatch, download.ETag) {
		return privateapi.GetExportJobFile304Response{}, nil
	}
	start, end, ranged, err := parseSingleRange(httpkit.StrOr(request.Params.Range), download.Size)
	if err != nil {
		return nil, err
	}
	file, err := h.service.OpenArtifact(download.Path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, domain.ErrExpired()
		}
		return nil, problem.ErrInternal("打开导出文件失败。")
	}
	return &fileResponse{
		file: file, filename: download.Filename, contentType: download.ContentType,
		etag: download.ETag, size: download.Size, modTime: download.ModTime,
		start: start, end: end, ranged: ranged,
	}, nil
}

// fileResponse implements the generated file response object.
type fileResponse struct {
	file        *os.File
	filename    string
	contentType string
	etag        string
	size        int64
	modTime     time.Time
	start       int64
	end         int64
	ranged      bool
}

// VisitGetExportJobFileResponse writes the fixed headers and the requested bytes.
func (r *fileResponse) VisitGetExportJobFileResponse(w http.ResponseWriter) error {
	defer func() { _ = r.file.Close() }()
	w.Header().Set("Content-Type", r.contentType)
	w.Header().Set("Content-Disposition", filefmt.ContentDisposition(r.filename))
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("ETag", r.etag)
	w.Header().Set("Accept-Ranges", "bytes")
	w.Header().Set("Last-Modified", r.modTime.UTC().Format(http.TimeFormat))
	if r.ranged {
		length := r.end - r.start + 1
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", r.start, r.end, r.size))
		w.Header().Set("Content-Length", strconv.FormatInt(length, 10))
		w.WriteHeader(http.StatusPartialContent)
		if _, err := r.file.Seek(r.start, io.SeekStart); err != nil {
			return nil
		}
		_, _ = io.CopyN(w, r.file, length)
		return nil
	}
	w.Header().Set("Content-Length", strconv.FormatInt(r.size, 10))
	w.WriteHeader(http.StatusOK)
	_, _ = io.Copy(w, r.file)
	return nil
}

// rangeInvalid is the single 400 for every unusable Range form (syntax,
// multi-range, unsatisfiable), per the contract.
func rangeInvalid() error {
	return problem.ErrInvalid("Range 必须是单区间 bytes=start-end 或 bytes=start-，且落在文件范围内。")
}

// parseSingleRange validates the contract's single-interval Range form.
func parseSingleRange(raw string, size int64) (start, end int64, present bool, err error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, 0, false, nil
	}
	if !strings.HasPrefix(raw, "bytes=") || strings.Contains(raw, ",") {
		return 0, 0, false, rangeInvalid()
	}
	parts := strings.SplitN(strings.TrimPrefix(raw, "bytes="), "-", 2)
	if len(parts) != 2 || parts[0] == "" {
		return 0, 0, false, rangeInvalid()
	}
	start, parseErr := strconv.ParseInt(parts[0], 10, 64)
	if parseErr != nil || start < 0 || size <= 0 || start >= size {
		return 0, 0, false, rangeInvalid()
	}
	if parts[1] == "" {
		return start, size - 1, true, nil
	}
	parsedEnd, parseErr := strconv.ParseInt(parts[1], 10, 64)
	if parseErr != nil || parsedEnd < start {
		return 0, 0, false, rangeInvalid()
	}
	if parsedEnd >= size {
		parsedEnd = size - 1
	}
	return start, parsedEnd, true, nil
}
