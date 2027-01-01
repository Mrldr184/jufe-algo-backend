package app

// 独立验证（t6）· 文化文章硬删除（《文化与公告》 修订：归档 -> 物理删除）。
//
// 期望只来自契约与规则，不看实现细节：
//   - private.yaml#deleteCultureArticle：204 无响应体；400 confirm_title 缺失（strict
//     decoder）；401/403/404/422；**不声明 409**；confirm_title 必填、去首尾空白后比对；
//   - 《文化与公告》：同事务解绑荣誉引用、物理删行，likes/favorites 由 FK CASCADE，
//     资产与文件只在“零引用”时于提交后 best-effort 清理（事务内零文件 IO）。
//
// 这里只装配 Service + 内存端口：不触碰真 PG（L3 在 test/w5 的集成用例里）。

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"

	"jufe-algo/internal/culture/internal/domain"
	"jufe-algo/internal/platform/audit"
	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/problem"
)

// ── 端口替身 ────────────────────────────────────────────────────────────────

// hdArticleRepo records the two writes a hard delete performs and the order.
type hdArticleRepo struct {
	ArticleRepo
	current   domain.Article
	missing   bool
	getErr    error
	clearRows int64
	clearErr  error
	deleteErr error
	deletes   int
	calls     []string
}

func (r *hdArticleRepo) GetForUpdate(_ context.Context, _ string) (domain.Article, error) {
	r.calls = append(r.calls, "get_for_update")
	if r.getErr != nil {
		return domain.Article{}, r.getErr
	}
	if r.missing {
		return domain.Article{}, domain.NotFound("文章不存在")
	}
	return r.current, nil
}

func (r *hdArticleRepo) ClearHonorArticleRef(_ context.Context, _ string) (int64, error) {
	r.calls = append(r.calls, "clear_honor")
	if r.clearErr != nil {
		return 0, r.clearErr
	}
	return r.clearRows, nil
}

func (r *hdArticleRepo) Delete(_ context.Context, _ string) (int64, error) {
	r.calls = append(r.calls, "delete_row")
	if r.deleteErr != nil {
		return 0, r.deleteErr
	}
	r.deletes++
	r.missing = true // a second DELETE must 404, never replay a 204
	return 1, nil
}

// hdAssetRepo refuses to run while the fake transaction is open, which is how the
// “zero file IO inside a transaction” rule is observed without a database.
type hdAssetRepo struct {
	AssetRepo
	tx        *hdTx
	asset     domain.Asset
	refs      int
	refsErr   error
	getErr    error
	deleteErr error
	counts    int
	gets      int
	deletes   int
	violation string
}

func (r *hdAssetRepo) guard(method string) {
	if r.tx != nil && r.tx.open {
		r.violation = method
	}
}

func (r *hdAssetRepo) CountRefs(_ context.Context, _ string) (int, error) {
	r.guard("count_refs")
	r.counts++
	if r.refsErr != nil {
		return 0, r.refsErr
	}
	return r.refs, nil
}

func (r *hdAssetRepo) Get(_ context.Context, _ string) (domain.Asset, error) {
	r.guard("get_asset")
	r.gets++
	if r.getErr != nil {
		return domain.Asset{}, r.getErr
	}
	return r.asset, nil
}

func (r *hdAssetRepo) Delete(_ context.Context, _ string) (int64, error) {
	r.guard("delete_asset")
	r.deletes++
	if r.deleteErr != nil {
		return 0, r.deleteErr
	}
	return 1, nil
}

// hdTx runs the callback inline and exposes whether the transaction is open, so
// tests can prove the asset/file cleanup happens strictly after the commit.
type hdTx struct {
	open      bool
	commitErr error
	after     func()
}

func (x *hdTx) WithTx(ctx context.Context, fn func(context.Context) error) error {
	x.open = true
	err := fn(ctx)
	if x.after != nil {
		x.after()
	}
	x.open = false
	if err != nil {
		return err
	}
	return x.commitErr
}

