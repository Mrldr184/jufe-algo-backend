package httpapi_test

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/alexedwards/scs/v2/memstore"

	"jufe-algo/internal/platform/httpapi"
	"jufe-algo/internal/platform/problem"
	"jufe-algo/internal/platform/session"
)

const cookieName = "jufe_sid"

// csrfHarness owns a manager and a logged-in session (cookie + token).
type csrfHarness struct {
	manager *session.Manager
	cookie  *http.Cookie
	token   string
}

// newHarness logs a session in through the real scs commit path.
func newHarness(t *testing.T) *csrfHarness {
	t.Helper()
	manager := session.NewManager(memstore.New(), session.Options{
		CookieName: cookieName,
		Logger:     discardLogger(),
	})
	harness := &csrfHarness{manager: manager}
	handler := manager.LoadAndSave(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token, err := manager.Login(r.Context(), "user-1", 1, false)
		if err != nil {
			t.Errorf("login: %v", err)
		}
		harness.token = token
		w.WriteHeader(http.StatusNoContent)
	}))
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/login", nil))
	for _, cookie := range recorder.Result().Cookies() {
		if cookie.Name == cookieName && cookie.Value != "" {
			harness.cookie = cookie
		}
	}
	if harness.cookie == nil {
		t.Fatal("login produced no session cookie")
	}
	return harness
}

// serve runs one request through CSRF and returns the recorder.
func (h *csrfHarness) serve(method, path string, mutate func(*http.Request)) *httptest.ResponseRecorder {
	final := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	})
	chain := h.manager.LoadAndSave(httpapi.CSRF(httpapi.CSRFConfig{
		Sessions: h.manager,
		Origin:   httpapi.NewOriginProtection(),
		Exempt:   httpapi.PluginExempt,
		Logger:   discardLogger(),
	})(final))
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(method, path, nil)
	if h.cookie != nil {
		request.AddCookie(h.cookie)
	}
	if mutate != nil {
		mutate(request)
	}
	chain.ServeHTTP(recorder, request)
	return recorder
}

// TestCSRFCorrectTokenAccepted is the positive case (验收：同源写 200).
func TestCSRFCorrectTokenAccepted(t *testing.T) {
	harness := newHarness(t)
	recorder := harness.serve(http.MethodPost, "/api/tasks", func(r *http.Request) {
		r.Header.Set(httpapi.CSRFHeaderName, harness.token)
	})
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", recorder.Code, recorder.Body.String())
	}
}

// TestCSRFWrongOrMissingTokenRejected is the security-critical negative case.
func TestCSRFWrongOrMissingTokenRejected(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*http.Request, string)
	}{
		{"missing header", func(r *http.Request, token string) {}},
		{"wrong token", func(r *http.Request, token string) {
			r.Header.Set(httpapi.CSRFHeaderName, "not-the-token")
		}},
		{"empty token", func(r *http.Request, token string) {
			r.Header.Set(httpapi.CSRFHeaderName, "")
		}},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			harness := newHarness(t)
			recorder := harness.serve(http.MethodPost, "/api/tasks", func(r *http.Request) {
				testCase.mutate(r, harness.token)
			})
			if recorder.Code != http.StatusForbidden {
				t.Fatalf("status = %d, want 403", recorder.Code)
			}
			assertCode(t, recorder.Body.String(), problem.CSRFFailed)
		})
	}
}

// TestCSRFSafeMethodsNeedNoToken pins that GET/HEAD are exempt from the token.
func TestCSRFSafeMethodsNeedNoToken(t *testing.T) {
	harness := newHarness(t)
	for _, method := range []string{http.MethodGet, http.MethodHead} {
		recorder := harness.serve(method, "/api/tasks", nil)
		if recorder.Code != http.StatusOK {
			t.Fatalf("%s status = %d, want 200", method, recorder.Code)
		}
	}
}

// TestCSRFAnonymousUnsafeRequestPassesThrough documents that login/logout rely on
// the handler (no session means nothing to protect yet).
func TestCSRFAnonymousUnsafeRequestPassesThrough(t *testing.T) {
	manager := session.NewManager(memstore.New(), session.Options{CookieName: cookieName, Logger: discardLogger()})
	harness := &csrfHarness{manager: manager}
	recorder := harness.serve(http.MethodPost, "/api/auth/session", nil)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", recorder.Code, recorder.Body.String())
	}
}

// TestCSRFPluginPostExempt covers 验收：插件 200 (POST /api/plugin/* without token).
func TestCSRFPluginPostExempt(t *testing.T) {
	harness := newHarness(t)
	recorder := harness.serve(http.MethodPost, "/api/plugin/claims", func(r *http.Request) {
		r.Header.Set("Sec-Fetch-Site", "cross-site")
	})
	if recorder.Code != http.StatusOK {
		t.Fatalf("plugin POST must be exempt, got %d body = %s", recorder.Code, recorder.Body.String())
	}
}

// TestCSRFPluginExemptionIsMethodScoped proves the exemption is POST-only.
func TestCSRFPluginExemptionIsMethodScoped(t *testing.T) {
	harness := newHarness(t)
	recorder := harness.serve(http.MethodDelete, "/api/plugin/claims", func(r *http.Request) {
		r.Header.Set("Sec-Fetch-Site", "cross-site")
	})
	if recorder.Code != http.StatusForbidden {
		t.Fatalf("DELETE under the plugin prefix must NOT be exempt, got %d", recorder.Code)
	}
}

// TestCSRFCrossOriginRejected covers 验收：跨站 403 (layer 1).
func TestCSRFCrossOriginRejected(t *testing.T) {
	harness := newHarness(t)
	recorder := harness.serve(http.MethodPost, "/api/tasks", func(r *http.Request) {
		r.Header.Set(httpapi.CSRFHeaderName, harness.token)
		r.Header.Set("Sec-Fetch-Site", "cross-site")
	})
	if recorder.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403", recorder.Code)
	}
	assertCode(t, recorder.Body.String(), problem.CSRFFailed)
}

// TestCrossOriginLayerAllowsSafeMethods documents I-33: net/http's guard is NOT
// the CSRF protection, safe methods always pass. The double submit above is what
// actually protects state changes.
func TestCrossOriginLayerAllowsSafeMethods(t *testing.T) {
	harness := newHarness(t)
	recorder := harness.serve(http.MethodGet, "/api/tasks", func(r *http.Request) {
		r.Header.Set("Sec-Fetch-Site", "cross-site")
	})
	if recorder.Code != http.StatusOK {
		t.Fatalf("safe cross-site GET must pass layer 1, got %d", recorder.Code)
	}
}

// TestCrossOriginLayerAllowsRequestsWithoutHeaders pins the documented hole.
func TestCrossOriginLayerAllowsRequestsWithoutHeaders(t *testing.T) {
	protection := httpapi.NewOriginProtection()
	request := httptest.NewRequest(http.MethodPost, "/api/tasks", nil)
	if err := protection.Check(request); err != nil {
		t.Fatalf("layer 1 must allow header-less requests (that is why it cannot be CSRF protection): %v", err)
	}
}

// --- helpers ---------------------------------------------------------------

func discardLogger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func assertCode(t *testing.T, body string, want problem.Code) {
	t.Helper()
	if !strings.Contains(body, `"code":"`+want+`"`) {
		t.Fatalf("body missing code %s: %s", want, body)
	}
}
