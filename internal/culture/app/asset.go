package app

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"jufe-algo/internal/culture/internal/domain"
	"jufe-algo/internal/culture/internal/imagestore"
	"jufe-algo/internal/platform/problem"

	"jufe-algo/internal/platform/authz"
)

// Asset is the projection of culture.assets. The stored name never leaves the
// server: the HTTP contract exposes only id/uploader/mime/original_name/size.
type Asset struct {
	ID           string
	UploaderID   string
	StoredName   string
	OriginalName string
	MIME         string
	SizeBytes    int
	CreatedAt    time.Time
}

// ensureOwnedAsset verifies that cover/certificate references point at an image
// the caller uploaded (422 otherwise, never 403/404: it is a value problem).
func (s *Service) ensureOwnedAsset(ctx context.Context, actorID, assetID string) error {
	asset, err := s.assets.Get(ctx, assetID)
	if err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			return domain.Unprocessable(domain.ErrUnprocessable, "引用的图片不存在。")
		}
		return err
	}
	if asset.UploaderID != actorID {
		return domain.Unprocessable(domain.ErrUnprocessable, "只能引用本人上传的图片。")
	}
	return nil
}

// UploadAsset implements POST /api/culture/assets (multipart).
//
// Ordering follows the contract: 413 (>2MB) -> 415 (declared part type not on
// the allow-list) -> 422 (sniffed bytes unsupported / mismatch). The stored name
// is server-chosen; the file is written before the row and removed if the insert
// fails (no file IO inside a transaction).
func (s *Service) UploadAsset(ctx context.Context, actor authz.Principal, reader io.Reader, originalName, declaredMIME string) (Asset, error) {
	data, kind, mime, err := imagestore.ReadUpload(reader, "")
	if err != nil {
		// Size (413) wins first; an unsupported *declaration* is 415 even when
		// the bytes are also unreadable as an image (contract order 413->415->422).
		if errors.Is(err, imagestore.ErrUnsupported) && declaredUnsupported(declaredMIME) {
			return Asset{}, problem.New(problem.UnsupportedMediaType, "仅支持 jpeg/png/webp 图片。")
		}
		return Asset{}, uploadProblem(err)
	}
	if err := checkDeclaredMIME(declaredMIME); err != nil {
		return Asset{}, err
	}
	if declared := normalizeMIME(declaredMIME); declared != "" && declared != mime {
		return Asset{}, problem.ErrUnprocessable("图片内容与声明类型不一致。")
	}
	storedName, err := imagestore.RandomName(kind.Ext())
	if err != nil {
		return Asset{}, fmt.Errorf("culture: random image name: %w", err)
	}
	if _, err := imagestore.WriteAtomic(s.uploadDir, storedName, data, 0); err != nil {
		// Never surface or log the stored name / local path (《文化与公告》 #4).
		s.logger.WarnContext(ctx, "culture: image write failed")
		return Asset{}, problem.ErrInternal("图片保存失败。")
	}
	id, err := s.ids.New()
	if err != nil {
		_ = imagestore.Remove(s.uploadDir, storedName)
		return Asset{}, err
	}
	created, err := s.assets.Create(ctx, Asset{
		ID: id.String(), UploaderID: actor.UserID, StoredName: storedName,
		OriginalName: sanitizeOriginalName(originalName), MIME: mime,
		SizeBytes: len(data),
	})
	if err != nil {
		_ = imagestore.Remove(s.uploadDir, storedName)
		s.logger.WarnContext(ctx, "culture: asset row insert failed")
		return Asset{}, problem.ErrInternal("图片保存失败。")
	}
	s.writeAudits(ctx, actor, []pendingAudit{{
		Action: "culture.asset.upload", TargetType: "culture_asset", TargetID: created.ID,
		Detail: map[string]any{"mime": mime, "size_bytes": len(data)},
	}})
	return created, nil
}