// hdAuditSink captures the best-effort audit rows.
type hdAuditSink struct {
	mu      sync.Mutex
	entries []audit.Entry
}

func (s *hdAuditSink) Write(_ context.Context, entry audit.Entry) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.entries = append(s.entries, entry)
	return nil
}

func (s *hdAuditSink) snapshot() []audit.Entry {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]audit.Entry(nil), s.entries...)
}

func hdLogger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// ── 夹具 ────────────────────────────────────────────────────────────────────

// hardDeleteFixture is one service over the four ports plus a real upload dir.
type hardDeleteFixture struct {
	svc     *Service
	repo    *hdArticleRepo
	assets  *hdAssetRepo
	tx      *hdTx
	audit   *hdAuditSink
	dir     string
	article domain.Article
	actor   authz.Principal
}

func newHardDeleteFixture(t *testing.T, status string) *hardDeleteFixture {
	t.Helper()
	repo := &hdArticleRepo{}
	tx := &hdTx{}
	assets := &hdAssetRepo{tx: tx}
	sink := &hdAuditSink{}
	dir := t.TempDir()
	f := &hardDeleteFixture{repo: repo, assets: assets, tx: tx, audit: sink, dir: dir}
	f.article = domain.Article{
		ID: uuid.NewString(), Category: domain.CategoryNews, Status: status,
		Title: "社团新闻标题", ContentMD: "正文内容", AuthorID: uuid.NewString(),
	}
	repo.current = f.article
	f.actor = authz.Principal{UserID: f.article.AuthorID, Role: authz.RoleStudent, Name: "作者甲"}
	f.svc = NewService(Deps{
		Articles: repo, Assets: assets, Tx: tx, Audit: sink,
		Logger: hdLogger(), UploadDir: dir,
	})
	return f
}

// addCover attaches a cover asset id and writes its file on disk.
func (f *hardDeleteFixture) addCover(t *testing.T) string {
	t.Helper()
	assetID := uuid.NewString()
	stored := "0123456789abcdef0123456789abcdef.png"
	f.assets.asset = domain.Asset{ID: assetID, StoredName: stored, MIME: "image/png", SizeBytes: 3}
	f.article.CoverAssetID = &assetID
	f.repo.current = f.article
	if err := os.WriteFile(filepath.Join(f.dir, stored), []byte("png"), 0o600); err != nil {
		t.Fatalf("seed cover file: %v", err)
	}
	return stored
}

func (f *hardDeleteFixture) coverFileExists(stored string) bool {
	_, err := os.Stat(filepath.Join(f.dir, stored))
	return err == nil
}

// requireBoundary asserts one *problem.Error status+code.
func requireBoundary(t *testing.T, err error, wantStatus int, wantCode string) {
	t.Helper()
	if err == nil {
		t.Fatalf("error = nil, want %d/%s", wantStatus, wantCode)
	}
	boundary := problem.AsError(err)
	if boundary == nil {
		t.Fatalf("error %v is not a boundary problem; want %d/%s", err, wantStatus, wantCode)
	}
	if boundary.Status != wantStatus || boundary.Code != wantCode {
		t.Fatalf("problem = %d/%s (%s), want %d/%s", boundary.Status, boundary.Code, boundary.Detail, wantStatus, wantCode)
	}
}

func requireNoAudit(t *testing.T, sink *hdAuditSink) {
	t.Helper()
	if entries := sink.snapshot(); len(entries) != 0 {
		t.Fatalf("audit entries = %d, want 0: %+v", len(entries), entries)
	}
}

// ── L1：任何状态都可删（不再有 409/归档规则）─────────────────────────────────

