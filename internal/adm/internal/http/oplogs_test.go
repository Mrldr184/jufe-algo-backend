package http_test

import (
	"context"
	"encoding/json"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	privateapi "jufe-algo/api/gen/go/private"
	admapp "jufe-algo/internal/adm/app"
	"jufe-algo/internal/platform/httpkit"
)

func TestGetOperationLogsAdminPage(t *testing.T) {
	fx, ctx := newAdminFixture()
	rows := []admapp.OperationLog{
		{
			ID: uuid.New(), ActorName: "管理员甲", Action: "admin.class.create",
			Detail: json.RawMessage(`{"count":2,"key":"x"}`), CreatedAt: fixedNow,
		},
		{ID: uuid.New(), ActorName: "管理员甲", Action: "admin.class.update", CreatedAt: fixedNow.Add(-time.Minute)},
		{ID: uuid.New(), ActorName: "管理员甲", Action: "admin.class.delete", CreatedAt: fixedNow.Add(-2 * time.Minute)},
	}
	fx.logs.rows = rows
	limit := privateapi.Limit(2)

	resp, err := fx.handler.GetOperationLogs(ctx, privateapi.GetOperationLogsRequestObject{
		Params: privateapi.GetOperationLogsParams{Limit: &limit},
	})
	if err != nil {
		t.Fatalf("GetOperationLogs = %v, want nil", err)
	}
	page, ok := resp.(privateapi.GetOperationLogs200JSONResponse)
	if !ok {
		t.Fatalf("response type = %T, want GetOperationLogs200JSONResponse", resp)
	}
	if len(page.Items) != 2 {
		t.Fatalf("items = %d, want 2", len(page.Items))
	}
	if fx.logs.filter.PageSize != 3 {
		t.Fatalf("repo page size = %d, want 3", fx.logs.filter.PageSize)
	}
	if page.Next == nil || *page.Next == "" {
		t.Fatal("next link = nil, want a continuation link")
	}
	if !strings.Contains(page.Self, "/api/operation-logs?") || page.First == "" {
		t.Fatalf("page links incomplete: self=%q first=%q", page.Self, page.First)
	}
	if page.Last != "" || page.Prev != nil {
		t.Fatalf("forward-only keyset prev/last = %v/%q, want nil/empty string", page.Prev, page.Last)
	}
	if got := page.Items[0].Detail["count"]; got != float64(2) {
		t.Fatalf("detail count = %#v, want 2", got)
	}
}

func TestGetOperationLogsPreservesFiltersInLinks(t *testing.T) {
	fx, ctx := newAdminFixture()
	actorID := uuid.New()
	action := "admin.system_config.update"
	targetType := "system_config"
	targetID := "register.invite_code.teacher"
	from := fixedNow.Add(-time.Hour)
	to := fixedNow

	resp, err := fx.handler.GetOperationLogs(ctx, privateapi.GetOperationLogsRequestObject{
		Params: privateapi.GetOperationLogsParams{
			ActorId: &actorID, Action: &action, TargetType: &targetType,
			TargetId: &targetID, From: &from, To: &to,
		},
	})
	if err != nil {
		t.Fatalf("GetOperationLogs = %v, want nil", err)
	}
	page := resp.(privateapi.GetOperationLogs200JSONResponse)
	filter := fx.logs.filter
	if filter.ActorID == nil || *filter.ActorID != actorID {
		t.Fatalf("actor filter = %v", filter.ActorID)
	}
	if filter.Action != action || filter.TargetType != targetType || filter.TargetID != targetID {
		t.Fatalf("filters = %+v", filter)
	}
	if filter.From == nil || filter.To == nil || !filter.From.Equal(from) || !filter.To.Equal(to) {
		t.Fatalf("time filters = %+v", filter)
	}
	for _, want := range []string{"actor_id=", "action=", "target_type=", "target_id=", "from=", "to="} {
		if !strings.Contains(page.Self, want) {
			t.Fatalf("self link %q lost filter %q", page.Self, want)
		}
	}
}

