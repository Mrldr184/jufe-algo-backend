package app

// 插件分页写入（《数据从哪里来》）。洛谷/QOJ 都有全历史流水，插件页只写
// ojdata.submissions 这一张事实表；派生三数由视图 v_platform_totals /
// v_solved_problems 现算，插件页不写任何汇总（《数据从哪里来》）。
//
// 事务纪律：本方法不新开事务。所有写入都落在调用方 platform/db.WithTx 传入的
// ambient tx（repo 从 ctx 解析 pgx.Tx），页回执/会话进度与事实行同生共死。

import (
	"context"
	"fmt"
	"strings"
	"time"

	"jufe-algo/internal/ojcatalog"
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
// page receipt can count accepted rows. It can also correct a row that was stored as
// UNKNOWN once the plugin reports a terminal verdict, and correct the language of an
// existing LUOGU row during the bounded backfill window (only that column).
type PluginIngestRepo interface {
	InsertSubmissionReturning(ctx context.Context, userID string, sub NewSubmission) (bool, error)
	CorrectPluginSubmission(ctx context.Context, userID string, sub NewSubmission) error
	UpdatePluginSubmissionLanguage(ctx context.Context, userID, platform, externalSubmitID, language string) error
}

// IngestPluginPage writes one plugin page in the caller's transaction and returns the
// number of newly inserted submissions (a replayed page counts zero). A conflicting
// row that is still UNKNOWN (first seen while judging or with an unrecognized raw
// status) is corrected in place when this page carries a terminal verdict; terminal
// rows are never overwritten, and the correction never counts as accepted. While the
// configured window is open, a conflicted LUOGU row whose stored language is still
// blank or a legacy fallback (Others/C++) may have only its language replaced by an
// explicit language reported by the plugin; conflicts never count as accepted and
// every other column stays untouched.
func (s *IngestService) IngestPluginPage(ctx context.Context, userID, platform string,
	records []PluginPageRecord, languageBackfillUntil time.Time) (int, error) {
	writer, ok := s.repo.(PluginIngestRepo)
	if !ok {
		return 0, fmt.Errorf("ingest: repository does not support plugin page writes")
	}
	submissions, parsed, err := normalizePluginPage(userID, platform, records)
	if err != nil {
		return 0, err
	}
	backfill := pluginLanguageBackfillEnabled(s.clock, parsed, languageBackfillUntil)
	accepted := 0
	for _, sub := range submissions {
		inserted, err := writer.InsertSubmissionReturning(ctx, userID, sub)
		if err != nil {
			return 0, err
		}
		if inserted {
			accepted++
			continue
		}
		if pluginVerdictTerminal(sub.Verdict) {
			if err := writer.CorrectPluginSubmission(ctx, userID, sub); err != nil {
				return 0, err
			}
		}
		if !backfill {
			continue
		}
		language, ok := backfillLanguage(sub.Language)
		if !ok {
			continue
		}
		if err := writer.UpdatePluginSubmissionLanguage(ctx, userID, sub.Platform, sub.ExternalSubmitID, language); err != nil {
			return 0, err
		}
	}
	return accepted, nil
}

// pluginVerdictTerminal reports a normalized verdict that is a judge outcome rather
// than UNKNOWN. Only terminal verdicts may replace a stored UNKNOWN row.
func pluginVerdictTerminal(verdict string) bool {
	return verdict != "" && verdict != "UNKNOWN"
}

// pluginLanguageBackfillEnabled bounds the history-language correction to platforms
// whose catalogue entry enables LanguageBackfill and to the configured half-open
// window [zero, until): only while now < until may a plugin page resync overwrite
// the language of an existing row. Outside the window conflicts remain insert-only
// so replayed pages never mutate stored history.
func pluginLanguageBackfillEnabled(clk Clock, platform ojkit.Platform, until time.Time) bool {
	if !ojcatalog.SupportsLanguageBackfill(platform) || until.IsZero() || clk == nil {
		return false
	}
	return clk.Now().Before(until)
}

// backfillLanguage accepts only an explicit language from the plugin: blank or the
// legacy "Others" fallback must never overwrite a stored language.
func backfillLanguage(reported string) (string, bool) {
	language := strings.TrimSpace(reported)
	if language == "" || strings.EqualFold(language, "Others") {
		return "", false
	}
	return language, true
}

// normalizePluginPage validates the owner/platform and canonicalizes every record
// through the same rules as the server-side ingest path.
func normalizePluginPage(userID, platform string, records []PluginPageRecord) ([]NewSubmission, ojkit.Platform, error) {
	if strings.TrimSpace(userID) == "" {
		return nil, "", fmt.Errorf("ingest: user id is empty")
	}
	parsed, err := pluginPlatform(platform)
	if err != nil {
		return nil, "", err
	}
	out := make([]NewSubmission, 0, len(records))
	for _, record := range records {
		sub, err := normalizeSubmission(parsed, NewSubmission{
			ExternalSubmitID: record.ExternalSubmitID, ProblemKey: record.ProblemKey,
			ProblemName: record.ProblemName, Verdict: record.Verdict,
			Language: record.Language, SubmittedAt: record.SubmittedAt, ContestID: record.ContestID,
		})
		if err != nil {
			return nil, "", err
		}
		out = append(out, sub)
	}
	return out, parsed, nil
}

// pluginPlatform accepts exactly the platforms whose catalogue channel is PLUGIN
// (contract PluginPlatform is derived from the same catalogue in ojcatalog tests).
// Any other platform would write facts the plugin path never fetches, so it fails
// closed before the first write.
func pluginPlatform(platform string) (ojkit.Platform, error) {
	parsed, ok := ojkit.PlatformOf(platform)
	if !ok {
		return "", fmt.Errorf("ingest: unknown platform %q", platform)
	}
	spec, ok := ojcatalog.ByLegacy(parsed)
	if !ok || spec.Channel != ojcatalog.ChannelPlugin {
		return "", fmt.Errorf("ingest: platform %q is not plugin-sync capable", platform)
	}
	return parsed, nil
}