func TestHardDeleteAnyStatus(t *testing.T) {
	for _, status := range []string{
		domain.StatusDraft, domain.StatusPending, domain.StatusRejected,
		domain.StatusPublished, domain.StatusArchived,
	} {
		t.Run(status, func(t *testing.T) {
			f := newHardDeleteFixture(t, status)
			if err := f.svc.DeleteArticle(context.Background(), f.actor, f.article.ID, f.article.Title); err != nil {
				t.Fatalf("DeleteArticle(%s) = %v, want nil (every status is deletable)", status, err)
			}
			if f.repo.deletes != 1 {
				t.Fatalf("delete rows = %d, want 1", f.repo.deletes)
			}
			// 旧的 PUBLISHED->ARCHIVED 状态机不再存在：删除从不返回 409。
			// 一次成功删除恰好一条审计（detail 由 TestHardDeleteAuditDigest 锁）。
			if entries := f.audit.snapshot(); len(entries) != 1 {
				t.Fatalf("audit rows = %d, want exactly 1", len(entries))
			}
		})
	}
}

// ── L2：权限矩阵（作者 / staff / 其他学生）─────────────────────────────────

func TestHardDeletePermissionMatrix(t *testing.T) {
	other := uuid.NewString()
	staffRoles := []authz.Role{authz.RoleAssistant, authz.RoleTeacher, authz.RoleAdmin}

	t.Run("author-student-can-delete-own", func(t *testing.T) {
		f := newHardDeleteFixture(t, domain.StatusPublished)
		if err := f.svc.DeleteArticle(context.Background(), f.actor, f.article.ID, f.article.Title); err != nil {
			t.Fatalf("author delete = %v, want nil", err)
		}
		if f.repo.deletes != 1 {
			t.Fatalf("delete rows = %d, want 1", f.repo.deletes)
		}
	})

	for _, role := range staffRoles {
		t.Run("staff-"+string(role)+"-can-delete-others", func(t *testing.T) {
			f := newHardDeleteFixture(t, domain.StatusPending)
			actor := authz.Principal{UserID: other, Role: role, Name: "教职工甲"}
			if err := f.svc.DeleteArticle(context.Background(), actor, f.article.ID, f.article.Title); err != nil {
				t.Fatalf("staff delete = %v, want nil", err)
			}
			if f.repo.deletes != 1 {
				t.Fatalf("delete rows = %d, want 1", f.repo.deletes)
			}
		})
	}

	t.Run("other-student-is-forbidden", func(t *testing.T) {
		f := newHardDeleteFixture(t, domain.StatusPublished)
		stored := f.addCover(t)
		actor := authz.Principal{UserID: other, Role: authz.RoleStudent, Name: "学生乙"}
		err := f.svc.DeleteArticle(context.Background(), actor, f.article.ID, f.article.Title)
		requireBoundary(t, err, 403, problem.PermissionDenied)
		if f.repo.deletes != 0 {
			t.Fatalf("delete rows = %d, want 0 (403 must not touch the row)", f.repo.deletes)
		}
		if f.assets.deletes != 0 || f.assets.gets != 0 {
			t.Fatalf("asset cleanup touched assets on a 403: %+v", f.assets)
		}
		if !f.coverFileExists(stored) {
			t.Fatal("403 removed the cover file")
		}
		requireNoAudit(t, f.audit)
	})

	// 鉴权先于标题比对：无权者即使 confirm_title 错误也只得到 403，不会泄露
	// “标题是否匹配”（private.yaml deleteCultureArticle description）。
	t.Run("authorization-precedes-title-check", func(t *testing.T) {
		f := newHardDeleteFixture(t, domain.StatusPublished)
		actor := authz.Principal{UserID: other, Role: authz.RoleStudent, Name: "学生乙"}
		err := f.svc.DeleteArticle(context.Background(), actor, f.article.ID, "完全错误的标题")
		requireBoundary(t, err, 403, problem.PermissionDenied)
		if f.repo.deletes != 0 {
			t.Fatalf("delete rows = %d, want 0", f.repo.deletes)
		}
	})
}

// ── L1/L2：confirm_title 二次确认（422，去首尾空白后完全一致）──────────────

