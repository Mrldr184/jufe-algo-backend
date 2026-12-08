package codeforces

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"jufe-algo/internal/oji/internal/fetch"
	"jufe-algo/internal/ojkit"
)

// buildBatch converts API rows into the shared fetch contract. Solved is
// derived from the AC rows present in this batch (first AC per canonical key).
func buildBatch(rows []apiSubmission) (fetch.Batch, error) {
	submissions := make([]fetch.Submission, 0, len(rows))
	for _, row := range rows {
		key, ok := problemKey(row)
		if !ok {
			return fetch.Batch{}, fmt.Errorf("codeforces: submission %d has no problem identity", row.ID)
		}
		submission := fetch.Submission{
			ExternalSubmitID: strconv.FormatInt(row.ID, 10),
			ProblemKey:       key,
			ProblemName:      strings.TrimSpace(row.Problem.Name),
			Verdict:          row.Verdict,
			Language:         row.ProgrammingLanguage,
			ContestID:        contestIDOf(row),
			SubmittedAt:      time.Unix(row.CreationTimeSeconds, 0).UTC(),
		}
		submissions = append(submissions, submission)
	}
	solved := fetch.DeriveSolved(submissions, func(verdict string) bool {
		return strings.EqualFold(verdict, "OK")
	})
	return fetch.Batch{
		Platform:    string(ojkit.CodeForces),
		Submissions: submissions,
		Solved:      solved,
		FullHistory: true,
	}, nil
}

// problemKey builds contestId+index (problemsetName+index for acmsguru) and
// canonicalizes it; a row without any contest identity is rejected rather than
// stored under an ambiguous bare index.
func problemKey(row apiSubmission) (string, bool) {
	contestID := row.Problem.ContestID
	if contestID == 0 {
		contestID = row.ContestID
	}
	problemset := strings.TrimSpace(row.Problem.ProblemsetName)
	index := strings.TrimSpace(row.Problem.Index)
	if contestID == 0 && problemset == "" {
		return "", false
	}
	parts := make([]string, 0, 3)
	if problemset != "" {
		parts = append(parts, problemset)
	}
	if contestID != 0 {
		parts = append(parts, strconv.FormatInt(contestID, 10))
	}
	if index != "" {
		parts = append(parts, index)
	}
	return ojkit.CanonicalKey(ojkit.CodeForces, strings.Join(parts, "-"))
}

func contestIDOf(row apiSubmission) string {
	contestID := row.ContestID
	if contestID == 0 {
		contestID = row.Problem.ContestID
	}
	if contestID == 0 {
		return ""
	}
	return strconv.FormatInt(contestID, 10)
}

type apiResponse struct {
	Status  string          `json:"status"`
	Comment string          `json:"comment"`
	Result  []apiSubmission `json:"result"`
}

type apiSubmission struct {
	ID                  int64      `json:"id"`
	ContestID           int64      `json:"contestId"`
	Problem             apiProblem `json:"problem"`
	ProgrammingLanguage string     `json:"programmingLanguage"`
	Verdict             string     `json:"verdict"`
	CreationTimeSeconds int64      `json:"creationTimeSeconds"`
}

type apiProblem struct {
	ContestID      int64  `json:"contestId"`
	ProblemsetName string `json:"problemsetName"`
	Index          string `json:"index"`
	Name           string `json:"name"`
}
