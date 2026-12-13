package atcoder

// 上游新鲜度探测（08 §2.7-8）。
//
// 与用户提交接口同源：kenkoooo 镜像的全局窗口 GET /v3/from/<from_second> 返回该时刻
// 之后的全站提交（至多 500 行，按 epoch_second 升序）。它不需要登录、不区分用户，
// 所以能回答「这个源本身还有没有新数据」——镜像停更时该窗口返回 []，而用户接口
// 只是照旧返回空页，这正是静默失败的来源。
//
// 只读、无状态：探测结果交给 OJI 的 app 层判定与落库（本包不碰数据库）。

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// submissionsSuffix is the user endpoint tail every base URL ends with; the global
// window endpoint is the same prefix + "/from/<epoch>".
const submissionsSuffix = "/user/submissions"

// ProbeNewestSince reads the site-wide window starting at since and reports the newest
// upstream timestamp plus the row count. An empty window is (zero time, 0, nil) — not an
// error: "no new data" is exactly what the gate must be able to see.
func (f *Fetcher) ProbeNewestSince(ctx context.Context, since time.Time) (time.Time, int, error) {
	endpoint, err := f.probeURL(since)
	if err != nil {
		return time.Time{}, 0, err
	}
	rows, err := f.getWindow(ctx, endpoint)
	if err != nil {
		return time.Time{}, 0, err
	}
	newest := int64(0)
	for _, row := range rows {
		if row.EpochSecond > newest {
			newest = row.EpochSecond
		}
	}
	if newest == 0 {
		return time.Time{}, len(rows), nil
	}
	return time.Unix(newest, 0).UTC(), len(rows), nil
}

// probeURL derives the global window endpoint from the user-submissions base URL, so a
// mirror move stays one configuration change. A base without the expected tail fails
// loudly instead of silently probing an unrelated path.
func (f *Fetcher) probeURL(since time.Time) (string, error) {
	endpoint, err := url.Parse(f.baseURL)
	if err != nil {
		return "", fmt.Errorf("atcoder: parse base url: %w", err)
	}
	prefix := strings.TrimSuffix(endpoint.Path, submissionsSuffix)
	if prefix == endpoint.Path {
		return "", fmt.Errorf("atcoder: probe needs a base url ending in %s, got %q", submissionsSuffix, f.baseURL)
	}
	endpoint.Path = prefix + "/from/" + strconv.FormatInt(since.UTC().Unix(), 10)
	endpoint.RawQuery = ""
	return endpoint.String(), nil
}

// getWindow fetches and decodes one global window page.
func (f *Fetcher) getWindow(ctx context.Context, endpoint string) ([]apiSubmission, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("atcoder: build probe request: %w", err)
	}
	resp, err := f.doer.Do(req)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		return nil, fmt.Errorf("atcoder: probe request failed: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return nil, fmt.Errorf("atcoder: read probe response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("atcoder: probe http %d: %s", resp.StatusCode, errorPreview(body))
	}
	var rows []apiSubmission
	if err := json.Unmarshal(body, &rows); err != nil {
		return nil, fmt.Errorf("atcoder: decode probe window: %w", err)
	}
	return rows, nil
}
