package httpapi_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/alexedwards/scs/v2/memstore"

	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/httpapi"
	"jufe-algo/internal/platform/problem"
	"jufe-algo/internal/platform/session"
)

// principalSourceFunc adapts a function to httpapi.PrincipalSource.
type principalSourceFunc func(ctx context.Context, userID string) (authz.Principal, error)

// Principal implements httpapi.PrincipalSource.
func (f principalSourceFunc) Principal(ctx context.Context, userID string) (authz.Principal, error) {
	return f(ctx, userID)
}

// probeHandler writes what the downstream sees through authz.FromContext: the
// user id and role on success, or "unauthenticated" when the context carries none.
func probeHandler(calls *int) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*calls++
		principal, err := authz.FromContext(r.Context())
		if err != nil {
			_, _ = io.WriteString(w, "unauthenticated")
			return
		}
		_, _ = io.WriteString(w, principal.UserID+"/"+string(principal.Role))
	})
}

// principalChain builds the production session stage around the middleware under
// test: LoadAndSave(ResolvePrincipal(probe)), so the session user id is read the
// same way the router reads it.
func principalChain(manager *session.Manager, source httpapi.PrincipalSource, calls *int) http.Handler {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	return manager.LoadAndSave(httpapi.ResolvePrincipal(manager, source, logger)(probeHandler(calls)))
}

// decodeProblem asserts the problem+json shape and returns the decoded body.
func decodeProblem(t *testing.T, recorder *httptest.ResponseRecorder) problem.Problem {
	t.Helper()
	if contentType := recorder.Header().Get("Content-Type"); contentType != "application/problem+json" {
		t.Fatalf("Content-Type = %q, want application/problem+json", contentType)
	}
	var payload problem.Problem
	if err := json.Unmarshal(recorder.Body.Bytes(), &payload); err != nil {
		t.Fatalf("problem+json decode: %v (body=%s)", err, recorder.Body.String())
	}
	return payload
}

// TestResolvePrincipalHandsCallerToHandler is the seam every domain handler relies
// on: the source's answer for the session user reaches the handler through the
// request context, resolved once, before the handler runs.
func TestResolvePrincipalHandsCallerToHandler(t *testing.T) {
	manager := session.NewManager(memstore.New(), session.Options{CookieName: "jufe_sid", Logger: discardLogger()})
	want := authz.Principal{UserID: "user-1", Role: authz.RoleAssistant, Name: "助教甲"}
	lookups := 0
	source := principalSourceFunc(func(_ context.Context, userID string) (authz.Principal, error) {
		lookups++
		if userID != want.UserID {
			t.Fatalf("source asked for %q, want the session user %q", userID, want.UserID)
		}
		return want, nil
	})
	calls := 0
	request := httptest.NewRequest(http.MethodGet, "/api/users", nil)
	request.AddCookie(loginCookie(t, manager))
	recorder := httptest.NewRecorder()

	principalChain(manager, source, &calls).ServeHTTP(recorder, request)

	if recorder.Code != http.StatusOK || recorder.Body.String() != "user-1/ASSISTANT" {
		t.Fatalf("downstream saw %d %q, want 200 user-1/ASSISTANT", recorder.Code, recorder.Body.String())
	}
	if calls != 1 || lookups != 1 {
		t.Fatalf("handler calls = %d, source lookups = %d, want 1/1 (resolved exactly once)", calls, lookups)
	}
}

// TestResolvePrincipalLetsAnonymousThrough pins the division of labour: the login
// gate (RequireUser) owns the 401, so an anonymous request passes this stage
// untouched and the source is never asked.
func TestResolvePrincipalLetsAnonymousThrough(t *testing.T) {
	manager := session.NewManager(memstore.New(), session.Options{CookieName: "jufe_sid", Logger: discardLogger()})
	source := principalSourceFunc(func(context.Context, string) (authz.Principal, error) {
		t.Fatal("anonymous request must not reach the principal source")
		return authz.Principal{}, nil
	})
	calls := 0
	recorder := httptest.NewRecorder()

	principalChain(manager, source, &calls).ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/users", nil))

	if recorder.Code != http.StatusOK || recorder.Body.String() != "unauthenticated" || calls != 1 {
		t.Fatalf("anonymous request = %d %q (calls=%d), want passthrough with no principal in the context",
			recorder.Code, recorder.Body.String(), calls)
	}
}

// TestResolvePrincipalWritesSourceProblemAsIs: a problem error from the source (a
// session whose account row is gone) is rendered with its own status and code;
// the handler never runs.
func TestResolvePrincipalWritesSourceProblemAsIs(t *testing.T) {
	cases := []struct {
		name   string
		err    error
		status int
		code   problem.Code
	}{
		{"account gone", problem.ErrUnauthenticated("请先登录。"), http.StatusUnauthorized, problem.Unauthenticated},
		{"suspended", problem.ErrForbidden("账号已停用。").WithStatus(http.StatusForbidden), http.StatusForbidden, problem.PermissionDenied},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			manager := session.NewManager(memstore.New(), session.Options{CookieName: "jufe_sid", Logger: discardLogger()})
			calls := 0
			request := httptest.NewRequest(http.MethodGet, "/api/users", nil)
			request.AddCookie(loginCookie(t, manager))
			recorder := httptest.NewRecorder()

			principalChain(manager, principalSourceFunc(func(context.Context, string) (authz.Principal, error) {
				return authz.Principal{}, tc.err
			}), &calls).ServeHTTP(recorder, request)

			payload := decodeProblem(t, recorder)
			if recorder.Code != tc.status || payload.Status != tc.status || payload.Code != tc.code {
				t.Fatalf("problem = %d/%s, want %d/%s (body=%s)", payload.Status, payload.Code, tc.status, tc.code, recorder.Body.String())
			}
			if calls != 0 {
				t.Fatalf("handler ran %d times behind a failed principal lookup", calls)
			}
		})
	}
}

// TestResolvePrincipalFailsClosedOnLookupError: anything that is not a problem
// error means the account lookup itself failed; the request answers 503 UNAVAILABLE
// without the internal error text, and the handler never runs.
func TestResolvePrincipalFailsClosedOnLookupError(t *testing.T) {
	manager := session.NewManager(memstore.New(), session.Options{CookieName: "jufe_sid", Logger: discardLogger()})
	internal := errors.New("pq: connection refused 127.0.0.1:55432 (password=hunter2)")
	calls := 0
	request := httptest.NewRequest(http.MethodGet, "/api/users", nil)
	request.AddCookie(loginCookie(t, manager))
	recorder := httptest.NewRecorder()

	principalChain(manager, principalSourceFunc(func(context.Context, string) (authz.Principal, error) {
		return authz.Principal{}, internal
	}), &calls).ServeHTTP(recorder, request)

	payload := decodeProblem(t, recorder)
	if recorder.Code != http.StatusServiceUnavailable || payload.Code != problem.Unavailable {
		t.Fatalf("problem = %d/%s, want 503/UNAVAILABLE (body=%s)", payload.Status, payload.Code, recorder.Body.String())
	}
	for _, leak := range []string{"connection refused", "55432", "127.0.0.1", "hunter2"} {
		if strings.Contains(recorder.Body.String(), leak) {
			t.Fatalf("503 problem leaks internal detail %q: %s", leak, recorder.Body.String())
		}
	}
	if calls != 0 {
		t.Fatalf("handler ran %d times behind a failed lookup; must fail closed", calls)
	}
}
