package http

// GET /api/contests/{id}/matrix handler tests: session wiring, contract mapping
// and null official ranks (08 §2.16-3). No database and no network.

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"

	privateapi "jufe-algo/api/gen/go/private"
	"jufe-algo/internal/oji/app"
	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/problem"
)

type fakeSessions struct{ userID string }

func (f fakeSessions) UserID(context.Context) string { return f.userID }

type fakeRoles struct{}

func (fakeRoles) Principal(_ context.Context, userID string) (authz.Principal, error) {
	if userID == "" {
		return authz.Principal{}, problem.ErrUnauthenticated("请先登录。")
	}
	return authz.Principal{UserID: userID, Role: authz.RoleStudent}, nil
}

type fakeMatrixUseCase struct {
	view       app.ContestMatrix
	err        error
	gotActor   authz.Principal
	gotContest string
}

func (f *fakeMatrixUseCase) Get(_ context.Context, actor authz.Principal, contestID string) (app.ContestMatrix, error) {
	f.gotActor, f.gotContest = actor, contestID
	return f.view, f.err
}

func testMatrix() app.ContestMatrix {
	className := "软件2401"
	rank := 5
	return app.ContestMatrix{
		ContestID: "0192f0c4-7a3b-7c4d-8e9f-000000000010", Platform: app.PlatformCodeforces,
		Problems: []app.ContestMatrixProblem{
			{Key: "1900-A", Name: "A", ACCount: 2},
			{Key: "1900-B", ACCount: 1},
		},
		Rows: []app.ContestMatrixRow{
			{UserID: "0192f0c4-7a3b-7c4d-8e9f-000000000001", Username: "alice",
				Name: "Alice", ClassName: &className, ACCount: 2, Rank: 1, OfficialRank: &rank},
			{UserID: "0192f0c4-7a3b-7c4d-8e9f-000000000002", Username: "bob",
				Name: "Bob", ACCount: 1, Rank: 2},
		},
		OfficialRankAvailable: true,
		GeneratedAt:           time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC),
	}
}

func TestGetContestMatrixRequiresSession(t *testing.T) {
	handler := NewMatrixHandler(fakeSessions{}, fakeRoles{}, &fakeMatrixUseCase{view: testMatrix()})
	_, err := handler.GetContestMatrix(context.Background(), privateapi.GetContestMatrixRequestObject{
		Id: openapi_types.UUID(uuid.MustParse("0192f0c4-7a3b-7c4d-8e9f-000000000010")),
	})
	if payload := problem.FromError(err); payload.Status != 401 {
		t.Fatalf("status = %d, want 401", payload.Status)
	}
}

func TestGetContestMatrixPropagatesNotFound(t *testing.T) {
	useCase := &fakeMatrixUseCase{err: problem.ErrNotFound("比赛不存在。")}
	handler := NewMatrixHandler(fakeSessions{userID: "0192f0c4-7a3b-7c4d-8e9f-000000000001"}, fakeRoles{}, useCase)
	_, err := handler.GetContestMatrix(context.Background(), privateapi.GetContestMatrixRequestObject{
		Id: openapi_types.UUID(uuid.MustParse("0192f0c4-7a3b-7c4d-8e9f-000000000099")),
	})
	if payload := problem.FromError(err); payload.Status != 404 {
		t.Fatalf("status = %d, want 404", payload.Status)
	}
}

func TestGetContestMatrixMapsContractAndNullRanks(t *testing.T) {
	useCase := &fakeMatrixUseCase{view: testMatrix()}
	handler := NewMatrixHandler(fakeSessions{userID: "0192f0c4-7a3b-7c4d-8e9f-000000000001"}, fakeRoles{}, useCase)
	result, err := handler.GetContestMatrix(context.Background(), privateapi.GetContestMatrixRequestObject{
		Id: openapi_types.UUID(uuid.MustParse("0192f0c4-7a3b-7c4d-8e9f-000000000010")),
	})
	if err != nil {
		t.Fatalf("handler: %v", err)
	}
	if useCase.gotContest != "0192f0c4-7a3b-7c4d-8e9f-000000000010" {
		t.Errorf("contestID = %q, want the request id", useCase.gotContest)
	}
	if useCase.gotActor.UserID != "0192f0c4-7a3b-7c4d-8e9f-000000000001" {
		t.Errorf("actor = %+v, want the session user", useCase.gotActor)
	}
	response, ok := result.(privateapi.GetContestMatrix200JSONResponse)
	if !ok {
		t.Fatalf("response type = %T", result)
	}
	body := privateapi.ContestMatrix(response)
	if body.Platform != privateapi.PlatformCODEFORCES || !body.OfficialRankAvailable {
		t.Fatalf("response platform/available = %v/%v", body.Platform, body.OfficialRankAvailable)
	}
	if len(body.Problems) != 2 || body.Problems[0].ProblemName == nil || *body.Problems[0].ProblemName != "A" {
		t.Fatalf("problems = %+v", body.Problems)
	}
	if body.Problems[1].ProblemName != nil {
		t.Errorf("an empty problem name should be omitted, got %q", *body.Problems[1].ProblemName)
	}
	if body.Rows[0].OfficialRank == nil || *body.Rows[0].OfficialRank != 5 {
		t.Fatalf("row 0 official_rank = %v, want 5", body.Rows[0].OfficialRank)
	}
	encoded, err := json.Marshal(body)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if strings.Count(string(encoded), `"official_rank":null`) != 1 {
		t.Fatalf("missing official rank must serialize as null, got %s", encoded)
	}
	if strings.Contains(string(encoded), `"official_rank":0`) {
		t.Fatalf("official_rank must never be 0: %s", encoded)
	}
}