// ListAssets implements GET /api/culture/assets (the caller's own uploads only).
func (s *Service) ListAssets(ctx context.Context, actor authz.Principal, pageSize int, beforeID string, beforeCreatedAt *time.Time) (AssetPage, error) {
	rows, err := s.assets.ListByUploader(ctx, AssetFilter{
		UploaderID: actor.UserID, BeforeID: beforeID,
		BeforeCreatedAt: beforeCreatedAt, PageSize: pageSize + 1,
	})
	if err != nil {
		return AssetPage{}, AsProblem(err)
	}
	hasMore := len(rows) > pageSize
	if hasMore {
		rows = rows[:pageSize]
	}
	return AssetPage{Items: rows, HasMore: hasMore}, nil
}

// GetAssetContent implements GET /api/culture/assets/{id}.
//
// Only the DB stored_name is trusted; SafePath recomputes the confined path so a
// tampered row can never escape the upload root.
func (s *Service) GetAssetContent(ctx context.Context, assetID string) (AssetContent, error) {
	asset, err := s.assets.Get(ctx, assetID)
	if err != nil {
		return AssetContent{}, AsProblem(err)
	}
	fullPath, err := imagestore.SafePath(s.uploadDir, asset.StoredName)
	if err != nil {
		return AssetContent{}, problem.ErrInternal("图片存储路径异常。")
	}
	data, err := os.ReadFile(fullPath)
	if errors.Is(err, fs.ErrNotExist) {
		return AssetContent{}, problem.ErrNotFound("图片不存在。")
	}
	if err != nil {
		s.logger.WarnContext(ctx, "culture: image read failed")
		return AssetContent{}, problem.ErrInternal("图片读取失败。")
	}
	sum := sha256.Sum256(data)
	return AssetContent{Data: data, MIME: asset.MIME,
		ETag: fmt.Sprintf("%q", "sha256-"+fmt.Sprintf("%x", sum))}, nil
}

// checkDeclaredMIME rejects a declared part type outside the allow-list (415).
func checkDeclaredMIME(raw string) error {
	if declaredUnsupported(raw) {
		return problem.New(problem.UnsupportedMediaType, "仅支持 jpeg/png/webp 图片。")
	}
	return nil
}

// declaredUnsupported reports a non-empty declared MIME outside the allow-list.
func declaredUnsupported(raw string) bool {
	value := normalizeMIME(raw)
	if value == "" {
		return false
	}
	switch value {
	case imagestore.KindJPEG.MIME(), imagestore.KindPNG.MIME(), imagestore.KindWebP.MIME():
		return false
	default:
		return true
	}
}

// uploadProblem maps imagestore sentinels to the contract's status ladder.
// ErrUnsupported at this point means the bytes are not an allowed image (the
// declaration was already vetted), so it is 422, not 415.
func uploadProblem(err error) error {
	switch {
	case errors.Is(err, imagestore.ErrTooLarge):
		return problem.New(problem.PayloadTooLarge, "图片超过 2MB 上限。")
	case errors.Is(err, imagestore.ErrMismatch), errors.Is(err, imagestore.ErrUnsupported):
		return problem.ErrUnprocessable("图片内容无法识别或与声明类型不一致。")
	case errors.Is(err, imagestore.ErrRead):
		return problem.ErrInvalid("图片上传数据读取失败。")
	default:
		return err
	}
}

// normalizeMIME lowercases, trims and drops media-type parameters.
func normalizeMIME(value string) string {
	value = strings.TrimSpace(value)
	if index := strings.IndexByte(value, ';'); index >= 0 {
		value = strings.TrimSpace(value[:index])
	}
	return strings.ToLower(value)
}

// sanitizeOriginalName keeps the basename as metadata only and caps it at 255
// runes (contract maxLength); it never participates in the on-disk path.
func sanitizeOriginalName(name string) string {
	base := filepath.Base(strings.TrimSpace(name))
	if base == "." || base == string(filepath.Separator) {
		base = ""
	}
	if utf8.RuneCountInString(base) > 255 {
		base = string([]rune(base)[:255])
	}
	return base
}