func TestHardDeleteConfirmTitle(t *testing.T) {
	cases := []struct {
		name    string
		confirm string
		wantErr bool
	}{
		{"exact-title", "社团新闻标题", false},
		{"surrounding-whitespace-is-trimmed", "  社团新闻标题\t", false},
		{"wrong-title", "社团新闻标题2", true},
		{"case-differs", "社团新闻标题 ", false}, // trailing space only -> trimmed to exact
		{"empty", "", true},
		{"only-whitespace", "   ", true},
		{"title-prefix", "社团新闻", true},
		{"title-with-extra-suffix", "社团新闻标题（副本）", true},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			f := newHardDeleteFixture(t, domain.StatusPublished)
			err := f.svc.DeleteArticle(context.Background(), f.actor, f.article.ID, testCase.confirm)
			if !testCase.wantErr {
				if err != nil {
					t.Fatalf("DeleteArticle = %v, want nil", err)
				}
				if f.repo.deletes != 1 {
					t.Fatalf("delete rows = %d, want 1", f.repo.deletes)
				}
				return
			}
			requireBoundary(t, err, 422, problem.Unprocessable)
			if f.repo.deletes != 0 {
				t.Fatalf("delete rows = %d, want 0 (a 422 must not delete)", f.repo.deletes)
			}
			requireNoAudit(t, f.audit)
		})
	}

	// 大小写敏感：标题是中文，这里用英文标题单独验证不忽略大小写。
	t.Run("case-sensitive", func(t *testing.T) {
		f := newHardDeleteFixture(t, domain.StatusPublished)
		f.article.Title = "JUFE Weekly"
		f.repo.current = f.article
		if err := f.svc.DeleteArticle(context.Background(), f.actor, f.article.ID, "jufe weekly"); err == nil {
			t.Fatal("a case-different confirm_title was accepted")
		} else {
			requireBoundary(t, err, 422, problem.Unprocessable)
		}
	})
}

// ── L2：硬删除语义（行删除、重复删 404、不幂等 204）────────────────────────

func TestHardDeleteIsNotIdempotent(t *testing.T) {
	f := newHardDeleteFixture(t, domain.StatusPublished)
	ctx := context.Background()
	if err := f.svc.DeleteArticle(ctx, f.actor, f.article.ID, f.article.Title); err != nil {
		t.Fatalf("first delete = %v, want nil", err)
	}
	if f.repo.deletes != 1 {
		t.Fatalf("delete rows after first call = %d, want 1", f.repo.deletes)
	}
	entries := f.audit.snapshot()
	if len(entries) != 1 {
		t.Fatalf("audit rows after first delete = %d, want 1", len(entries))
	}
	// 重复删除同一 id：行已不存在 -> 404 NOT_FOUND（不是 204 幂等、也不是 409）。
	err := f.svc.DeleteArticle(ctx, f.actor, f.article.ID, f.article.Title)
	requireBoundary(t, err, 404, problem.NotFound)
	if f.repo.deletes != 1 {
		t.Fatalf("delete rows after replay = %d, want 1 (no second delete)", f.repo.deletes)
	}
	if rows := f.audit.snapshot(); len(rows) != 1 {
		t.Fatalf("audit rows after 404 = %d, want 1 (404 writes no audit)", len(rows))
	}
}

func TestHardDeleteMissingArticleIs404(t *testing.T) {
	f := newHardDeleteFixture(t, domain.StatusPublished)
	f.repo.missing = true
	err := f.svc.DeleteArticle(context.Background(), f.actor, f.article.ID, f.article.Title)
	requireBoundary(t, err, 404, problem.NotFound)
	requireNoAudit(t, f.audit)
	if f.repo.deletes != 0 {
		t.Fatalf("delete rows = %d, want 0", f.repo.deletes)
	}
}

// ── L2：荣誉墙解绑（同事务、先解绑后删行、条目保留）────────────────────────

