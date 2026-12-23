package api_test

// L3 HTTP：GET /api/contests 的全站范围、搜索/时间/仅我参加筛选、游标指纹与默认兼容。

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"jufe-algo/test/testutil"
)

type contestPageItem struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Platform string `json:"platform"`
	Phase    string `json:"phase"`
	Rank     *int   `json:"rank"`
	AcCount  *int   `json:"ac_count"`
}

type contestPageResponse struct {
	Items []contestPageItem `json:"items"`
	Self  string            `json:"self"`
	First string            `json:"first"`
	Next  *string           `json:"next"`
	Prev  *string           `json:"prev"`
	Last  string            `json:"last"`
}

func fetchContestsPage(t *testing.T, f *w4PermFixture, key, path string) contestPageResponse {
	t.Helper()
	resp, payload := f.doAs(t, key, http.MethodGet, path, nil)
	requireW4Status(t, resp, payload, http.StatusOK)
	var page contestPageResponse
	if err := json.Unmarshal(payload, &page); err != nil {
		t.Fatalf("decode contests page %s: %v (%s)", path, err, payload)
	}
	return page
}

func contestNames(page contestPageResponse) []string {
	out := make([]string, 0, len(page.Items))
	for _, item := range page.Items {
		out = append(out, item.Name)
	}
	return out
}

func contestItemByName(t *testing.T, page contestPageResponse, name string) contestPageItem {
	t.Helper()
	for _, item := range page.Items {
		if item.Name == name {
			return item
		}
	}
	t.Fatalf("contest %q not in page %v", name, contestNames(page))
	return contestPageItem{}
}

func requireContestNames(t *testing.T, page contestPageResponse, want ...string) {
	t.Helper()
	if got := contestNames(page); strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("contest names = %v, want %v", got, want)
	}
}

func requireIntPtr(t *testing.T, label string, got *int, want int) {
	t.Helper()
	if got == nil || *got != want {
		t.Fatalf("%s = %v, want %d", label, got, want)
	}
}

func contestQueryURL(params map[string]string) string {
	values := url.Values{}
	for key, value := range params {
		values.Set(key, value)
	}
	return "/api/contests?" + values.Encode()
}

