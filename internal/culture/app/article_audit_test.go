package app

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"jufe-algo/internal/culture/internal/domain"
	"jufe-algo/internal/platform/audit"
	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/problem"
)

// fakeArticleRepo implements only the ArticleRepo calls the audited use cases
// make. The embedded interface keeps the untouched stubs out of the test.
type fakeArticleRepo struct {
	ArticleRepo
	created  domain.Article
	current  domain.Article
	archived int
}

func (r *fakeArticleRepo) Create(_ context.Context, article domain.Article) (domain.Article, error) {
	r.created = article
	return article, nil
}

func (r *fakeArticleRepo) GetForUpdate(_ context.Context, _ string) (domain.Article, error) {
	return r.current, nil
}

func (r *fakeArticleRepo) Archive(_ context.Context, _ string) (int64, error) {
	r.archived++
	return 1, nil
}

func (r *fakeArticleRepo) ClearHonorArticleRef(_ context.Context, _ string) (int64, error) {
	return 0, nil
}

// fakeTx runs the callback inline: unit tests need no database.
type fakeTx struct{}

func (fakeTx) WithTx(ctx context.Context, fn func(context.Context) error) error { return fn(ctx) }

// fakeIDs returns a fixed UUID so the audit target is predictable.
type fakeIDs struct{ id uuid.UUID }

func (f fakeIDs) New() (uuid.UUID, error) { return f.id, nil }

// fixedClock pins published_at for the direct-publish path.
type fixedClock struct{ now time.Time }

func (c fixedClock) Now() time.Time { return c.now }

// recordingWriter captures the entries audit.BestEffort emits.
type recordingWriter struct {
	mu      sync.Mutex
	entries []audit.Entry
}

func (w *recordingWriter) Write(_ context.Context, entry audit.Entry) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.entries = append(w.entries, entry)
	return nil
}

func (w *recordingWriter) snapshot() []audit.Entry {
	w.mu.Lock()
	defer w.mu.Unlock()
	out := make([]audit.Entry, len(w.entries))
	copy(out, w.entries)
	return out
}

func testLogger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// requireExactDetail decodes raw and requires exactly the want keys and values
// (detail is redacted by design; an unexpected key is a redaction regression).
func requireExactDetail(t *testing.T, raw json.RawMessage, want map[string]any) {
	t.Helper()
	var got map[string]any
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("decode detail %q: %v", raw, err)
	}
	if len(got) != len(want) {
		t.Fatalf("detail = %#v, want %#v", got, want)
	}
	for key, value := range want {
		if got[key] != value {
			t.Fatalf("detail[%q] = %#v, want %#v", key, got[key], value)
		}
	}
}

// TestCreateArticleDirectPublishAuditsExactlyOnce pins audit matrix §4.1 B1:
// staff direct publish writes one culture.article.publish_direct row whose
// detail carries the status enum and category only (never title/body).
func TestCreateArticleDirectPublishAuditsExactlyOnce(t *testing.T) {
	writer := &recordingWriter{}
	repo := &fakeArticleRepo{}
	articleID := uuid.New()
	service := NewService(Deps{
		Articles: repo, Audit: writer,
		Clock: fixedClock{now: time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC)},
		IDs:   fakeIDs{id: articleID}, Logger: testLogger(),
	})
	actor := Actor{UserID: uuid.NewString(), Role: authz.RoleTeacher, Name: "教师甲"}
	ctx := problem.WithTraceID(context.Background(), "trace-culture-publish")

	detail, err := service.CreateArticle(ctx, actor, CreateArticleInput{
		Category: domain.CategoryNews, Title: "社团新闻标题", ContentMD: "# 正文内容",
	})
	if err != nil {
		t.Fatalf("CreateArticle = %v, want nil", err)
	}
	if detail.Article.ID != articleID.String() || detail.Article.Status != domain.StatusPublished || detail.Article.PublishedAt == nil {
		t.Fatalf("created article = %+v, want a published article with id %s", detail.Article, articleID)
	}
	entries := writer.snapshot()
	if len(entries) != 1 {
		t.Fatalf("audit entries = %d, want exactly 1", len(entries))
	}
	entry := entries[0]
	if entry.Action != "culture.article.publish_direct" {
		t.Fatalf("action = %q, want culture.article.publish_direct", entry.Action)
	}
	if entry.TargetType != "culture_article" || entry.TargetID != articleID.String() {
		t.Fatalf("target = %s/%s, want culture_article/%s", entry.TargetType, entry.TargetID, articleID)
	}
	if entry.ActorID == nil || entry.ActorID.String() != actor.UserID || entry.ActorName != actor.Name || entry.ActorRole != string(actor.Role) {
		t.Fatalf("actor snapshot = %+v", entry)
	}
	if entry.RequestID != "trace-culture-publish" {
		t.Fatalf("request id = %q, want trace-culture-publish", entry.RequestID)
	}
	requireExactDetail(t, entry.Detail, map[string]any{"status": domain.StatusPublished, "category": domain.CategoryNews})
	for _, secret := range []string{"社团新闻标题", "正文内容"} {
		if strings.Contains(string(entry.Detail), secret) {
			t.Fatalf("audit detail leaks article content: %s", entry.Detail)
		}
	}
}