func TestHardDeleteClearsHonorReference(t *testing.T) {
	t.Run("honor-linked-row-is-detached-first", func(t *testing.T) {
		f := newHardDeleteFixture(t, domain.StatusPublished)
		f.repo.clearRows = 2
		if err := f.svc.DeleteArticle(context.Background(), f.actor, f.article.ID, f.article.Title); err != nil {
			t.Fatalf("DeleteArticle = %v, want nil", err)
		}
		if want := []string{"get_for_update", "clear_honor", "delete_row"}; strings.Join(f.repo.calls, ",") != strings.Join(want, ",") {
			t.Fatalf("repo calls = %v, want %v (honor detach must precede the row delete)", f.repo.calls, want)
		}
		entries := f.audit.snapshot()
		if len(entries) != 1 {
			t.Fatalf("audit rows = %d, want 1", len(entries))
		}
		var detail struct {
			Status      string   `json:"status"`
			AssetIDs    []string `json:"asset_ids"`
			HadHonorRef bool     `json:"had_honor_ref"`
		}
		if err := json.Unmarshal(entries[0].Detail, &detail); err != nil {
			t.Fatalf("audit detail: %v", err)
		}
		if !detail.HadHonorRef {
			t.Fatalf("had_honor_ref = false, want true; detail=%s", entries[0].Detail)
		}
	})

	t.Run("no-honor-row", func(t *testing.T) {
		f := newHardDeleteFixture(t, domain.StatusArchived)
		if err := f.svc.DeleteArticle(context.Background(), f.actor, f.article.ID, f.article.Title); err != nil {
			t.Fatalf("DeleteArticle = %v, want nil", err)
		}
		entries := f.audit.snapshot()
		if len(entries) != 1 {
			t.Fatalf("audit rows = %d, want 1", len(entries))
		}
		if !strings.Contains(string(entries[0].Detail), `"had_honor_ref":false`) {
			t.Fatalf("detail = %s, want had_honor_ref=false", entries[0].Detail)
		}
	})

	t.Run("detach-failure-aborts-the-delete", func(t *testing.T) {
		f := newHardDeleteFixture(t, domain.StatusPublished)
		f.repo.clearErr = fmt.Errorf("boom: clear honor")
		err := f.svc.DeleteArticle(context.Background(), f.actor, f.article.ID, f.article.Title)
		if err == nil || !strings.Contains(err.Error(), "clear honor") {
			t.Fatalf("error = %v, want the detach failure", err)
		}
		if f.repo.deletes != 0 {
			t.Fatalf("delete rows = %d, want 0", f.repo.deletes)
		}
		requireNoAudit(t, f.audit)
	})
}

// ── L2：封面资产清理（零引用才删，提交后 best-effort，不改变 204）──────────

