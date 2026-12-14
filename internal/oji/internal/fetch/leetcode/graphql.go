package leetcode

// GraphQL contract for leetcode.cn (《数据从哪里来》).
//
// The schema is not a public contract: every decode failure is surfaced to the
// caller, and the recent-submission field is decoded through json.RawMessage so a
// null/missing/renamed field degrades to the AC-only endpoint instead of being
// mistaken for "no recent submissions".

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"

	"jufe-algo/internal/oji/internal/fetch"
)

const mergedQuery = `query leetcodeAggregate($userSlug: String!) {
  userProfilePublicProfile(userSlug: $userSlug) {
    submissionProgress { acTotal totalSubmissions acSubmissions }
  }
  recentSubmissions(userSlug: $userSlug) {
    id
    status
    lang
    submitTime
    question { titleSlug title translatedTitle questionFrontendId }
  }
}`

const profileQuery = `query userPublicProfile($userSlug: String!) {
  userProfilePublicProfile(userSlug: $userSlug) {
    submissionProgress { acTotal totalSubmissions acSubmissions }
  }
}`

const recentACQuery = `query recentACSubmissions($userSlug: String!) {
  recentACSubmissions(userSlug: $userSlug) {
    submissionId
    submitTime
    lang
    question { titleSlug title translatedTitle questionFrontendId }
  }
}`

// graphQLPayload is one anonymous GraphQL POST body.
type graphQLPayload struct {
	Query         string            `json:"query"`
	Variables     map[string]string `json:"variables"`
	OperationName string            `json:"operationName"`
}

// graphQLError is one entry of the top-level errors array.
type graphQLError struct {
	Message string `json:"message"`
}

// profileEnvelope wraps submissionProgress.
type profileEnvelope struct {
	SubmissionProgress *profileProgress `json:"submissionProgress"`
}

// mergedResponse is the merged profile+recent-submissions document.
type mergedResponse struct {
	Data struct {
		UserProfilePublicProfile *profileEnvelope `json:"userProfilePublicProfile"`
		RecentSubmissions        json.RawMessage  `json:"recentSubmissions"`
	} `json:"data"`
	Errors []graphQLError `json:"errors"`
}

// profileResponse is the profile-only fallback document.
type profileResponse struct {
	Data struct {
		UserProfilePublicProfile *profileEnvelope `json:"userProfilePublicProfile"`
	} `json:"data"`
	Errors []graphQLError `json:"errors"`
}

// apiRecentSubmission mirrors one recentSubmissions element.
type apiRecentSubmission struct {
	ID         string       `json:"id"`
	Status     string       `json:"status"`
	Lang       string       `json:"lang"`
	SubmitTime int64        `json:"submitTime"`
	Question   *apiQuestion `json:"question"`
}

// recentACResponse mirrors the degraded recentACSubmissions document.
type recentACResponse struct {
	Data struct {
		RecentACSubmissions []struct {
			SubmissionID int64        `json:"submissionId"`
			SubmitTime   int64        `json:"submitTime"`
			Lang         string       `json:"lang"`
			Question     *apiQuestion `json:"question"`
		} `json:"recentACSubmissions"`
	} `json:"data"`
	Errors []graphQLError `json:"errors"`
}

// mergedResult is one decoded merged document. recentAvailable is false when the
// recent window is unusable (null, missing or malformed) and the caller must
// degrade to the AC-only endpoint.
type mergedResult struct {
	progress        profileProgress
	recent          []recentSubmission
	recentAvailable bool
}

// fetchMerged queries the profile and the 30-row recent window in one request.
func (f *Fetcher) fetchMerged(ctx context.Context, slug string) (mergedResult, error) {
	body, err := f.postGraphQL(ctx, graphQLPath, mergedQuery, "leetcodeAggregate", slug)
	if err != nil {
		return mergedResult{}, err
	}
	var response mergedResponse
	if err := json.Unmarshal(body, &response); err != nil {
		return mergedResult{}, fetch.NewFailure(fetch.FailureParse, platformName, err)
	}
	progress, err := responseProgress(response.Data.UserProfilePublicProfile, response.Errors)
	if err != nil {
		return mergedResult{}, err
	}
	result := mergedResult{progress: progress}
	if recent, ok := decodeRecentSubmissions(response.Data.RecentSubmissions); ok {
		result.recent = recent
		result.recentAvailable = true
	}
	return result, nil
}

// fetchProfile queries only the lifetime progress (fallback when the merged
// document is rejected as a whole).
func (f *Fetcher) fetchProfile(ctx context.Context, slug string) (profileProgress, error) {
	body, err := f.postGraphQL(ctx, graphQLPath, profileQuery, "userPublicProfile", slug)
	if err != nil {
		return profileProgress{}, err
	}
	var response profileResponse
	if err := json.Unmarshal(body, &response); err != nil {
		return profileProgress{}, fetch.NewFailure(fetch.FailureParse, platformName, err)
	}
	return responseProgress(response.Data.UserProfilePublicProfile, response.Errors)
}

