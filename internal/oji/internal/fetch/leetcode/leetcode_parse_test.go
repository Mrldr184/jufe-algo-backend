package leetcode

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"jufe-algo/internal/oji/internal/fetch"
)

func TestParseCalendarShapes(t *testing.T) {
	type dayCount struct {
		year, month, day int
		submits          int32
	}
	cases := []struct {
		name    string
		body    string
		want    []dayCount
		wantErr bool
	}{
		{
			name: "unquoted object skips zero counts",
			body: `{"1704067200":3,"1704153600":0,"1704240000":5}`,
			want: []dayCount{{2024, 1, 1, 3}, {2024, 1, 3, 5}},
		},
		{
			name: "quoted object",
			body: `"{\"1704067200\":2}"`,
			want: []dayCount{{2024, 1, 1, 2}},
		},
		{
			name: "quoted empty string",
			body: `""`,
			want: nil,
		},
		{
			name: "null object",
			body: `null`,
			want: nil,
		},
		{
			name: "non integer key skipped",
			body: `{"not-a-day":9,"1704067200":1}`,
			want: []dayCount{{2024, 1, 1, 1}},
		},
		{
			name: "negative count skipped",
			body: `{"1704067200":-2}`,
			want: nil,
		},
		{
			name: "same utc day summed",
			body: `{"1704067200":2,"1704070800":3}`,
			want: []dayCount{{2024, 1, 1, 5}},
		},
		{name: "empty body", body: "", wantErr: true},
		{name: "invalid json", body: "{", wantErr: true},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			daily, err := parseCalendar([]byte(test.body))
			if test.wantErr {
				if err == nil {
					t.Fatalf("expected an error, got daily=%+v", daily)
				}
				return
			}
			if err != nil {
				t.Fatalf("parseCalendar returned error: %v", err)
			}
			if len(daily) != len(test.want) {
				t.Fatalf("daily = %+v, want %d entries", daily, len(test.want))
			}
			for index, want := range test.want {
				if daily[index].Date.Year() != want.year || int(daily[index].Date.Month()) != want.month ||
					daily[index].Date.Day() != want.day || daily[index].Submits != want.submits {
					t.Errorf("daily[%d] = %+v, want %+v", index, daily[index], want)
				}
				if location := daily[index].Date.Location().String(); location != "Asia/Shanghai" {
					t.Errorf("daily[%d] location = %q, want Asia/Shanghai", index, location)
				}
			}
		})
	}
}

func TestDecodeCalendarQuotedRoundTrip(t *testing.T) {
	inner := map[string]int64{"1704067200": 4}
	encoded, err := json.Marshal(inner)
	if err != nil {
		t.Fatalf("marshal inner calendar: %v", err)
	}
	quoted, err := json.Marshal(string(encoded))
	if err != nil {
		t.Fatalf("marshal quoted calendar: %v", err)
	}
	counts, err := decodeCalendar(quoted)
	if err != nil {
		t.Fatalf("decodeCalendar returned error: %v", err)
	}
	if !reflect.DeepEqual(counts, inner) {
		t.Fatalf("counts = %v, want %v", counts, inner)
	}
}

func TestDecodeRecentSubmissionsShapes(t *testing.T) {
	cases := []struct {
		name       string
		raw        string
		wantOK     bool
		wantLength int
	}{
		{name: "null degrades", raw: `null`, wantOK: false},
		{name: "missing degrades", raw: "", wantOK: false},
		{name: "malformed degrades", raw: "{", wantOK: false},
		{name: "empty array is available", raw: "[]", wantOK: true, wantLength: 0},
		{
			name:       "array maps rows",
			raw:        `[{"id":"1","status":"A_10","lang":"A_10","submitTime":100,"question":{"titleSlug":"two-sum"}}]`,
			wantOK:     true,
			wantLength: 1,
		},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			rows, ok := decodeRecentSubmissions([]byte(test.raw))
			if ok != test.wantOK {
				t.Fatalf("ok = %v, want %v", ok, test.wantOK)
			}
			if len(rows) != test.wantLength {
				t.Fatalf("rows = %+v, want %d", rows, test.wantLength)
			}
		})
	}
}

func TestRetryDelayBacksOffAndCaps(t *testing.T) {
	cases := []struct {
		base    time.Duration
		attempt int
		want    time.Duration
	}{
		{base: time.Second, attempt: 1, want: time.Second},
		{base: time.Second, attempt: 2, want: 2 * time.Second},
		{base: time.Second, attempt: 3, want: 4 * time.Second},
		{base: time.Second, attempt: 9, want: maxRetryDelay},
		{base: 0, attempt: 2, want: 0},
	}
	for _, test := range cases {
		if got := retryDelay(test.base, test.attempt); got != test.want {
			t.Errorf("retryDelay(%v, %d) = %v, want %v", test.base, test.attempt, got, test.want)
		}
	}
}

func TestLanguageMapping(t *testing.T) {
	cases := map[string]string{
		"A_10": "Go",
		"a_11": "Python3",
		"A_20": "TypeScript",
		"A_99": "A_99",
		"":     "",
		"C++":  "C++",
	}
	for code, want := range cases {
		if got := leetcodeLanguage(code); got != want {
			t.Errorf("leetcodeLanguage(%q) = %q, want %q", code, got, want)
		}
	}
}

