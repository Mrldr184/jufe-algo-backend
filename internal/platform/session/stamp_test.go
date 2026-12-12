package session_test

// F-5 capability lock: a password change bumps users.session_version, and the CURRENT
// session must be restamped in the same request (public.yaml#patchAuthPassword: other
// devices are invalidated, this session survives). Without this the middleware sees a
// stale stamp on the very next request and logs the user out.

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/alexedwards/scs/v2/memstore"

	"jufe-algo/internal/platform/session"
)

// TestSetSessionVersionKeepsCurrentSession stamps 3 then 4 and proves the new value
// is what the next request reads.
func TestSetSessionVersionKeepsCurrentSession(t *testing.T) {
	manager := session.NewManager(memstore.New(), session.Options{})
	login := manager.LoadAndSave(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, err := manager.Login(r.Context(), "user-1", 3, false); err != nil {
			t.Errorf("login: %v", err)
		}
		manager.SetSessionVersion(r.Context(), 4)
		w.WriteHeader(http.StatusNoContent)
	}))
	recorder := httptest.NewRecorder()
	login.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/login", nil))

	var cookies []*http.Cookie
	for _, cookie := range recorder.Result().Cookies() {
		if cookie.Name == session.DefaultCookieName {
			cookies = append(cookies, cookie)
		}
	}
	if len(cookies) == 0 {
		t.Fatal("no session cookie issued")
	}

	var seen int
	view := manager.LoadAndSave(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = manager.SessionVersion(r.Context())
		w.WriteHeader(http.StatusNoContent)
	}))
	req := httptest.NewRequest(http.MethodGet, "/session", nil)
	for _, cookie := range cookies {
		req.AddCookie(cookie)
	}
	recorder2 := httptest.NewRecorder()
	view.ServeHTTP(recorder2, req)

	if seen != 4 {
		t.Fatalf("session version = %d, want 4 (restamp did not persist)", seen)
	}
}
