package w5_test

// Culture image orphan GC semantics (《文化与公告》, worker.AssetGC).
//
// Contract:
//   - assets referenced by culture.articles.cover_asset_id or
//     culture.honors.certificate_asset_id are never deleted; ARCHIVED is a
//     historical state whose cover still protects the asset;
//   - only assets with no reference and created_at earlier than now-grace are
//     deleted (equal to the boundary is kept);
//   - each transaction batch is bounded and one sweep runs at most 50 rounds;
//   - rows commit before best-effort file removal: file failures only count in
//     file_failures, a missing file is treated as success (Remove is idempotent);
//   - dry-run reports candidates only (0 deletions); repeated sweeps are no-ops.
//
// All cases use the public entry point worker.NewAssetGC(...).Sweep on real
// PostgreSQL and the real filesystem (files live under the harness UploadDir).

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	cultureapp "jufe-algo/internal/culture/app"
	"jufe-algo/internal/culture/worker"
	"jufe-algo/internal/platform/clock"
)

// gcOrphanFixture is one uploaded image plus its metadata row and stored file.
type gcOrphanFixture struct {
	id         string
	storedName string
	path       string
}

// uploadGCImage uploads one PNG through the real API and resolves its file path.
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

// setAssetCreatedAt pins the age the sweep key reads (culture.assets.created_at).
func setAssetCreatedAt(t *testing.T, s *w5Stack, assetID string, at time.Time) {
	t.Helper()
	if _, err := s.Pool.Exec(context.Background(),
		"UPDATE culture.assets SET created_at = $2 WHERE id = $1", assetID, at); err != nil {
		t.Fatalf("set created_at for %s: %v", assetID, err)
	}
}

// assetExists reports whether the metadata row is still there.
func assetExists(t *testing.T, s *w5Stack, assetID string) bool {
	t.Helper()
	return s.countRows(t, "SELECT count(*) FROM culture.assets WHERE id = $1", assetID) == 1
}

// fileExists reports whether the stored file is still on disk.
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

// gcSweep runs one public sweep with the policy under test.
func gcSweep(t *testing.T, s *w5Stack, grace time.Duration, batch int, dryRun bool, clk clock.Clock) cultureapp.AssetGCResult {
	t.Helper()
	gc := worker.NewAssetGC(s.Culture.Service, worker.AssetGCOptions{
		Grace: grace, Batch: batch, DryRun: dryRun, Clock: clk, Logger: s.Log,
	})
	return gc.Sweep(context.Background())
}

