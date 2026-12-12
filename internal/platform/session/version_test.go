package session_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/alexedwards/scs/v2/memstore"

	"jufe-algo/internal/platform/problem"
	"jufe-algo/internal/platform/session"
)

const testCookieName = "jufe_sid"

// fakeVersions is a controllable session.VersionReader.
type fakeVersions struct {
	version int
	err     error
}

func (f fakeVersions) SessionVersion(ctx context.Context, userID string) (int, error) {
	return f.version, f.err
}

// TestRequireCurrentVersionMatching passes when the stamped version equals the DB one.
func TestRequireCurrentVersionMatching(t *testing.T) {
	manager := testManager()
	cookie := loginCookie(t, manager, "user-1", 3)
	status, body := runVersionCheck(t, manager, fakeVersions{version: 3}, cookie)
	if status != http.StatusOK {
		t.Fatalf("status = %d body = %s", status, body)
	}
}

// TestRequireCurrentVersionMismatch is the security-critical negative case: after a
// password change / disable / delete the old session must stop working immediately.
func TestRequireCurrentVersionMismatch(t *testing.T) {
	manager := testManager()
	cookie := loginCookie(t, manager, "user-1", 3)

	status, body := runVersionCheck(t, manager, fakeVersions{version: 4}, cookie)
	if status != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401 (body=%s)", status, body)
	}
	assertProblemCode(t, body, problem.Unauthenticated)

	// The stale session must also be destroyed server-side, not merely rejected once.
	statusAgain, _ := runVersionCheck(t, manager, fakeVersions{version: 4}, cookie)
	if statusAgain != http.StatusOK {
		t.Fatalf("second call status = %d, want 200 (anonymous pass-through after destroy)", statusAgain)
	}
}

// TestRequireCurrentVersionUserGone treats a deleted user as unauthenticated.
func TestRequireCurrentVersionUserGone(t *testing.T) {
	manager := testManager()
	cookie := loginCookie(t, manager, "user-1", 1)
	status, body := runVersionCheck(t, manager, fakeVersions{err: session.ErrSessionUserGone}, cookie)
	if status != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", status)
	}
	assertProblemCode(t, body, problem.Unauthenticated)
}

// TestRequireCurrentVersionLookupError is fail-closed-ish: infra failure is 503, not
// a silent pass (a 200 here would keep a possibly-stale session alive).
func TestRequireCurrentVersionLookupError(t *testing.T) {
	manager := testManager()
	cookie := loginCookie(t, manager, "user-1", 1)
	status, body := runVersionCheck(t, manager, fakeVersions{err: errors.New("db down")}, cookie)
	if status != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", status)
	}
	assertProblemCode(t, body, problem.Unavailable)
}

// TestRequireCurrentVersionAnonymousPasses documents that RequireUser owns the 401.
func TestRequireCurrentVersionAnonymousPasses(t *testing.T) {
	manager := testManager()
	status, _ := runVersionCheck(t, manager, fakeVersions{version: 1}, nil)
	if status != http.StatusOK {
		t.Fatalf("status = %d, want 200 (anonymous pass-through)", status)
	}
}

// TestManagerLoginRotatesAndStamps verifies login semantics (fixation defence).
//
// The token-rotation half of this name is asserted for real in
// remember_test.go#TestLoginRotatesTheTokenAndDropsTheOldRow (old row gone, new row
// present); here only the stamped payload is checked.
func TestManagerLoginRotatesAndStamps(t *testing.T) {
	manager := testManager()
	var csrf string
	var userID string

	handler := manager.LoadAndSave(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var err error
		csrf, err = manager.Login(r.Context(), "user-9", 7, false)
		if err != nil {
			t.Errorf("login: %v", err)
		}
		userID = manager.UserID(r.Context())
		w.WriteHeader(http.StatusNoContent)
	}))
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/login", nil))

	if userID != "user-9" {
		t.Fatalf("userID = %q", userID)
	}
	if len(csrf) != 43 {
		t.Fatalf("csrf len = %d, want 43", len(csrf))
	}
	if cookie := findCookie(recorder.Result().Cookies()); cookie == nil {
		t.Fatal("login must set the session cookie")
	} else if cookie.HttpOnly != true {
		t.Fatal("cookie must be HttpOnly")
	}
}

// TestSessionCookieIsNotPersistent pins ADR-001: the cookie must be a browser-session
// cookie (no Max-Age). scs defaults Cookie.Persist to true, so this only holds when
// NewManager sets it explicitly; a regression would let sessions survive a browser
// restart, which the contract forbids.
func TestSessionCookieIsNotPersistent(t *testing.T) {
	manager := testManager()
	handler := manager.LoadAndSave(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, err := manager.Login(r.Context(), "user-1", 1, false); err != nil {
			t.Errorf("login: %v", err)
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/login", nil))
	cookie := findCookie(recorder.Result().Cookies())
	if cookie == nil {
		t.Fatal("no session cookie")
	}
	if cookie.MaxAge != 0 {
		t.Fatalf("MaxAge = %d, want 0 (session cookie per ADR-001)", cookie.MaxAge)
	}
	if !cookie.Expires.IsZero() {
		t.Fatalf("Expires = %v, want zero (session cookie)", cookie.Expires)
	}
}

// --- helpers ---------------------------------------------------------------

func testManager() *session.Manager {
	return session.NewManager(memstore.New(), session.Options{
		CookieName: testCookieName,
		Logger:     slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
}

func loginCookie(t *testing.T, manager *session.Manager, userID string, version int) *http.Cookie {
	t.Helper()
	handler := manager.LoadAndSave(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, err := manager.Login(r.Context(), userID, version, false); err != nil {
			t.Errorf("login: %v", err)
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/login", nil))
	cookie := findCookie(recorder.Result().Cookies())
	if cookie == nil {
		t.Fatal("login produced no session cookie")
	}
	return cookie
}

func findCookie(cookies []*http.Cookie) *http.Cookie {
	for _, cookie := range cookies {
		if cookie.Name == testCookieName && cookie.Value != "" {
			return cookie
		}
	}
	return nil
}

func runVersionCheck(t *testing.T, manager *session.Manager, reader session.VersionReader, cookie *http.Cookie) (int, string) {
	t.Helper()
	final := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	})
	chain := manager.LoadAndSave(session.RequireCurrentVersion(manager, reader, nil)(final))
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/api/private", nil)
	if cookie != nil {
		request.AddCookie(cookie)
	}
	chain.ServeHTTP(recorder, request)
	return recorder.Code, recorder.Body.String()
}

func assertProblemCode(t *testing.T, body string, want problem.Code) {
	t.Helper()
	if !strings.Contains(body, `"code":"`+want+`"`) {
		t.Fatalf("body missing code %s: %s", want, body)
	}
}
