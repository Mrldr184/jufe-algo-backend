package fetch

import (
	"net/http"
	"time"
)

const (
	// DefaultTimeout bounds one server-side OJ request when the caller does
	// not set a timeout.
	DefaultTimeout = 30 * time.Second

	// BrowserUserAgent is sent when a request does not set its own User-Agent.
	// Some OJ edges reject the default Go user agent.
	BrowserUserAgent = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/126.0.0.0 Safari/537.36"
)

// NewHTTPClient returns the shared OJ HTTP client: a 30s default timeout and a
// browser User-Agent injected on every request that has no explicit one.
func NewHTTPClient(timeout time.Duration) *http.Client {
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	return &http.Client{
		Timeout:   timeout,
		Transport: userAgentTransport{next: http.DefaultTransport},
	}
}

// NewHTTPDoer normalizes an injected HTTPDoer: nil falls back to
// NewHTTPClient(0), and the returned doer still injects the browser
// User-Agent when a request does not set one.
func NewHTTPDoer(doer HTTPDoer) HTTPDoer {
	if doer == nil {
		return NewHTTPClient(0)
	}
	return userAgentDoer{next: doer}
}

// HTTPDoerFunc adapts a function to HTTPDoer (test and custom-transport helper).
type HTTPDoerFunc func(*http.Request) (*http.Response, error)

// Do implements HTTPDoer.
func (f HTTPDoerFunc) Do(req *http.Request) (*http.Response, error) { return f(req) }

type userAgentTransport struct {
	next http.RoundTripper
}

func (t userAgentTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	ensureUserAgent(req)
	return t.next.RoundTrip(req)
}

type userAgentDoer struct {
	next HTTPDoer
}

func (d userAgentDoer) Do(req *http.Request) (*http.Response, error) {
	ensureUserAgent(req)
	return d.next.Do(req)
}

func ensureUserAgent(req *http.Request) {
	if req.Header == nil {
		req.Header = make(http.Header)
	}
	if req.Header.Get("User-Agent") == "" {
		req.Header.Set("User-Agent", BrowserUserAgent)
	}
}
