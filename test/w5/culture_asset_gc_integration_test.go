package w5_test

// 文化图片孤儿清理（08 §2.13-4）。
//
// 换封面、删荣誉留下的 culture.assets 行与磁盘文件没人回收；周期作业要把「没有任何
// 文章封面/荣誉证书引用 + 超过宽限期」的资产删行删文件，且**任何**引用（含 ARCHIVED
// 历史文章）都必须保住它。本用例在真 PG 上跑，文件断言落在 harness 的 UploadDir。

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"jufe-algo/internal/culture/worker"
	"jufe-algo/internal/platform/clock"
)

// gcOrphanFixture is one uploaded image plus its metadata row.
type gcOrphanFixture struct {
	id         string
	storedName string
	path       string
}

// uploadGCImage uploads one PNG through the real API and resolves its stored file.
func uploadGCImage(t *testing.T, s *w5Stack, uploader, name string) gcOrphanFixture {
	t.Helper()
	resp := s.uploadFile(t, uploader, name, "image/png", pngBytes(t, 2, 2))
	requireStatus(t, resp, http.StatusCreated)
	id := decodeMap(t, resp)["id"].(string)
	var stored string
	if err := s.Pool.QueryRow(context.Background(),
		"SELECT stored_name FROM culture.assets WHERE id = $1", id).Scan(&stored); err != nil {
		t.Fatalf("stored_name for %s: %v", id, err)
	}
	return gcOrphanFixture{id: id, storedName: stored, path: filepath.Join(s.UploadDir, stored)}
}

// backdateAsset moves an asset past the grace window (the sweep key is created_at).
func backdateAsset(t *testing.T, s *w5Stack, assetID string, age time.Duration) {
	t.Helper()
	if _, err := s.Pool.Exec(context.Background(),
		"UPDATE culture.assets SET created_at = now() - $2::interval WHERE id = $1",
		assetID, fmt.Sprintf("%d seconds", int(age.Seconds()))); err != nil {
		t.Fatalf("backdate asset %s: %v", assetID, err)
	}
}

// assetExists reports the metadata row.
func assetExists(t *testing.T, s *w5Stack, assetID string) bool {
	t.Helper()
	return s.countRows(t, "SELECT count(*) FROM culture.assets WHERE id = $1", assetID) == 1
}

// fileExists reports the stored file.
func fileExists(t *testing.T, path string) bool {
	t.Helper()
	_, err := os.Stat(path)
	if err == nil {
		return true
	}
	if os.IsNotExist(err) {
		return false
	}
	t.Fatalf("stat %s: %v", path, err)
	return false
}

// TestCultureAssetGCOrphansIntegration covers the whole sweep contract.
func TestCultureAssetGCOrphansIntegration(t *testing.T) {
	s := newW5Stack(t)
	teacher := s.seedUser(t, "TEACHER", "清理教师", "t21_gc_teacher", nil).String()
	admin := s.seedUser(t, "ADMIN", "清理管理员", "t21_gc_admin", nil).String()

	// 四个被引用的资产：已发布文章封面 / 历史 ARCHIVED 文章封面 / 荣誉证书 /，
	// 再加两个孤儿：一个超宽限期、一个刚上传。
	publishedCover := uploadGCImage(t, s, teacher, "published.png")
	_, published := createCultureArticle(t, s, teacher, "NEWS", "清理已发布", "# 正文")
	requireStatus(t, patchCulture(t, s, teacher, published["id"].(string),
		map[string]any{"cover_asset_id": publishedCover.id}), http.StatusOK)

	archivedCover := uploadGCImage(t, s, teacher, "archived.png")
	_, archived := createCultureArticle(t, s, teacher, "NEWS", "清理归档", "# 正文")
	archivedID := archived["id"].(string)
	requireStatus(t, patchCulture(t, s, teacher, archivedID,
		map[string]any{"cover_asset_id": archivedCover.id}), http.StatusOK)
	// 历史数据形态：删除改硬删后不再产生 ARCHIVED，但历史行仍是引用，必须保住封面。
	if _, err := s.Pool.Exec(context.Background(),
		"UPDATE culture.articles SET status = 'ARCHIVED' WHERE id = $1", archivedID); err != nil {
		t.Fatalf("mark archived: %v", err)
	}

	certificate := uploadGCImage(t, s, admin, "cert.png")
	_, honor := createCultureHonor(t, s, admin, map[string]any{
		"contest_name": "清理杯", "award_level": "一等奖",
		"member_user_ids": []any{}, "certificate_asset_id": certificate.id,
	})
	honorID := honor["id"].(string)

	orphan := uploadGCImage(t, s, teacher, "orphan.png")
	fresh := uploadGCImage(t, s, teacher, "fresh.png")

	for _, fixture := range []gcOrphanFixture{publishedCover, archivedCover, certificate, orphan} {
		backdateAsset(t, s, fixture.id, 48*time.Hour)
	}
	if !fileExists(t, orphan.path) || !fileExists(t, fresh.path) {
		t.Fatal("uploaded files must exist before the sweep")
	}

	// dry-run：只报候选，不动行、不动文件。
	gc := worker.NewAssetGC(s.Culture.Service, worker.AssetGCOptions{
		Grace: 24 * time.Hour, Batch: 200, DryRun: true,
		Clock: clock.System{}, Logger: s.Log,
	})
	dry := gc.Sweep(context.Background())
	if dry.Candidates != 1 || dry.Deleted != 0 {
		t.Fatalf("dry run = %+v, want 1 candidate and 0 deleted", dry)
	}
	if !assetExists(t, s, orphan.id) || !fileExists(t, orphan.path) {
		t.Fatal("dry run must not delete anything")
	}

	// 真跑：只删超宽限期的孤儿。
	run := worker.NewAssetGC(s.Culture.Service, worker.AssetGCOptions{
		Grace: 24 * time.Hour, Batch: 200, Clock: clock.System{}, Logger: s.Log,
	})
	result := run.Sweep(context.Background())
	if result.Deleted != 1 || result.Candidates != 1 || result.FileFailures != 0 {
		t.Fatalf("sweep = %+v, want exactly the one orphan deleted", result)
	}
	if assetExists(t, s, orphan.id) {
		t.Fatal("orphan asset row survived the sweep")
	}
	if fileExists(t, orphan.path) {
		t.Fatal("orphan asset file survived the sweep")
	}

	// 引用中的资产（含 ARCHIVED 文章封面与荣誉证书）与宽限期内的新上传一律不动。
	for name, fixture := range map[string]gcOrphanFixture{
		"published cover": publishedCover, "archived cover": archivedCover,
		"certificate": certificate, "fresh upload": fresh,
	} {
		if !assetExists(t, s, fixture.id) {
			t.Fatalf("%s row was deleted, want it kept", name)
		}
		if !fileExists(t, fixture.path) {
			t.Fatalf("%s file was deleted, want it kept", name)
		}
	}
	if rows := s.countRows(t, "SELECT count(*) FROM culture.honors WHERE id = $1 AND article_id IS NULL", honorID); rows != 1 {
		t.Fatalf("honor row touched by the sweep (rows=%d)", rows)
	}

	// 幂等：再跑一次没有候选、没有删除。
	again := run.Sweep(context.Background())
	if again.Candidates != 0 || again.Deleted != 0 {
		t.Fatalf("second sweep = %+v, want a no-op", again)
	}
}