// fetchRecentAC queries the degraded 15-row AC-only window.
func (f *Fetcher) fetchRecentAC(ctx context.Context, slug string) ([]recentSubmission, error) {
	body, err := f.postGraphQL(ctx, graphQLNojPath, recentACQuery, "recentACSubmissions", slug)
	if err != nil {
		return nil, err
	}
	var response recentACResponse
	if err := json.Unmarshal(body, &response); err != nil {
		return nil, fetch.NewFailure(fetch.FailureParse, platformName, err)
	}
	if len(response.Errors) > 0 {
		return nil, graphQLFailure(response.Errors)
	}
	rows := response.Data.RecentACSubmissions
	if len(rows) > recentACSubmissionLimit {
		rows = rows[:recentACSubmissionLimit]
	}
	recent := make([]recentSubmission, 0, len(rows))
	for _, row := range rows {
		recent = append(recent, recentSubmission{
			ID:          formatSubmitID(row.SubmissionID),
			Verdict:     "AC",
			Language:    row.Lang,
			SubmittedAt: row.SubmitTime,
			Question:    row.Question,
		})
	}
	return recent, nil
}

// responseProgress extracts submissionProgress or classifies the empty profile.
//
// The Chinese site answers two very different things with an empty profile, and the
// distinction is the whole point of this function:
//
//   - errors[0] says the user does not exist → the binding is wrong forever
//     (FailureHandleMissing);
//   - no errors at all (200 + profile null + errors []) → risk-control half-response,
//     the platform simply refused to give the data this round (FailureDataUnavailable).
//
// Classifying on the Go error text would collapse both into "not found", which is
// exactly the misreport this helper replaced.
func responseProgress(profile *profileEnvelope, errs []graphQLError) (profileProgress, error) {
	if profile == nil || profile.SubmissionProgress == nil {
		return profileProgress{}, graphQLFailure(errs)
	}
	return *profile.SubmissionProgress, nil
}

// graphQLFailure classifies a GraphQL document whose payload is unusable.
func graphQLFailure(errs []graphQLError) error {
	for _, entry := range errs {
		if isHandleMissingMessage(entry.Message) {
			return fetch.NewFailure(fetch.FailureHandleMissing, platformName, nil)
		}
	}
	return fetch.NewFailure(fetch.FailureDataUnavailable, platformName, nil)
}

// isHandleMissingMessage reports whether one GraphQL message says the user slug
// does not exist. It reads the platform's structured error entry (errors[].message),
// never our own error text; the two accepted phrasings are the ones the site has
// been observed to answer with.
func isHandleMissingMessage(message string) bool {
	text := strings.ToLower(strings.TrimSpace(message))
	if text == "" {
		return false
	}
	return strings.Contains(text, "does not exist") || strings.Contains(text, "user not found")
}

// decodeRecentSubmissions decodes the recent window; ok=false means the field was
// null/missing/malformed and the caller must use the AC-only endpoint.
func decodeRecentSubmissions(raw json.RawMessage) ([]recentSubmission, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, false
	}
	var rows []apiRecentSubmission
	if err := json.Unmarshal(trimmed, &rows); err != nil {
		return nil, false
	}
	if len(rows) > recentSubmissionLimit {
		rows = rows[:recentSubmissionLimit]
	}
	recent := make([]recentSubmission, 0, len(rows))
	for _, row := range rows {
		recent = append(recent, recentSubmission{
			ID:          row.ID,
			Verdict:     row.Status,
			Language:    row.Lang,
			SubmittedAt: row.SubmitTime,
			Question:    row.Question,
		})
	}
	return recent, true
}

// postGraphQL sends one anonymous GraphQL document to the given path.
func (f *Fetcher) postGraphQL(ctx context.Context, path, query, operation, slug string) ([]byte, error) {
	payload, err := json.Marshal(graphQLPayload{
		Query:         query,
		Variables:     map[string]string{"userSlug": slug},
		OperationName: operation,
	})
	if err != nil {
		return nil, fetch.NewFailure(fetch.FailureParse, platformName, err)
	}
	return f.do(ctx, requestSpec{
		method:   http.MethodPost,
		endpoint: f.endpoint(path),
		body:     payload,
		headers:  jsonHeaders(slug),
	})
}

// jsonHeaders builds the browser-like headers the public endpoint expects.
func jsonHeaders(slug string) http.Header {
	headers := make(http.Header)
	headers.Set("Content-Type", "application/json")
	headers.Set("Accept", "application/json")
	headers.Set("Referer", "https://leetcode.cn/u/"+url.PathEscape(slug)+"/")
	return headers
}