func TestContestsScopeAndFiltersHTTP(t *testing.T) {
	_ = testutil.RequirePostgres(t, "比赛全站列表与筛选 HTTP")
	f := newW4PermFixture(t)
	now := time.Now().UTC().Truncate(time.Second)
	suffix := uuid.NewString()[:8]
	const (
		namePercent = "Codeforces Round 100% Special"
		nameAtCoder = "AtCoder Beginner Contest 999"
		nameNormal  = "Codeforces Round 200 (Div. 2)"
		nameUnder   = "牛客练习赛_1"
	)
	type contestSeed struct {
		id, platform, name string
		start, end         time.Time
	}
	seeds := []contestSeed{
		{uuid.NewString(), "CODEFORCES", namePercent, now.Add(-2 * time.Hour), now.Add(-time.Hour)},
		{uuid.NewString(), "ATCODER", nameAtCoder, now.Add(time.Hour), now.Add(2 * time.Hour)},
		{uuid.NewString(), "CODEFORCES", nameNormal, now.Add(-24 * time.Hour), now.Add(-23 * time.Hour)},
		{uuid.NewString(), "NOWCODER", nameUnder, now.Add(3 * time.Hour), now.Add(4 * time.Hour)},
	}
	for i, seed := range seeds {
		f.exec(t, `INSERT INTO ojdata.contests (id, platform, external_contest_id, name, url, start_at, end_at)
			VALUES ($1::uuid, $2, $3, $4, '', $5, $6)`,
			seed.id, seed.platform, suffix+"-"+string(rune('a'+i)), seed.name, seed.start, seed.end)
	}
	participate := func(contestID, userID string, rank, ac int) {
		f.exec(t, `INSERT INTO ojdata.contest_participations (contest_id, user_id, rank, ac_count, total_count)
			VALUES ($1::uuid, $2::uuid, $3, $4, 6)`, contestID, userID, rank, ac)
	}
	participate(seeds[0].id, f.users.leader, 12, 3)
	participate(seeds[2].id, f.users.leader, 50, 1)
	participate(seeds[1].id, f.users.other, 7, 2)
	participate(seeds[0].id, f.users.other, 99, 0)
	wantC0 := []string{nameAtCoder, nameUnder, namePercent, nameNormal}

	// 默认行为与旧接口兼容：C0 排序，rank/ac_count 只看请求用户；全站数据不泄露他人成绩。
	legacy := fetchContestsPage(t, f, "leader", "/api/contests?limit=20")
	requireContestNames(t, legacy, wantC0...)
	requireIntPtr(t, "leader c1 rank", contestItemByName(t, legacy, namePercent).Rank, 12)
	if got := contestItemByName(t, legacy, nameAtCoder); got.Rank != nil || got.AcCount != nil {
		t.Fatalf("leader has no participation in %s, rank/ac must be null: %+v", nameAtCoder, got)
	}
	if !strings.Contains(legacy.First, "user_id="+f.users.leader) {
		t.Fatalf("legacy first link must keep user_id: %s", legacy.First)
	}

	all := fetchContestsPage(t, f, "leader", contestQueryURL(map[string]string{"scope": "ALL", "limit": "20"}))
	requireContestNames(t, all, wantC0...)
	requireIntPtr(t, "ALL leader c1 rank", contestItemByName(t, all, namePercent).Rank, 12)
	if got := contestItemByName(t, all, nameAtCoder); got.Rank != nil || got.AcCount != nil {
		t.Fatalf("scope=ALL must only expose the caller's participation; got %+v for %s", got, nameAtCoder)
	}
	if strings.Contains(all.First, "user_id=") || !strings.Contains(all.First, "scope=ALL") {
		t.Fatalf("scope=ALL first link = %s, want scope=ALL without user_id", all.First)
	}
	selfAll := fetchContestsPage(t, f, "leader", contestQueryURL(map[string]string{
		"scope": "ALL", "user_id": f.users.leader, "limit": "20",
	}))
	requireContestNames(t, selfAll, wantC0...)
	requireIntPtr(t, "ALL self user_id c1 rank", contestItemByName(t, selfAll, namePercent).Rank, 12)

	otherAll := fetchContestsPage(t, f, "other", contestQueryURL(map[string]string{"scope": "ALL"}))
	requireIntPtr(t, "other c2 rank", contestItemByName(t, otherAll, nameAtCoder).Rank, 7)
	requireIntPtr(t, "other c1 rank", contestItemByName(t, otherAll, namePercent).Rank, 99)

	joined := fetchContestsPage(t, f, "leader", contestQueryURL(map[string]string{"scope": "ALL", "joined": "true"}))
	requireContestNames(t, joined, namePercent, nameNormal)
	requireIntPtr(t, "joined c3 rank", contestItemByName(t, joined, nameNormal).Rank, 50)

	// 名称搜索：大小写不敏感，% 与 _ 按字面匹配（通配符已转义）。
	for query, want := range map[string][]string{
		"codeforces":   {namePercent, nameNormal},
		"100%":         {namePercent},
		"%":            {namePercent},
		"100_":         {},
		"_":            {nameUnder},
		"  round 100 ": {namePercent},
	} {
		page := fetchContestsPage(t, f, "leader", contestQueryURL(map[string]string{"scope": "ALL", "q": query}))
		requireContestNames(t, page, want...)
	}

	// start_at 闭区间过滤。
	from := now.Add(-30 * time.Hour).Format(time.RFC3339)
	to := now.Add(-time.Hour).Format(time.RFC3339)
	window := fetchContestsPage(t, f, "leader", contestQueryURL(map[string]string{"scope": "ALL", "from": from, "to": to}))
	requireContestNames(t, window, namePercent, nameNormal)
	exact := seeds[1].start.Format(time.RFC3339)
	atExact := fetchContestsPage(t, f, "leader", contestQueryURL(map[string]string{"scope": "ALL", "from": exact, "to": exact}))
	requireContestNames(t, atExact, nameAtCoder)

	// 翻页：next/self/first 保留全部筛选，游标绑定筛选条件。
	firstPage := fetchContestsPage(t, f, "leader", contestQueryURL(map[string]string{
		"scope": "ALL", "q": "codeforces", "from": from, "to": to, "limit": "1",
	}))
	if firstPage.Next == nil || len(firstPage.Items) != 1 || firstPage.Items[0].Name != namePercent {
		t.Fatalf("filtered first page = %+v (next=%v)", firstPage.Items, firstPage.Next)
	}
	nextURL, err := url.Parse(*firstPage.Next)
	if err != nil {
		t.Fatalf("parse next link: %v", err)
	}
	for key, want := range map[string]string{"scope": "ALL", "q": "codeforces", "from": from, "to": to, "limit": "1"} {
		if got := nextURL.Query().Get(key); got != want {
			t.Fatalf("next link %s = %q, want %q (%s)", key, got, want, *firstPage.Next)
		}
	}
	if nextURL.Query().Get("user_id") != "" || nextURL.Query().Get("cursor") == "" {
		t.Fatalf("next link must keep cursor and omit user_id: %s", *firstPage.Next)
	}
	secondPage := fetchContestsPage(t, f, "leader", *firstPage.Next)
	requireContestNames(t, secondPage, nameNormal)
	if secondPage.Next != nil {
		t.Fatalf("last page is exactly full at limit=1; next = %q, want null (limit+1 lookahead)", *secondPage.Next)
	}
	for _, key := range []string{"scope", "q", "from", "to", "limit"} {
		if got := nextURL.Query().Get(key); got == "" {
			t.Fatalf("next link lost %s: %s", key, *firstPage.Next)
		}
	}
	if firstPage.Self == "" || firstPage.First == "" ||
		!strings.Contains(firstPage.Self, "q=codeforces") || strings.Contains(firstPage.First, "cursor=") {
		t.Fatalf("page links incomplete: self=%s first=%s", firstPage.Self, firstPage.First)
	}
	if firstPage.Prev != nil || firstPage.Last != "" {
		t.Fatalf("forward-only contests prev/last = %v/%q, want nil/empty string", firstPage.Prev, firstPage.Last)
	}
	tampered := *firstPage.Next
	tampered = strings.Replace(tampered, "q=codeforces", "q=atcoder", 1)
	resp, payload := f.doAs(t, "leader", http.MethodGet, tampered, nil)
	requireW4Problem(t, resp, payload, http.StatusBadRequest, "INVALID_ARGUMENT")

	// 非法参数一律 400 INVALID_ARGUMENT。
	badQueries := []string{
		contestQueryURL(map[string]string{"scope": "ALL", "user_id": f.users.other}),
		contestQueryURL(map[string]string{"joined": "true"}),
		contestQueryURL(map[string]string{"scope": "BOGUS"}),
		contestQueryURL(map[string]string{"scope": "ALL", "from": to, "to": from}),
		contestQueryURL(map[string]string{"scope": "ALL", "q": strings.Repeat("a", 101)}),
		contestQueryURL(map[string]string{"scope": "ALL", "cursor": "not-a-cursor"}),
		contestQueryURL(map[string]string{"scope": "ALL", "joined": "maybe"}),
		contestQueryURL(map[string]string{"scope": "ALL", "from": "not-a-time"}),
		contestQueryURL(map[string]string{"scope": "ALL", "limit": "0"}),
		contestQueryURL(map[string]string{"scope": "ALL", "limit": "101"}),
		contestQueryURL(map[string]string{"scope": "ALL", "limit": "abc"}),
	}
	for _, path := range badQueries {
		resp, payload := f.doAs(t, "leader", http.MethodGet, path, nil)
		requireW4Problem(t, resp, payload, http.StatusBadRequest, "INVALID_ARGUMENT")
	}
	// 正常边界：1..100 都合法（100 为契约上限）。
	boundary := fetchContestsPage(t, f, "leader", contestQueryURL(map[string]string{"scope": "ALL", "limit": "100"}))
	requireContestNames(t, boundary, wantC0...)
	resp, payload = f.doAnonymous(t, http.MethodGet, "/api/contests?scope=ALL", nil)
	requireW4Problem(t, resp, payload, http.StatusUnauthorized, "UNAUTHENTICATED")
}
