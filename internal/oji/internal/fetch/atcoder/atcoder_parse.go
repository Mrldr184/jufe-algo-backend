package atcoder

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"jufe-algo/internal/oji/internal/fetch"
	"jufe-algo/internal/ojkit"
)

// buildBatch converts API rows into the shared fetch contract.
//
// The submissions endpoint carries no task title, so the task id doubles as the
// display name (legacy behaviour); problem key is the canonical task id.
func buildBatch(rows []apiSubmission) (fetch.Batch, error) {
	submissions := make([]fetch.Submission, 0, len(rows))
	for _, row := range rows {
		problemID := strings.TrimSpace(row.ProblemID)
		key, ok := ojkit.CanonicalKey(ojkit.AtCoder, problemID)
		if !ok {
			return fetch.Batch{}, fmt.Errorf("atcoder: submission %d has no problem key", row.ID)
		}
		submissions = append(submissions, fetch.Submission{
			ExternalSubmitID: strconv.FormatInt(row.ID, 10),
			ProblemKey:       key,
			ProblemName:      problemID,
			Verdict:          row.Result,
			Language:         row.Language,
			ContestID:        strings.TrimSpace(row.ContestID),
			SubmittedAt:      time.Unix(row.EpochSecond, 0).UTC(),
		})
	}
	solved := fetch.DeriveSolved(submissions, func(verdict string) bool {
		return strings.EqualFold(strings.TrimSpace(verdict), "AC")
	})
	return fetch.Batch{
		Platform:    string(ojkit.AtCoder),
		Submissions: submissions,
		Solved:      solved,
		FullHistory: true,
	}, nil
}

type apiSubmission struct {
	ID            int64  `json:"id"`
	EpochSecond   int64  `json:"epoch_second"`
	ProblemID     string `json:"problem_id"`
	ContestID     string `json:"contest_id"`
	UserID        string `json:"user_id"`
	Language      string `json:"language"`
	Result        string `json:"result"`
	ExecutionTime int    `json:"execution_time"`
}