// TestCreateArticleStudentSubmissionIsNotAudited pins the other half of B1:
// a student submission stays self-service and writes no audit row.
func TestCreateArticleStudentSubmissionIsNotAudited(t *testing.T) {
	writer := &recordingWriter{}
	repo := &fakeArticleRepo{}
	service := NewService(Deps{
		Articles: repo, Audit: writer, Clock: fixedClock{now: time.Unix(1, 0).UTC()},
		IDs: fakeIDs{id: uuid.New()}, Logger: testLogger(),
	})
	actor := Actor{UserID: uuid.NewString(), Role: authz.RoleStudent, Name: "学生甲"}

	detail, err := service.CreateArticle(context.Background(), actor, CreateArticleInput{
		Category: domain.CategoryNote, Title: "投稿标题", ContentMD: "正文",
	})
	if err != nil {
		t.Fatalf("CreateArticle = %v, want nil", err)
	}
	if detail.Article.Status != domain.StatusPending || detail.Article.PublishedAt != nil {
		t.Fatalf("student article = %+v, want PENDING without published_at", detail.Article)
	}
	if entries := writer.snapshot(); len(entries) != 0 {
		t.Fatalf("audit entries = %d, want 0 for a student submission", len(entries))
	}
}

// TestDeleteArticleArchiveAuditsExactlyOnce pins audit matrix §4.1 B4: one
// culture.article.archive row with the status enum only.
func TestDeleteArticleArchiveAuditsExactlyOnce(t *testing.T) {
	writer := &recordingWriter{}
	articleID := uuid.NewString()
	repo := &fakeArticleRepo{current: domain.Article{
		ID: articleID, Category: domain.CategoryNews, Status: domain.StatusPublished,
		Title: "待归档标题", ContentMD: "待归档正文", AuthorID: uuid.NewString(),
	}}
	service := NewService(Deps{Articles: repo, Audit: writer, Tx: fakeTx{}, Logger: testLogger()})
	actor := Actor{UserID: uuid.NewString(), Role: authz.RoleTeacher, Name: "教师甲"}
	ctx := problem.WithTraceID(context.Background(), "trace-culture-archive")

	if err := service.DeleteArticle(ctx, actor, articleID); err != nil {
		t.Fatalf("DeleteArticle = %v, want nil", err)
	}
	if repo.archived != 1 {
		t.Fatalf("archive calls = %d, want 1", repo.archived)
	}
	entries := writer.snapshot()
	if len(entries) != 1 {
		t.Fatalf("audit entries = %d, want exactly 1", len(entries))
	}
	entry := entries[0]
	if entry.Action != "culture.article.archive" {
		t.Fatalf("action = %q, want culture.article.archive", entry.Action)
	}
	if entry.TargetType != "culture_article" || entry.TargetID != articleID {
		t.Fatalf("target = %s/%s, want culture_article/%s", entry.TargetType, entry.TargetID, articleID)
	}
	if entry.ActorID == nil || entry.ActorID.String() != actor.UserID || entry.ActorName != actor.Name || entry.ActorRole != string(actor.Role) {
		t.Fatalf("actor snapshot = %+v", entry)
	}
	if entry.RequestID != "trace-culture-archive" {
		t.Fatalf("request id = %q, want trace-culture-archive", entry.RequestID)
	}
	requireExactDetail(t, entry.Detail, map[string]any{"status": domain.StatusArchived})
	for _, secret := range []string{"待归档标题", "待归档正文"} {
		if strings.Contains(string(entry.Detail), secret) {
			t.Fatalf("audit detail leaks article content: %s", entry.Detail)
		}
	}
}
