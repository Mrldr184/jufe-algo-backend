package app

// 插件分页写入（08 §2.9-5）。洛谷/QOJ 都有全历史流水，插件页只写
// ojdata.submissions 这一张事实表；派生三数由视图 v_platform_totals /
// v_solved_problems 现算，插件页不写任何汇总（08 §2.9-5）。
//
// 事务纪律：本方法不新开事务。所有写入都落在调用方 platform/db.WithTx 传入的
// ambient tx（repo 从 ctx 解析 pgx.Tx），页回执/会话进度与事实行同生共死。

import (
	"context"
	"fmt"
	"strings"
	"time"

	"jufe-algo/internal/ojkit"
)

// PluginPageRecord is one submission reported by the browser plugin.
type PluginPageRecord struct {
	ExternalSubmitID string
	ProblemKey       string
	ProblemName      string
	Verdict          string
	Language         string
	ContestID        string
	SubmittedAt      time.Time
}

// PluginIngestRepo is the narrow capability a plugin page needs: it must report
// whether the row was actually inserted (an ON CONFLICT replay reports false) so the
// page receipt can count accepted rows. It stays separate from IngestRepo so the
// server-side ingest path and its fakes are untouched.
type PluginIngestRepo interface {
	InsertSubmissionReturning(ctx context.Context, userID string, sub NewSubmission) (bool, error)
}

// IngestPluginPage writes one plugin page in the caller's transaction and returns the
// number of newly inserted submissions (a replayed page counts zero).
func (s *IngestService) IngestPluginPage(ctx context.Context, userID, platform string, records []PluginPageRecord) (int, error) {
	writer, ok := s.repo.(PluginIngestRepo)
	if !ok {
		return 0, fmt.Errorf("ingest: repository does not support plugin page writes")
	}
	submissions, err := normalizePluginPage(userID, platform, records)
	if err != nil {
		return 0, err
	}
	accepted := 0
	for _, sub := range submissions {
		inserted, err := writer.InsertSubmissionReturning(ctx, userID, sub)
		if err != nil {
			return 0, err
		}
		if inserted {
			accepted++
		}
	}
	return accepted, nil
}

// normalizePluginPage validates the owner/platform and canonicalizes every record
// through the same rules as the server-side ingest path.
func normalizePluginPage(userID, platform string, records []PluginPageRecord) ([]NewSubmission, error) {
	if strings.TrimSpace(userID) == "" {
		return nil, fmt.Errorf("ingest: user id is empty")
	}
	parsed, err := pluginPlatform(platform)
	if err != nil {
		return nil, err
	}
	out := make([]NewSubmission, 0, len(records))
	for _, record := range records {
		sub, err := normalizeSubmission(parsed, NewSubmission{
			ExternalSubmitID: record.ExternalSubmitID, ProblemKey: record.ProblemKey,
			ProblemName: record.ProblemName, Verdict: record.Verdict,
			Language: record.Language, SubmittedAt: record.SubmittedAt, ContestID: record.ContestID,
		})
		if err != nil {
			return nil, err
		}
		out = append(out, sub)
	}
	return out, nil
}

// pluginPlatform accepts only the two browser-plugin platforms (contract
// PluginPlatform: LUOGU/QOJ). Any other platform would write facts the ingest path
// never fetches, so it fails closed before the first write.
func pluginPlatform(platform string) (ojkit.Platform, error) {
	parsed, ok := ojkit.PlatformOf(platform)
	if !ok {
		return "", fmt.Errorf("ingest: unknown platform %q", platform)
	}
	if parsed != ojkit.LuoGu && parsed != ojkit.QOJ {
		return "", fmt.Errorf("ingest: platform %q is not plugin-sync capable", platform)
	}
	return parsed, nil
}