func TestBuildBatchNeverPadsSubmissions(t *testing.T) {
	snapshot := snapshot{
		progress: profileProgress{ACTotal: 7, TotalSubmissions: 9, ACSubmissions: 8},
		source:   recentLogsSourceRecentSubmissions,
	}
	daily := []fetch.DailyStat{{Date: shanghaiMidnight(2024, 1, 1), Submits: 2}}
	batch, err := buildBatch(snapshot, daily)
	if err != nil {
		t.Fatalf("buildBatch returned error: %v", err)
	}
	if batch.Platform != "LeetCode" || batch.FullHistory {
		t.Fatalf("batch meta = %+v", batch)
	}
	if len(batch.Submissions) != 0 || len(batch.Solved) != 0 {
		t.Fatalf("empty snapshot produced rows: %+v", batch)
	}
	if batch.Aggregate == nil || batch.Aggregate.TotalAC != 7 || batch.Aggregate.RecentLogsSource != recentLogsSourceRecentSubmissions {
		t.Fatalf("aggregate = %+v", batch.Aggregate)
	}
	if len(batch.Daily) != 1 || !batch.Daily[0].Date.Equal(shanghaiMidnight(2024, 1, 1)) {
		t.Fatalf("daily = %+v", batch.Daily)
	}
}

func TestBuildBatchSkipsUnusableRowsButKeepsRealOnes(t *testing.T) {
	snapshot := snapshot{
		progress: profileProgress{ACTotal: 1, TotalSubmissions: 2, ACSubmissions: 1},
		recent: []recentSubmission{
			{ID: "", Verdict: "", SubmittedAt: 0, Question: nil},
			{
				ID:          "1",
				Verdict:     "A_10",
				Language:    "A_10",
				SubmittedAt: 1700000000,
				Question:    &apiQuestion{TitleSlug: "two-sum", TranslatedTitle: "两数之和"},
			},
		},
		source: recentLogsSourceRecentSubmissions,
	}
	batch, err := buildBatch(snapshot, nil)
	if err != nil {
		t.Fatalf("buildBatch returned error: %v", err)
	}
	if len(batch.Submissions) != 1 {
		t.Fatalf("submissions = %+v, want the single usable row", batch.Submissions)
	}
	if len(batch.Solved) != 1 || batch.Solved[0].ProblemKey != "two-sum" {
		t.Fatalf("solved = %+v", batch.Solved)
	}
}

func TestBuildBatchRejectsAllUnusableRows(t *testing.T) {
	snapshot := snapshot{
		progress: profileProgress{},
		recent:   []recentSubmission{{ID: "", Verdict: "", SubmittedAt: 0, Question: nil}},
		source:   recentLogsSourceRecentSubmissions,
	}
	if _, err := buildBatch(snapshot, nil); err == nil {
		t.Fatal("expected an error when a non-empty window has no usable row")
	}
}

func TestRecentWindowsAreCapped(t *testing.T) {
	var window strings.Builder
	window.WriteString("[")
	for index := 0; index < recentSubmissionLimit+1; index++ {
		if index > 0 {
			window.WriteString(",")
		}
		fmt.Fprintf(&window, `{"id":"%d","status":"A_11","submitTime":%d}`, index+1, 1700000000+index)
	}
	window.WriteString("]")
	rows, ok := decodeRecentSubmissions([]byte(window.String()))
	if !ok || len(rows) != recentSubmissionLimit {
		t.Fatalf("recent window rows = %d (ok=%v), want %d", len(rows), ok, recentSubmissionLimit)
	}

	var fallback strings.Builder
	fallback.WriteString(`{"data":{"recentACSubmissions":[`)
	for index := 0; index < recentACSubmissionLimit+1; index++ {
		if index > 0 {
			fallback.WriteString(",")
		}
		fmt.Fprintf(&fallback, `{"submissionId":%d,"submitTime":%d,"lang":"C++"}`, index+1, 1700000000+index)
	}
	fallback.WriteString("]}}")
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		_, _ = writer.Write([]byte(fallback.String()))
	}))
	defer server.Close()
	fetcher := New(WithBaseURL(server.URL), WithHTTPDoer(server.Client()), WithRateLimit(0), WithRetry(1, 0))
	recent, err := fetcher.fetchRecentAC(t.Context(), "tester")
	if err != nil {
		t.Fatalf("fetchRecentAC returned error: %v", err)
	}
	if len(recent) != recentACSubmissionLimit {
		t.Fatalf("recent AC rows = %d, want %d", len(recent), recentACSubmissionLimit)
	}
}

func TestFetchQuotedCalendarFixture(t *testing.T) {
	backend := newFakeBackend(t, "calendar_quoted.json")
	backend.fixtures["leetcodeAggregate"] = "recent_ok.json"
	fetcher := newTestFetcher(t, backend)

	batch, err := fetcher.Fetch(t.Context(), fetch.Request{Username: "tester"})
	if err != nil {
		t.Fatalf("Fetch returned error: %v", err)
	}
	if len(batch.Daily) != 2 {
		t.Fatalf("daily = %+v, want two days", batch.Daily)
	}
	if !batch.Daily[0].Date.Equal(shanghaiMidnight(2024, 1, 1)) || batch.Daily[0].Submits != 2 {
		t.Errorf("daily[0] = %+v", batch.Daily[0])
	}
	if !batch.Daily[1].Date.Equal(shanghaiMidnight(2024, 1, 4)) || batch.Daily[1].Submits != 4 {
		t.Errorf("daily[1] = %+v", batch.Daily[1])
	}
}