// TestOrphanAssetGCSelectors pins who is protected and the grace boundary.
func TestOrphanAssetGCSelectors(t *testing.T) {
	s := newW5Stack(t)
	teacher := s.seedUser(t, "TEACHER", "GC 教师", "t23_gc_teacher", nil).String()
	admin := s.seedUser(t, "ADMIN", "GC 管理员", "t23_gc_admin", nil).String()

	const grace = 24 * time.Hour
	fixedNow := time.Now().UTC().Truncate(time.Second)
	cutoff := fixedNow.Add(-grace)
	clk := clock.NewFixed(fixedNow)
	old := cutoff.Add(-48 * time.Hour) // 远早于宽限期：只有「有引用」能保住它

	// 1) 已发布文章封面（作者编辑后回 PENDING，再按 staff 合法迁移 PUBLISHED）。
	publishedCover := uploadGCImage(t, s, teacher, "ref-published.png")
	_, published := createCultureArticle(t, s, teacher, "NEWS", "GC 已发布封面", "# 正文")
	publishedID := published["id"].(string)
	requireStatus(t, patchCulture(t, s, teacher, publishedID,
		map[string]any{"cover_asset_id": publishedCover.id}), http.StatusOK)
	requireStatus(t, patchCulture(t, s, teacher, publishedID,
		map[string]any{"status": "PUBLISHED"}), http.StatusOK)

	// 2) 历史 ARCHIVED 文章封面：删除改硬删后不再产生，但历史行仍引用，必须保住。
	archivedCover := uploadGCImage(t, s, teacher, "ref-archived.png")
	_, archived := createCultureArticle(t, s, teacher, "NEWS", "GC 历史归档封面", "# 正文")
	archivedID := archived["id"].(string)
	requireStatus(t, patchCulture(t, s, teacher, archivedID,
		map[string]any{"cover_asset_id": archivedCover.id}), http.StatusOK)
	if _, err := s.Pool.Exec(context.Background(),
		"UPDATE culture.articles SET status = 'ARCHIVED' WHERE id = $1", archivedID); err != nil {
		t.Fatalf("mark archived: %v", err)
	}

	// 3) 荣誉证书资产。
	certificate := uploadGCImage(t, s, admin, "ref-cert.png")
	_, honor := createCultureHonor(t, s, admin, map[string]any{
		"contest_name": "GC 杯", "award_level": "一等奖",
		"member_user_ids": []any{}, "certificate_asset_id": certificate.id,
	})
	honorID := honor["id"].(string)

	// 4) 三个无引用的人造年龄：宽限期外 1 分钟 / 正好等于边界 / 宽限期内 1 分钟。
	orphanPast := uploadGCImage(t, s, teacher, "orphan-past.png")
	orphanBoundary := uploadGCImage(t, s, teacher, "orphan-boundary.png")
	orphanFresh := uploadGCImage(t, s, teacher, "orphan-fresh.png")

	for _, ref := range []gcOrphanFixture{publishedCover, archivedCover, certificate} {
		setAssetCreatedAt(t, s, ref.id, old)
	}
	setAssetCreatedAt(t, s, orphanPast.id, cutoff.Add(-time.Minute))
	setAssetCreatedAt(t, s, orphanBoundary.id, cutoff) // 「早于」才删：等于边界保留
	setAssetCreatedAt(t, s, orphanFresh.id, cutoff.Add(time.Minute))

	for _, asset := range []gcOrphanFixture{publishedCover, archivedCover, certificate, orphanPast, orphanBoundary, orphanFresh} {
		if !assetExists(t, s, asset.id) || !fileExists(t, asset.path) {
			t.Fatalf("precondition: asset %s row/file must exist", asset.id)
		}
	}

	// dry-run：只报 1 个候选，不删行也不删文件。
	dry := gcSweep(t, s, grace, 200, true, clk)
	if dry.Candidates != 1 || dry.Deleted != 0 || dry.FileFailures != 0 {
		t.Fatalf("dry run = %+v, want 1 candidate / 0 deleted", dry)
	}
	if !assetExists(t, s, orphanPast.id) || !fileExists(t, orphanPast.path) {
		t.Fatal("dry run must not delete the candidate")
	}

	// 真跑：恰好删掉「无引用 + 超宽限期」的那一条。
	run := gcSweep(t, s, grace, 200, false, clk)
	if run.Candidates != 1 || run.Deleted != 1 || run.FileFailures != 0 {
		t.Fatalf("sweep = %+v, want exactly the one expired orphan", run)
	}
	if assetExists(t, s, orphanPast.id) || fileExists(t, orphanPast.path) {
		t.Fatal("expired orphan row/file survived the sweep")
	}

	// 被引用的（已发布封面 / ARCHIVED 封面 / 荣誉证书）与宽限期内的必须原样保留。
	for name, asset := range map[string]gcOrphanFixture{
		"published cover":          publishedCover,
		"archived cover":           archivedCover,
		"honor certificate":        certificate,
		"boundary (equals cutoff)": orphanBoundary,
		"fresh upload":             orphanFresh,
	} {
		if !assetExists(t, s, asset.id) {
			t.Fatalf("%s row was deleted, want it kept", name)
		}
		if !fileExists(t, asset.path) {
			t.Fatalf("%s file was deleted, want it kept", name)
		}
	}
	if rows := s.countRows(t, "SELECT count(*) FROM culture.honors WHERE id = $1 AND article_id IS NULL", honorID); rows != 1 {
		t.Fatalf("honor row touched by the sweep (rows=%d)", rows)
	}

	// 幂等：再跑一次没有候选、没有删除，保留集合不变。
	again := gcSweep(t, s, grace, 200, false, clk)
	if again.Candidates != 0 || again.Deleted != 0 || again.FileFailures != 0 {
		t.Fatalf("second sweep = %+v, want a no-op", again)
	}
	for _, asset := range []gcOrphanFixture{publishedCover, archivedCover, certificate, orphanBoundary, orphanFresh} {
		if !assetExists(t, s, asset.id) || !fileExists(t, asset.path) {
			t.Fatalf("asset %s must survive the repeated sweep", asset.id)
		}
	}
}

