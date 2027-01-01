package domain_test

// 插件同步纯规则测试：digest / restart / limits / 完成判定。

import (
	"encoding/hex"
	"errors"
	"reflect"
	"testing"
	"time"

	"jufe-algo/internal/oji/internal/domain"
)

func TestPluginSyncPageDigest(t *testing.T) {
	t.Parallel()
	base := time.UnixMilli(1700000000123)
	cases := []struct {
		name    string
		records []domain.PluginSyncRecordDigest
		want    string
	}{
		{name: "empty page", want: "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"},
		{name: "one record", records: []domain.PluginSyncRecordDigest{{
			ExternalSubmitID: "s1", ProblemKey: "P1001", Verdict: "AC", SubmittedAt: base,
		}}, want: "37d69793ea2c6443d9f3e40d0473e7fb2486407d11a48cf56677125b95dec5c2"},
		{name: "two records use 0x1e between records only", records: []domain.PluginSyncRecordDigest{
			{ExternalSubmitID: "s1", ProblemKey: "P1001", Verdict: "AC", SubmittedAt: base},
			{ExternalSubmitID: "s2", ProblemKey: "P1002", Verdict: "WA", SubmittedAt: base.Add(333 * time.Millisecond)},
		}, want: "98f1b3738f03417a17b986c1545b5480eeb92adcb8ccf53268ffb800937de554"},
		{name: "utf-8 problem key", records: []domain.PluginSyncRecordDigest{{
			ExternalSubmitID: "s3", ProblemKey: "洛谷-P1001", Verdict: "AC", SubmittedAt: base.Add(666 * time.Millisecond),
		}}, want: "067ca3f61222b68d70335d336c38f5229b7cdd7c531b9ce741d031750155af14"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := domain.PluginSyncPageDigest(tc.records); got != tc.want {
				t.Fatalf("digest = %s, want %s", got, tc.want)
			}
		})
	}
}

