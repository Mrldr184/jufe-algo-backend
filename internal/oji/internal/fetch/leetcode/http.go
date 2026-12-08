package leetcode

// HTTP plumbing shared by the LeetCode fetcher: per-fetcher request spacing and
// the small retry policy documented on the package.

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"time"
)

// requestSpec describes one HTTP request that may be retried. The body is kept
// as bytes so every attempt can replay it without relying on http.Request.GetBody.
type requestSpec struct {
	method   string
	endpoint string
	body     []byte
	headers  http.Header
}

// do performs the request with retries for the documented transient failures.
//
// 08 §5.1 and the legacy hardening observed leetcode.cn rate limiting: 429
// (rate limited) and 403 (risk control) are retried with a deterministic
// exponential backoff; transport errors are also retried because they are
// transient by nature. Every other status fails immediately — retrying a 4xx/5xx
// contract error cannot help and would only hammer the endpoint.
func (f *Fetcher) do(ctx context.Context, spec requestSpec) ([]byte, error) {
	var lastErr error
	for attempt := 1; attempt <= f.maxAttempts; attempt++ {
		if err := f.limiter.wait(ctx); err != nil {
			return nil, err
		}
		body, status, err := f.doOnce(ctx, spec)
		if err == nil && status == http.StatusOK {
			return body, nil
		}
		if err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return nil, ctxErr
			}
			lastErr = fmt.Errorf("leetcode: request failed: %w", err)
		} else {
			lastErr = fmt.Errorf("leetcode: http %d: %s", status, errorPreview(body))
			if !retryableStatus(status) {
				return nil, lastErr
			}
		}
		if attempt == f.maxAttempts {
			break
		}
		if err := sleepContext(ctx, retryDelay(f.retryBaseDelay, attempt)); err != nil {
			return nil, err
		}
	}
	return nil, lastErr
}

// doOnce performs exactly one attempt and returns the (bounded) body even for a
// non-200 status, so the caller can include a preview in the error.
func (f *Fetcher) doOnce(ctx context.Context, spec requestSpec) ([]byte, int, error) {
	var reader io.Reader
	if spec.body != nil {
		reader = bytes.NewReader(spec.body)
	}
	request, err := http.NewRequestWithContext(ctx, spec.method, spec.endpoint, reader)
	if err != nil {
		return nil, 0, err
	}
	for key, values := range spec.headers {
		for _, value := range values {
			request.Header.Add(key, value)
		}
	}
	response, err := f.doer.Do(request)
	if err != nil {
		return nil, 0, err
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, maxResponseBytes+1))
	if err != nil {
		return nil, response.StatusCode, err
	}
	if len(body) > maxResponseBytes {
		return nil, response.StatusCode, fmt.Errorf("response exceeds %d bytes", maxResponseBytes)
	}
	return body, response.StatusCode, nil
}

// retryableStatus lists the statuses that mean "slow down", not "bad request".
func retryableStatus(status int) bool {
	return status == http.StatusTooManyRequests || status == http.StatusForbidden
}

// retryDelay returns base * 2^(attempt-1), capped at maxRetryDelay.
func retryDelay(base time.Duration, attempt int) time.Duration {
	if base <= 0 {
		return 0
	}
	if attempt > 30 {
		return maxRetryDelay
	}
	delay := base << (attempt - 1)
	if delay > maxRetryDelay {
		return maxRetryDelay
	}
	return delay
}

// errorPreview bounds an error body so a full HTML page never leaks into the error.
func errorPreview(body []byte) string {
	const limit = 512
	text := bytes.TrimSpace(body)
	if len(text) <= limit {
		return string(text)
	}
	return string(text[:limit]) + "..."
}

// sleepContext waits between attempts and honours cancellation.
func sleepContext(ctx context.Context, delay time.Duration) error {
	if delay <= 0 {
		return nil
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// requestLimiter spaces request starts at least interval apart. A buffered token
// schedules the next slot with time.AfterFunc, so no wall-clock read is needed
// (time.Now is reserved for the clock seam).
type requestLimiter struct {
	interval time.Duration
	tokens   chan struct{}
}

// newRequestLimiter builds a limiter with one immediately available token.
func newRequestLimiter(interval time.Duration) *requestLimiter {
	limiter := &requestLimiter{interval: interval, tokens: make(chan struct{}, 1)}
	limiter.tokens <- struct{}{}
	return limiter
}

// wait blocks until the next allowed request slot.
func (l *requestLimiter) wait(ctx context.Context) error {
	if l.interval <= 0 {
		return nil
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-l.tokens:
	}
	time.AfterFunc(l.interval, func() { l.tokens <- struct{}{} })
	return nil
}