// TestOrphanAssetGCBatchAndFileFailures pins the batch bound / round cap and the
// best-effort file removal contract.
func TestOrphanAssetGCBatchAndFileFailures(t *testing.T) {
	const grace = 24 * time.Hour
	fixedNow := time.Now().UTC().Truncate(time.Second)
	clk := clock.NewFixed(fixedNow)
	old := fixedNow.Add(-grace - time.Hour)

	uploadOld := func(t *testing.T, s *w5Stack, uploader, name string) gcOrphanFixture {
		t.Helper()
		asset := uploadGCImage(t, s, uploader, name)
		setAssetCreatedAt(t, s, asset.id, old)
		return asset
	}

	t.Run("batch bound: 5 orphans with batch=2 take 3 rounds", func(t *testing.T) {
		s := newW5Stack(t)
		uploader := s.seedUser(t, "TEACHER", "GC 批次教师", "t23_gc_batch", nil).String()
		assets := make([]gcOrphanFixture, 0, 5)
		for index := 0; index < 5; index++ {
			assets = append(assets, uploadOld(t, s, uploader, fmt.Sprintf("batch-%d.png", index)))
		}

		result := gcSweep(t, s, grace, 2, false, clk)
		// 每轮 ≤2 行：ceil(5/2)=3 轮；候选/删除都是 5。
		if result.Candidates != 5 || result.Deleted != 5 || result.Rounds != 3 {
			t.Fatalf("sweep = %+v, want 5 candidates / 5 deleted / 3 rounds (batch=2)", result)
		}
		for _, asset := range assets {
			if assetExists(t, s, asset.id) || fileExists(t, asset.path) {
				t.Fatalf("orphan %s must be gone with batch=2", asset.id)
			}
		}
		if again := gcSweep(t, s, grace, 2, false, clk); again.Candidates != 0 || again.Deleted != 0 {
			t.Fatalf("repeat sweep = %+v, want a no-op", again)
		}
	})

	t.Run("round cap: 51 orphans with batch=1 leave one for the next sweep", func(t *testing.T) {
		s := newW5Stack(t)
		uploader := s.seedUser(t, "TEACHER", "GC 轮次教师", "t23_gc_rounds", nil).String()
		assets := make([]gcOrphanFixture, 0, 51)
		for index := 0; index < 51; index++ {
			assets = append(assets, uploadOld(t, s, uploader, fmt.Sprintf("round-%02d.png", index)))
		}

		// 一次 sweep 最多 50 批；batch=1 时第 51 条留给下一轮。
		first := gcSweep(t, s, grace, 1, false, clk)
		if first.Rounds != 50 || first.Candidates != 50 || first.Deleted != 50 {
			t.Fatalf("first sweep = %+v, want 50 rounds / 50 deleted (cap), 1 left", first)
		}
		remaining := 0
		for _, asset := range assets {
			if assetExists(t, s, asset.id) {
				remaining++
			}
		}
		if remaining != 1 {
			t.Fatalf("remaining orphan rows = %d, want exactly 1 after the 50-round cap", remaining)
		}

		second := gcSweep(t, s, grace, 1, false, clk)
		if second.Candidates != 1 || second.Deleted != 1 {
			t.Fatalf("second sweep = %+v, want the last orphan drained", second)
		}
		for _, asset := range assets {
			if assetExists(t, s, asset.id) || fileExists(t, asset.path) {
				t.Fatalf("orphan %s must be gone after the second sweep", asset.id)
			}
		}
	})

	t.Run("missing file is idempotent: row still deleted, no file failure", func(t *testing.T) {
		s := newW5Stack(t)
		uploader := s.seedUser(t, "TEACHER", "GC 无文件教师", "t23_gc_nofile", nil).String()
		asset := uploadOld(t, s, uploader, "no-file.png")
		if err := os.Remove(asset.path); err != nil {
			t.Fatalf("remove stored file before sweep: %v", err)
		}

		result := gcSweep(t, s, grace, 200, false, clk)
		if result.Deleted != 1 || result.FileFailures != 0 {
			t.Fatalf("sweep = %+v, want 1 deleted / 0 file failures for an already-missing file", result)
		}
		if assetExists(t, s, asset.id) {
			t.Fatal("orphan row must be deleted even when its file is already gone")
		}
	})

	t.Run("file removal failure keeps the committed row deletion and never panics", func(t *testing.T) {
		s := newW5Stack(t)
		uploader := s.seedUser(t, "TEACHER", "GC 文件失败教师", "t23_gc_filefail", nil).String()
		asset := uploadOld(t, s, uploader, "blocked.png")

		// 用「非空目录」占住同样的 stored_name：imagestore.Remove 会失败（跨平台稳定），
		// 模拟文件删除失败；产品代码必须只记账、不把已提交的行删回滚。
		if err := os.Remove(asset.path); err != nil {
			t.Fatalf("remove stored file: %v", err)
		}
		if err := os.Mkdir(asset.path, 0o700); err != nil {
			t.Fatalf("create blocking directory: %v", err)
		}
		if err := os.WriteFile(filepath.Join(asset.path, "keep.txt"), []byte("x"), 0o600); err != nil {
			t.Fatalf("fill blocking directory: %v", err)
		}

		result := gcSweep(t, s, grace, 1, false, clk)
		if result.Deleted != 1 || result.FileFailures != 1 {
			t.Fatalf("sweep = %+v, want 1 deleted / 1 file failure", result)
		}
		if assetExists(t, s, asset.id) {
			t.Fatal("a file failure must not undo the committed row deletion")
		}
		if !fileExists(t, filepath.Join(asset.path, "keep.txt")) {
			t.Fatal("blocking directory should still exist (file removal failed as arranged)")
		}
		// 失败不影响后续 sweep：行已不存在，没有候选。
		if again := gcSweep(t, s, grace, 1, false, clk); again.Candidates != 0 {
			t.Fatalf("repeat sweep after file failure = %+v, want no candidates", again)
		}
	})
}