func TestGetOperationLogsCursorRoundTrip(t *testing.T) {
	fx, ctx := newAdminFixture()
	fx.logs.rows = []admapp.OperationLog{
		{ID: uuid.New(), Action: "admin.class.create", CreatedAt: fixedNow},
		{ID: uuid.New(), Action: "admin.class.update", CreatedAt: fixedNow.Add(-time.Minute)},
		{ID: uuid.New(), Action: "admin.class.delete", CreatedAt: fixedNow.Add(-2 * time.Minute)},
	}
	limit := privateapi.Limit(2)
	resp, err := fx.handler.GetOperationLogs(ctx, privateapi.GetOperationLogsRequestObject{
		Params: privateapi.GetOperationLogsParams{Limit: &limit},
	})
	if err != nil {
		t.Fatalf("first page = %v", err)
	}
	first := resp.(privateapi.GetOperationLogs200JSONResponse)
	if first.Next == nil {
		t.Fatal("first page has no next link")
	}
	// The next link carries the cursor; a second request must narrow the query.
	second := strings.TrimPrefix(*first.Next, "/api/operation-logs?")
	var cursor string
	for _, pair := range strings.Split(second, "&") {
		if strings.HasPrefix(pair, "cursor=") {
			cursor = strings.TrimPrefix(pair, "cursor=")
		}
	}
	if cursor == "" {
		t.Fatalf("next link has no cursor parameter: %q", *first.Next)
	}
	if _, err := fx.handler.GetOperationLogs(ctx, privateapi.GetOperationLogsRequestObject{
		Params: privateapi.GetOperationLogsParams{Cursor: &cursor},
	}); err != nil {
		t.Fatalf("second page = %v", err)
	}
	if fx.logs.filter.BeforeID == nil || *fx.logs.filter.BeforeID != fx.logs.rows[1].ID {
		t.Fatalf("decoded cursor before id = %v, want %s", fx.logs.filter.BeforeID, fx.logs.rows[1].ID)
	}
	if fx.logs.filter.BeforeCreatedAt == nil || !fx.logs.filter.BeforeCreatedAt.Equal(fx.logs.rows[1].CreatedAt) {
		t.Fatalf("decoded cursor created_at = %v", fx.logs.filter.BeforeCreatedAt)
	}
}

func TestGetOperationLogsRejectsBadCursor(t *testing.T) {
	fx, ctx := newAdminFixture()
	tampered, err := httpkit.EncodeCursor("not-a-cursor-key", fixedNow.Add(time.Hour))
	if err != nil {
		t.Fatalf("encode cursor: %v", err)
	}
	badTime, err := httpkit.EncodeCursor("not-a-time|"+uuid.NewString(), fixedNow.Add(time.Hour))
	if err != nil {
		t.Fatalf("encode bad-time cursor: %v", err)
	}
	for _, cursor := range []string{"@@not-base64@@", tampered, badTime} {
		value := cursor
		_, err := fx.handler.GetOperationLogs(ctx, privateapi.GetOperationLogsRequestObject{
			Params: privateapi.GetOperationLogsParams{Cursor: &value},
		})
		requireProblemStatus(t, err, 400)
	}
}

func TestGetOperationLogsRejectsInvalidLimit(t *testing.T) {
	fx, ctx := newAdminFixture()
	limit := privateapi.Limit(101)
	_, err := fx.handler.GetOperationLogs(ctx, privateapi.GetOperationLogsRequestObject{
		Params: privateapi.GetOperationLogsParams{Limit: &limit},
	})
	requireProblemStatus(t, err, 400)
}

func TestGetOperationLogsRejectsInvalidRange(t *testing.T) {
	fx, ctx := newAdminFixture()
	from := fixedNow
	to := fixedNow
	_, err := fx.handler.GetOperationLogs(ctx, privateapi.GetOperationLogsRequestObject{
		Params: privateapi.GetOperationLogsParams{From: &from, To: &to},
	})
	requireProblemStatus(t, err, 400)
}

func TestGetOperationLogsRequiresAdmin(t *testing.T) {
	limit := privateapi.Limit(10)
	for _, role := range []string{"STUDENT", "ASSISTANT", "TEACHER"} {
		t.Run(role, func(t *testing.T) {
			fx := newFixture(uuid.NewString(), role)
			_, err := fx.handler.GetOperationLogs(fx.ctx, privateapi.GetOperationLogsRequestObject{
				Params: privateapi.GetOperationLogsParams{Limit: &limit},
			})
			requireProblemStatus(t, err, 403)
		})
	}
}

