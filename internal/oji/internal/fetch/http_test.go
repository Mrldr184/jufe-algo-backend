package fetch

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestNewHTTPClientDefaultsAndBrowserUserAgent(t *testing.T) {
	if got := NewHTTPClient(0).Timeout; got != DefaultTimeout {
		t.Fatalf("default timeout = %v, want %v", got, DefaultTimeout)
	}
	if got := NewHTTPClient(5 * time.Second).Timeout; got != 5*time.Second {
		t.Fatalf("explicit timeout = %v, want 5s", got)
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("User-Agent"); got != BrowserUserAgent {
			t.Errorf("User-Agent = %q, want %q", got, BrowserUserAgent)
		}
		_, _ = io.WriteString(w, "ok")
	}))
	defer server.Close()

	resp, err := NewHTTPClient(0).Get(server.URL)
	if err != nil {
		t.Fatalf("GET failed: %v", err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()
}

func TestNewHTTPClientKeepsExplicitUserAgent(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("User-Agent"); got != "custom/1.0" {
			t.Errorf("User-Agent = %q, want explicit value", got)
		}
		_, _ = io.WriteString(w, "ok")
	}))
	defer server.Close()

	req, err := http.NewRequest(http.MethodGet, server.URL, nil)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	req.Header.Set("User-Agent", "custom/1.0")
	resp, err := NewHTTPClient(0).Do(req)
	if err != nil {
		t.Fatalf("Do failed: %v", err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()
}

func TestNewHTTPDoerInjectsUserAgent(t *testing.T) {
	var got string
	doer := NewHTTPDoer(HTTPDoerFunc(func(req *http.Request) (*http.Response, error) {
		got = req.Header.Get("User-Agent")
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader("ok")),
		}, nil
	}))
	req, err := http.NewRequest(http.MethodGet, "https://example.com/api", nil)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	if _, err := doer.Do(req); err != nil {
		t.Fatalf("Do failed: %v", err)
	}
	if got != BrowserUserAgent {
		t.Fatalf("User-Agent = %q, want %q", got, BrowserUserAgent)
	}
}

func TestNewHTTPDoerFallsBackToSharedClient(t *testing.T) {
	if NewHTTPDoer(nil) == nil {
		t.Fatal("NewHTTPDoer(nil) returned nil")
	}
}
