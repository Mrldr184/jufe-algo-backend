package leetcode

// Batch assembly for the shared fetch contract (fetch.Batch).
//
// Real fetched rows only: a malformed row is skipped, and a non-empty window in
// which no row is usable fails the fetch instead of writing a padded batch. When
// the recent window is downgraded the accepted rows are genuinely accepted
// submissions (recentACSubmissions returns AC only), so "AC" is the truthful raw
// verdict there rather than a synthesized guess.

import (
	"strconv"
	"strings"
	"time"

	"jufe-algo/internal/oji/internal/fetch"
	"jufe-algo/internal/ojkit"
)

const (
	// recentLogsSourceRecentSubmissions marks the normal 30-row all-status window.
	recentLogsSourceRecentSubmissions = "recent_submissions"
	// recentLogsSourceRecentAC marks the degraded 15-row AC-only window.
	recentLogsSourceRecentAC = "recent_ac"
	// recentSubmissionLimit is the documented size of the recentSubmissions window.
	recentSubmissionLimit = 30
	// recentACSubmissionLimit is the documented size of the recentACSubmissions
	// fallback window (15 accepted rows).
	recentACSubmissionLimit = 15
)

// apiQuestion mirrors question{titleSlug,title,translatedTitle,questionFrontendId}.
type apiQuestion struct {
	TitleSlug          string `json:"titleSlug"`
	Title              string `json:"title"`
	TranslatedTitle    string `json:"translatedTitle"`
	QuestionFrontendID string `json:"questionFrontendId"`
}

// profileProgress mirrors submissionProgress.
type profileProgress struct {
	ACTotal          int64 `json:"acTotal"`
	TotalSubmissions int64 `json:"totalSubmissions"`
	ACSubmissions    int64 `json:"acSubmissions"`
}

// recentSubmission is one platform-independent recent row.
type recentSubmission struct {
	ID          string
	Verdict     string
	Language    string
	SubmittedAt int64
	Question    *apiQuestion
}

// snapshot is one resolved aggregate plus recent window.
type snapshot struct {
	progress profileProgress
	recent   []recentSubmission
	source   string
}

// buildBatch converts the snapshot into the shared fetch contract.
func buildBatch(snapshot snapshot) (fetch.Batch, error) {
	submissions := make([]fetch.Submission, 0, len(snapshot.recent))
	seen := make(map[string]struct{}, len(snapshot.recent))
	for _, row := range snapshot.recent {
		submission, ok := mapSubmission(row)
		if !ok {
			continue
		}
		if _, duplicate := seen[submission.ExternalSubmitID]; duplicate {
			continue
		}
		seen[submission.ExternalSubmitID] = struct{}{}
		submissions = append(submissions, submission)
	}
	if len(snapshot.recent) > 0 && len(submissions) == 0 {
		// A non-empty window where nothing parses means the page layout changed.
		return fetch.Batch{}, fetch.NewFailure(fetch.FailureParse, platformName, nil)
	}
	aggregate := &fetch.Aggregate{
		TotalAC:          nonNegative(snapshot.progress.ACTotal),
		TotalSubmits:     nonNegative(snapshot.progress.TotalSubmissions),
		ACSubmits:        nonNegative(snapshot.progress.ACSubmissions),
		RecentLogsSource: snapshot.source,
	}
	return fetch.Batch{
		Platform:    string(ojkit.LeetCode),
		Submissions: submissions,
		Solved:      fetch.DeriveSolved(submissions, isAcceptedVerdict),
		Aggregate:   aggregate,
		FullHistory: false,
	}, nil
}

// mapSubmission maps one real row; a row without identity/time is not usable.
func mapSubmission(row recentSubmission) (fetch.Submission, bool) {
	id := strings.TrimSpace(row.ID)
	verdict := strings.TrimSpace(row.Verdict)
	if id == "" || verdict == "" || row.SubmittedAt <= 0 || row.Question == nil {
		return fetch.Submission{}, false
	}
	key, ok := ojkit.CanonicalKey(ojkit.LeetCode, row.Question.TitleSlug)
	if !ok {
		return fetch.Submission{}, false
	}
	return fetch.Submission{
		ExternalSubmitID: id,
		ProblemKey:       key,
		ProblemName:      displayName(row.Question, key),
		Verdict:          verdict,
		Language:         leetcodeLanguage(row.Language),
		SubmittedAt:      time.Unix(row.SubmittedAt, 0).UTC(),
	}, true
}

// displayName prefers the Chinese title, then the English title, then the slug.
func displayName(question *apiQuestion, fallback string) string {
	if title := strings.TrimSpace(question.TranslatedTitle); title != "" {
		return title
	}
	if title := strings.TrimSpace(question.Title); title != "" {
		return title
	}
	return fallback
}

// formatSubmitID renders the numeric id of a degraded AC row ("" when invalid).
func formatSubmitID(id int64) string {
	if id <= 0 {
		return ""
	}
	return strconv.FormatInt(id, 10)
}

// nonNegative clamps a nonsensical negative aggregate to zero.
func nonNegative(value int64) int64 {
	if value < 0 {
		return 0
	}
	return value
}

// isAcceptedVerdict recognizes the AC enum (A_10, 《数据从哪里来》) and the aliases used
// by the batch contract; only these feed DeriveSolved.
func isAcceptedVerdict(verdict string) bool {
	switch strings.ToUpper(strings.TrimSpace(verdict)) {
	case "A_10", "AC", "ACCEPTED", "OK":
		return true
	default:
		return false
	}
}

// leetcodeLanguage maps SubmissionLang enum ids to display names (the public
// languageList does not cover historical languages, so the table is complete by
// construction; unknown ids pass through unchanged instead of being invented).
func leetcodeLanguage(code string) string {
	key := strings.ToUpper(strings.TrimSpace(code))
	// Kept in the function body on purpose: no package-level mutable state.
	names := [...]struct{ code, name string }{
		{"A_0", "C++"}, {"A_1", "Java"}, {"A_2", "Python"}, {"A_3", "MySQL"},
		{"A_4", "C"}, {"A_5", "C#"}, {"A_6", "JavaScript"}, {"A_7", "Ruby"},
		{"A_8", "Bash"}, {"A_9", "Swift"}, {"A_10", "Go"}, {"A_11", "Python3"},
		{"A_12", "Scala"}, {"A_13", "Kotlin"}, {"A_14", "MS SQL Server"},
		{"A_15", "Oracle"}, {"A_16", "HTML"}, {"A_17", "PythonML"},
		{"A_18", "Rust"}, {"A_19", "PHP"}, {"A_20", "TypeScript"},
		{"A_21", "Racket"}, {"A_22", "Erlang"}, {"A_23", "Elixir"},
		{"A_24", "Dart"}, {"A_25", "PythonData"}, {"A_28", "PostgreSQL"},
		{"A_29", "Cangjie"},
	}
	for _, entry := range names {
		if entry.code == key {
			return entry.name
		}
	}
	return strings.TrimSpace(code)
}