func TestHardDeleteDropsOrphanCoverAsset(t *testing.T) {
	t.Run("zero-refs-deletes-row-and-file-after-commit", func(t *testing.T) {
		f := newHardDeleteFixture(t, domain.StatusPublished)
		stored := f.addCover(t)
		f.assets.refs = 0

		if err := f.svc.DeleteArticle(context.Background(), f.actor, f.article.ID, f.article.Title); err != nil {
			t.Fatalf("DeleteArticle = %v, want nil", err)
		}
		if f.assets.violation != "" {
			t.Fatalf("asset IO %q ran inside the transaction (《文化与公告》 forbids file IO in a tx)", f.assets.violation)
		}
		if f.assets.deletes != 1 {
			t.Fatalf("asset row deletes = %d, want 1 (zero references)", f.assets.deletes)
		}
		if f.coverFileExists(stored) {
			t.Fatal("orphan cover file still exists after a successful delete")
		}
		entries := f.audit.snapshot()
		if len(entries) != 1 {
			t.Fatalf("audit rows = %d, want 1", len(entries))
		}
		var detail struct {
			AssetIDs []string `json:"asset_ids"`
		}
		if err := json.Unmarshal(entries[0].Detail, &detail); err != nil {
			t.Fatalf("audit detail: %v", err)
		}
		if len(detail.AssetIDs) != 1 || detail.AssetIDs[0] != f.assets.asset.ID {
			t.Fatalf("audit asset_ids = %v, want [%s]", detail.AssetIDs, f.assets.asset.ID)
		}
	})

	t.Run("referenced-asset-is-kept", func(t *testing.T) {
		f := newHardDeleteFixture(t, domain.StatusPublished)
		stored := f.addCover(t)
		f.assets.refs = 1 // e.g. a honor certificate points at the same asset

		if err := f.svc.DeleteArticle(context.Background(), f.actor, f.article.ID, f.article.Title); err != nil {
			t.Fatalf("DeleteArticle = %v, want nil", err)
		}
		if f.assets.deletes != 0 || f.assets.gets != 0 {
			t.Fatalf("referenced asset was touched: gets=%d deletes=%d", f.assets.gets, f.assets.deletes)
		}
		if !f.coverFileExists(stored) {
			t.Fatal("a still-referenced asset file was removed")
		}
	})

	t.Run("no-cover-is-a-noop", func(t *testing.T) {
		f := newHardDeleteFixture(t, domain.StatusPublished)
		if err := f.svc.DeleteArticle(context.Background(), f.actor, f.article.ID, f.article.Title); err != nil {
			t.Fatalf("DeleteArticle = %v, want nil", err)
		}
		if f.assets.counts != 0 || f.assets.gets != 0 || f.assets.deletes != 0 {
			t.Fatalf("asset port touched without a cover: %+v", f.assets)
		}
	})

	t.Run("cleanup-failures-never-turn-204-into-an-error", func(t *testing.T) {
		cases := []struct {
			name  string
			setup func(*hardDeleteFixture)
			// wantFile reports whether the file is expected to survive.
			wantFile bool
		}{
			{"count-refs-fails", func(f *hardDeleteFixture) { f.assets.refsErr = fmt.Errorf("boom: count") }, true},
			{"asset-row-gone", func(f *hardDeleteFixture) { f.assets.getErr = domain.NotFound("资产不存在") }, true},
			{"asset-row-delete-fails", func(f *hardDeleteFixture) { f.assets.deleteErr = fmt.Errorf("boom: delete") }, true},
		}
		for _, testCase := range cases {
			t.Run(testCase.name, func(t *testing.T) {
				f := newHardDeleteFixture(t, domain.StatusPublished)
				stored := f.addCover(t)
				testCase.setup(f)
				if err := f.svc.DeleteArticle(context.Background(), f.actor, f.article.ID, f.article.Title); err != nil {
					t.Fatalf("DeleteArticle = %v, want nil (asset cleanup is best-effort)", err)
				}
				if got := f.coverFileExists(stored); got != testCase.wantFile {
					t.Fatalf("cover file exists = %v, want %v", got, testCase.wantFile)
				}
				if rows := f.audit.snapshot(); len(rows) != 1 {
					t.Fatalf("audit rows = %d, want 1 (a failed cleanup still counts as deleted)", len(rows))
				}
			})
		}
	})

	t.Run("missing-file-is-idempotent", func(t *testing.T) {
		f := newHardDeleteFixture(t, domain.StatusPublished)
		assetID := uuid.NewString()
		f.assets.asset = domain.Asset{ID: assetID, StoredName: "0123456789abcdef0123456789abcdef.png"}
		f.article.CoverAssetID = &assetID
		f.repo.current = f.article // the file is already gone

		if err := f.svc.DeleteArticle(context.Background(), f.actor, f.article.ID, f.article.Title); err != nil {
			t.Fatalf("DeleteArticle = %v, want nil (imagestore.Remove is idempotent)", err)
		}
		if f.assets.deletes != 1 {
			t.Fatalf("asset row deletes = %d, want 1", f.assets.deletes)
		}
	})
}

// ── L2：回滚语义（行删失败 / 提交失败都不清资产、不写审计）────────────────

