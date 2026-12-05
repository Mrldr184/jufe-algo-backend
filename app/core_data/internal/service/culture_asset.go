package service

// 二期文化板块：图片上传与出图（spec §9.3；迁移 0010；决策 R12、R18）。
//
// 口径：
//   - 前端压缩到 ≤500KB 再上传，后端硬上限 2MB；仅 image/jpeg|png|webp；
//   - 服务端二次嗅探真实 mime，落盘扩展名由服务端决定（不信任用户文件名）；
//   - 存储 UPLOAD_DIR/yyyy/mm/<32 位随机 hex>.<ext>，DB 只存相对路径；
//   - 出图 GET /v1/core/culture/asset?id= 走 session 鉴权（全局中间件），
//     Cache-Control: private, max-age=86400。

import (
	"context"
	"os"
	"path/filepath"
	"time"

	"jufe-algo/app/core_data/internal/data/model"

	kerrors "github.com/go-kratos/kratos/v2/errors"
	"gorm.io/gorm"
)

// UploadAsset POST /v1/core/culture/asset/upload：上传图片（≤2MB，仅 jpg/png/webp）。
func (s *CultureService) UploadAsset(ctx context.Context, originalName string, content []byte) (*CultureAssetUploadReply, error) {
	sess, err := requireCultureSession(ctx)
	if err != nil {
		return nil, err
	}
	if err := cultureUploadTooLarge(len(content)); err != nil {
		return nil, err
	}
	mime, ok := sniffCultureImageMime(content)
	if !ok {
		return nil, kerrors.BadRequest("图片格式不支持", "仅支持 JPG/PNG/WebP 图片")
	}
	ext, ok := cultureImageExtension(mime)
	if !ok {
		return nil, kerrors.BadRequest("图片格式不支持", "仅支持 JPG/PNG/WebP 图片")
	}
	randomHex, err := newCultureRandomHex()
	if err != nil {
		return nil, cultureMappedError("上传图片失败", "CultureService.UploadAsset.Random", err)
	}
	storedName := newCultureStoredName(time.Now(), randomHex, ext)
	fullPath := filepath.Join(s.uploadDir, filepath.FromSlash(storedName))
	if mkdirErr := os.MkdirAll(filepath.Dir(fullPath), 0o755); mkdirErr != nil {
		return nil, cultureMappedError("上传图片失败", "CultureService.UploadAsset.Mkdir", mkdirErr)
	}
	if writeErr := os.WriteFile(fullPath, content, 0o644); writeErr != nil {
		return nil, cultureMappedError("上传图片失败", "CultureService.UploadAsset.Write", writeErr)
	}
	asset := &model.CultureAsset{
		UploaderID:   sess.UserID,
		StoredName:   storedName,
		OriginalName: sanitizeCultureOriginalName(originalName),
		Mime:         mime,
		SizeBytes:    len(content),
	}
	if err := s.dal.CreateAsset(ctx, asset); err != nil {
		// DB 失败时清掉孤儿文件，避免磁盘泄漏。
		_ = os.Remove(fullPath)
		return nil, cultureMappedError("上传图片失败", "CultureService.UploadAsset.CreateAsset", err)
	}
	return &CultureAssetUploadReply{
		Code:    0,
		Message: "上传成功",
		Data: CultureAssetUploadData{
			AssetID: int64(asset.ID),
			URL:     cultureAssetFileURL(int64(asset.ID)),
		},
	}, nil
}

// Asset GET /v1/core/culture/asset?id=：出图（session 鉴权由全局中间件保证）。
func (s *CultureService) Asset(ctx context.Context, assetID int64) (*CultureAssetFile, error) {
	if _, err := requireCultureSession(ctx); err != nil {
		return nil, err
	}
	if assetID <= 0 {
		return nil, kerrors.BadRequest("参数错误", "图片 ID 不能为空")
	}
	asset, err := s.dal.GetAsset(ctx, assetID)
	if err != nil {
		return nil, cultureMappedError("读取图片失败", "CultureService.Asset.GetAsset", err)
	}
	if asset == nil {
		return nil, kerrors.NotFound("图片不存在", "图片不存在")
	}
	if _, ok := cultureAllowedImageMimes[asset.Mime]; !ok || !validCultureStoredName(asset.StoredName) {
		return nil, kerrors.NotFound("图片不存在", "图片不存在")
	}
	fullPath := filepath.Join(s.uploadDir, filepath.FromSlash(asset.StoredName))
	data, readErr := os.ReadFile(fullPath)
	if readErr != nil {
		if os.IsNotExist(readErr) {
			return nil, kerrors.NotFound("图片不存在", "图片文件不存在")
		}
		return nil, cultureMappedError("读取图片失败", "CultureService.Asset.ReadFile", readErr)
	}
	mime := asset.Mime
	if len(data) >= 12 && string(data[0:4]) == "RIFF" && string(data[8:12]) == "WEBP" {
		mime = "image/webp"
	}
	return &CultureAssetFile{Mime: mime, Data: data, ModTime: asset.CreatedAt}, nil
}

// validateCultureImageAsset 校验封面/证书图资源存在且是允许的图片类型（0 表示不设置）。
func (s *CultureService) validateCultureImageAsset(ctx context.Context, assetID int64) error {
	if assetID <= 0 {
		return nil
	}
	asset, err := s.dal.GetAsset(ctx, assetID)
	if err != nil {
		return cultureMappedError("校验图片失败", "CultureService.validateCultureImageAsset", err)
	}
	if asset == nil {
		return kerrors.BadRequest("参数错误", "图片不存在，请重新上传")
	}
	if _, ok := cultureAllowedImageMimes[asset.Mime]; !ok {
		return kerrors.BadRequest("参数错误", "图片类型不支持")
	}
	return nil
}

// ---------------------------------------------------------------- 置顶事务辅助

// cultureLockPinSlotTx 对置顶计数校验加 PG 事务级 advisory lock（并发置顶串行化）。
func cultureLockPinSlotTx(ctx context.Context, tx *gorm.DB) error {
	return tx.WithContext(ctx).Exec("SELECT pg_advisory_xact_lock(?)", culturePinAdvisoryLockKey).Error
}

// cultureCountPinnedTx 统计事务内的已发布置顶文章数（excludeID>0 时排除该文章）。
func cultureCountPinnedTx(ctx context.Context, tx *gorm.DB, excludeID int64) (int64, error) {
	query := tx.WithContext(ctx).Model(&model.CultureArticle{}).
		Where("pinned = TRUE AND status = ?", model.CultureStatusPublished)
	if excludeID > 0 {
		query = query.Where("id <> ?", excludeID)
	}
	var count int64
	err := query.Count(&count).Error
	return count, err
}