func TestCheckPluginSyncPageMatrix(t *testing.T) {
	t.Parallel()
	limits := domain.SyncLimits{PerPage: 20, MaxPages: 500, MaxRecords: 10000}
	base := func() domain.PluginSyncPageState {
		return domain.PluginSyncPageState{
			ExpectedPage: 3, MaxRestart: 0, PagesReceived: 2, RecordsReceived: 40,
			RemoteCount: 100, Limits: limits,
		}
	}
	mutate := func(fn func(*domain.PluginSyncPageState)) domain.PluginSyncPageState {
		s := base()
		fn(&s)
		return s
	}
	cases := []struct {
		name  string
		state domain.PluginSyncPageState
		in    domain.PluginSyncPageInput
		want  domain.PluginSyncPageOutcome
		err   error
	}{
		{name: "normal next page",
			state: mutate(func(s *domain.PluginSyncPageState) { s.ExpectedPage, s.PagesReceived, s.RecordsReceived = 2, 1, 20 }),
			in:    domain.PluginSyncPageInput{Page: 2, RecordsCount: 20, Digest: "d2", HasNext: true},
			want:  domain.PluginSyncPageOutcome{Ingest: true, NextExpectedPage: 3}},
		{name: "duplicate exact expected page", state: base(),
			in:   domain.PluginSyncPageInput{Page: 3, RecordsCount: 2, Digest: "d3", HasNext: true, HasReceipt: true, ReceiptDigest: "d3"},
			want: domain.PluginSyncPageOutcome{Duplicate: true, NextExpectedPage: 3}},
		{name: "duplicate replay expected-1", state: base(),
			in:   domain.PluginSyncPageInput{Page: 2, RecordsCount: 2, Digest: "d2", HasNext: true, HasReceipt: true, ReceiptDigest: "d2"},
			want: domain.PluginSyncPageOutcome{Duplicate: true, NextExpectedPage: 3}},
		{name: "restart on changed expected-1", state: base(),
			in:   domain.PluginSyncPageInput{Page: 2, RecordsCount: 2, Digest: "new", HasNext: true, HasReceipt: true, ReceiptDigest: "old"},
			want: domain.PluginSyncPageOutcome{Restart: true, RestartIndex: 1, Ingest: true, NextExpectedPage: 1}},
		{name: "restart on changed expected page", state: base(),
			in:   domain.PluginSyncPageInput{Page: 3, RecordsCount: 2, Digest: "new", HasNext: true, HasReceipt: true, ReceiptDigest: "old"},
			want: domain.PluginSyncPageOutcome{Restart: true, RestartIndex: 1, Ingest: true, NextExpectedPage: 1}},
		{name: "missing expected-1 receipt restarts", state: base(),
			in:   domain.PluginSyncPageInput{Page: 2, RecordsCount: 2, Digest: "d2", HasNext: true},
			want: domain.PluginSyncPageOutcome{Restart: true, RestartIndex: 1, Ingest: true, NextExpectedPage: 1}},
		{name: "restart limit exceeded",
			state: mutate(func(s *domain.PluginSyncPageState) { s.ExpectedPage, s.MaxRestart = 2, domain.PluginSyncMaxRestarts }),
			in:    domain.PluginSyncPageInput{Page: 1, RecordsCount: 1, Digest: "new", HasNext: true, HasReceipt: true, ReceiptDigest: "old"},
			want:  domain.PluginSyncPageOutcome{Terminated: true, TerminationReason: domain.PluginSyncTerminationRestartExceeded, RestartIndex: domain.PluginSyncMaxRestarts, NextExpectedPage: 2}},
		{name: "single page number over max pages",
			state: mutate(func(s *domain.PluginSyncPageState) { s.Limits.MaxPages = 2 }),
			in:    domain.PluginSyncPageInput{Page: 3, RecordsCount: 1, Digest: "d3", HasNext: true},
			want:  domain.PluginSyncPageOutcome{Terminated: true, TerminationReason: domain.PluginSyncTerminationPageLimit, NextExpectedPage: 3}},
		{name: "cumulative pages over limit",
			state: mutate(func(s *domain.PluginSyncPageState) { s.Limits.MaxPages = 2 }),
			in:    domain.PluginSyncPageInput{Page: 3, RecordsCount: 1, Digest: "d3", HasNext: true},
			want:  domain.PluginSyncPageOutcome{Terminated: true, TerminationReason: domain.PluginSyncTerminationPageLimit, NextExpectedPage: 3}},
		{name: "cumulative records over limit",
			state: mutate(func(s *domain.PluginSyncPageState) { s.Limits.MaxRecords = 41 }),
			in:    domain.PluginSyncPageInput{Page: 3, RecordsCount: 2, Digest: "d3", HasNext: true},
			want:  domain.PluginSyncPageOutcome{Terminated: true, TerminationReason: domain.PluginSyncTerminationRecordLimit, NextExpectedPage: 3}},
		{name: "per page over limit", state: base(),
			in: domain.PluginSyncPageInput{Page: 3, RecordsCount: 21, Digest: "d3", HasNext: true}, err: domain.ErrPluginSyncPageInvalid},
		{name: "page zero", state: base(),
			in: domain.PluginSyncPageInput{Page: 0, RecordsCount: 1, Digest: "d0", HasNext: true}, err: domain.ErrPluginSyncPageInvalid},
		{name: "page order invalid", state: base(),
			in: domain.PluginSyncPageInput{Page: 5, RecordsCount: 1, Digest: "d5", HasNext: true}, err: domain.ErrPluginSyncPageOrder},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := domain.CheckPluginSyncPage(tc.state, tc.in)
			if tc.err != nil {
				if !errors.Is(err, tc.err) {
					t.Fatalf("err = %v, want %v", err, tc.err)
				}
				return
			}
			if err != nil || !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("outcome = %+v err=%v, want %+v", got, err, tc.want)
			}
		})
	}
}

func TestPluginSyncCompletion(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name        string
		remoteCount int64
		records     int64
		hasNext     bool
		wantDone    bool
		wantReason  string
	}{
		{"remote end wins", 100, 1, false, true, domain.PluginSyncCompletionRemoteEnd},
		{"remote count reached", 10, 10, true, true, domain.PluginSyncCompletionRemoteCount},
		{"remote count unknown", 0, 10, true, false, ""},
		{"below remote count", 10, 9, true, false, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			done, reason := domain.PluginSyncComplete(tc.remoteCount, tc.records, tc.hasNext)
			if done != tc.wantDone || reason != tc.wantReason {
				t.Fatalf("complete = (%v,%q), want (%v,%q)", done, reason, tc.wantDone, tc.wantReason)
			}
		})
	}
}

func hexDecode(value string) ([]byte, error) { return hex.DecodeString(value) }

func TestNewPluginSyncTokenIsRandomHex(t *testing.T) {
	t.Parallel()
	first, err := domain.NewPluginSyncToken()
	if err != nil {
		t.Fatalf("token: %v", err)
	}
	second, err := domain.NewPluginSyncToken()
	if err != nil {
		t.Fatalf("token: %v", err)
	}
	if len(first) != 64 || len(second) != 64 || first == second {
		t.Fatalf("tokens = %q / %q, want two distinct 64-char hex strings", first, second)
	}
	if _, err := hexDecode(first); err != nil {
		t.Fatalf("token is not hex: %v", err)
	}
}