func TestHardDeleteRollback(t *testing.T) {
	t.Run("row-delete-failure", func(t *testing.T) {
		f := newHardDeleteFixture(t, domain.StatusPublished)
		stored := f.addCover(t)
		f.repo.deleteErr = fmt.Errorf("boom: delete row")
		err := f.svc.DeleteArticle(context.Background(), f.actor, f.article.ID, f.article.Title)
		if err == nil || !strings.Contains(err.Error(), "delete row") {
			t.Fatalf("error = %v, want the row delete failure", err)
		}
		if f.assets.deletes != 0 || f.assets.gets != 0 || f.assets.counts != 0 {
			t.Fatalf("asset cleanup ran on a rolled-back delete: %+v", f.assets)
		}
		if !f.coverFileExists(stored) {
			t.Fatal("a rolled-back delete removed the cover file")
		}
		requireNoAudit(t, f.audit)
	})

	t.Run("commit-failure", func(t *testing.T) {
		f := newHardDeleteFixture(t, domain.StatusPublished)
		stored := f.addCover(t)
		f.tx.commitErr = fmt.Errorf("boom: commit")
		err := f.svc.DeleteArticle(context.Background(), f.actor, f.article.ID, f.article.Title)
		if err == nil {
			t.Fatal("a failed commit was reported as success")
		}
		if f.assets.deletes != 0 {
			t.Fatalf("asset row deletes = %d, want 0 after a failed commit", f.assets.deletes)
		}
		if !f.coverFileExists(stored) {
			t.Fatal("a failed commit removed the cover file")
		}
		requireNoAudit(t, f.audit)
	})
}

// ── L1/L2：文件 IO 必须在事务外 ─────────────────────────────────────────────

func TestHardDeleteFileIOHappensAfterCommit(t *testing.T) {
	f := newHardDeleteFixture(t, domain.StatusPublished)
	stored := f.addCover(t)
	var fileDuringTx bool
	f.tx.after = func() { fileDuringTx = f.coverFileExists(stored) }
	if err := f.svc.DeleteArticle(context.Background(), f.actor, f.article.ID, f.article.Title); err != nil {
		t.Fatalf("DeleteArticle = %v, want nil", err)
	}
	if !fileDuringTx {
		t.Fatal("the cover file disappeared while the transaction was still open")
	}
	if f.coverFileExists(stored) {
		t.Fatal("the cover file survived the committed delete")
	}
	if f.assets.violation != "" {
		t.Fatalf("asset IO %q ran inside the transaction", f.assets.violation)
	}
}

// ── L2：审计恰好一条、detail 脱敏 ──────────────────────────────────────────

func TestHardDeleteAuditDigest(t *testing.T) {
	f := newHardDeleteFixture(t, domain.StatusRejected)
	stored := f.addCover(t)
	f.repo.clearRows = 1
	ctx := problem.WithTraceID(context.Background(), "trace-t6-hard-delete")
	if err := f.svc.DeleteArticle(ctx, f.actor, f.article.ID, f.article.Title); err != nil {
		t.Fatalf("DeleteArticle = %v, want nil", err)
	}
	_ = stored
	entries := f.audit.snapshot()
	if len(entries) != 1 {
		t.Fatalf("audit rows = %d, want exactly 1", len(entries))
	}
	entry := entries[0]
	if entry.Action != "culture.article.delete" {
		t.Fatalf("action = %q, want culture.article.delete", entry.Action)
	}
	if entry.TargetType != "culture_article" || entry.TargetID != f.article.ID {
		t.Fatalf("target = %s/%s, want culture_article/%s", entry.TargetType, entry.TargetID, f.article.ID)
	}
	if entry.RequestID != "trace-t6-hard-delete" {
		t.Fatalf("request id = %q", entry.RequestID)
	}
	var detail map[string]any
	if err := json.Unmarshal(entry.Detail, &detail); err != nil {
		t.Fatalf("audit detail is not JSON: %v", err)
	}
	if len(detail) != 3 {
		t.Fatalf("detail keys = %v, want exactly status/asset_ids/had_honor_ref", detail)
	}
	if detail["status"] != domain.StatusRejected {
		t.Fatalf("detail.status = %v, want %s", detail["status"], domain.StatusRejected)
	}
	if detail["had_honor_ref"] != true {
		t.Fatalf("detail.had_honor_ref = %v, want true", detail["had_honor_ref"])
	}
	for _, secret := range []string{f.article.Title, f.article.ContentMD} {
		if strings.Contains(string(entry.Detail), secret) {
			t.Fatalf("audit detail leaks article content %q: %s", secret, entry.Detail)
		}
	}
}