func TestGetOperationLogsRequiresSession(t *testing.T) {
	fx := newFixture("", "")
	_, err := fx.handler.GetOperationLogs(context.Background(), privateapi.GetOperationLogsRequestObject{})
	requireProblemStatus(t, err, 401)
}

func TestGetOperationLogsActorFilterAndTargetName(t *testing.T) {
	fx, ctx := newAdminFixture()
	actorID := uuid.New()
	targetID := uuid.New()
	fx.users.searchRows = []admapp.UserSummary{{ID: actorID.String(), Username: "alice", Name: "张三"}}
	fx.users.summaries[targetID.String()] = admapp.UserSummary{ID: targetID.String(), Username: "bob", Name: "李四"}
	targetTypeUser, targetTypeClass := "user", "class"
	targetUser, targetClass := targetID.String(), "class-1"
	fx.logs.rows = []admapp.OperationLog{
		{ID: uuid.New(), ActorID: &actorID, ActorName: "旧快照", Action: "task.update",
			TargetType: &targetTypeUser, TargetID: &targetUser, CreatedAt: fixedNow},
		{ID: uuid.New(), Action: "admin.class.create", TargetType: &targetTypeClass,
			TargetID: &targetClass, CreatedAt: fixedNow.Add(-time.Minute)},
	}
	limit := privateapi.Limit(1)
	actor := " alice "
	resp, err := fx.handler.GetOperationLogs(ctx, privateapi.GetOperationLogsRequestObject{
		Params: privateapi.GetOperationLogsParams{Limit: &limit, Actor: &actor},
	})
	if err != nil {
		t.Fatalf("GetOperationLogs = %v", err)
	}
	page := resp.(privateapi.GetOperationLogs200JSONResponse)
	if fx.users.lastSearch != "alice" || len(fx.logs.filter.ActorIDs) != 1 || fx.logs.filter.ActorIDs[0] != actorID {
		t.Fatalf("actor keyword wiring: search=%q filter=%v, want alice/[%s]", fx.users.lastSearch, fx.logs.filter.ActorIDs, actorID)
	}
	if len(page.Items) != 1 {
		t.Fatalf("items = %d, want 1", len(page.Items))
	}
	item := page.Items[0]
	if item.ActorName != "旧快照" || item.TargetId == nil || *item.TargetId != targetID.String() {
		t.Fatalf("actor_name/target_id changed: %+v", item)
	}
	if item.TargetName == nil || *item.TargetName != "李四" {
		t.Fatalf("target_name = %v, want 李四", item.TargetName)
	}
	if page.Next == nil {
		t.Fatal("next = nil, want continuation URL")
	}
	parsed, err := url.Parse(*page.Next)
	if err != nil || parsed.Query().Get("actor") != "alice" || parsed.Query().Get("limit") != "1" {
		t.Fatalf("next = %q (%v), want actor=alice and limit=1 preserved", *page.Next, err)
	}
}

func TestGetOperationLogsActorFilterValidationAndEmpty(t *testing.T) {
	fx, ctx := newAdminFixture()
	for _, keyword := range []string{strings.Repeat("张", 65), "张\n三"} {
		actor := keyword
		_, err := fx.handler.GetOperationLogs(ctx, privateapi.GetOperationLogsRequestObject{
			Params: privateapi.GetOperationLogsParams{Actor: &actor},
		})
		requireProblemStatus(t, err, 400)
	}
	fx.users.searchRows = nil
	fx.logs.rows = []admapp.OperationLog{{ID: uuid.New(), ActorName: "x", Action: "a", CreatedAt: fixedNow}}
	actor := "nobody"
	resp, err := fx.handler.GetOperationLogs(ctx, privateapi.GetOperationLogsRequestObject{
		Params: privateapi.GetOperationLogsParams{Actor: &actor},
	})
	if err != nil {
		t.Fatalf("GetOperationLogs unknown actor: %v", err)
	}
	page := resp.(privateapi.GetOperationLogs200JSONResponse)
	if len(page.Items) != 0 || page.Next != nil {
		t.Fatalf("unknown actor page = %+v, want empty items and next=null", page)
	}
}
