package app

// Contests-list query normalization and the cursor's filter fingerprint.

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"time"

	"jufe-algo/internal/ojdata/internal/domain"
	"jufe-algo/internal/platform/problem"
)

// NormalizeContestQuery validates and canonicalizes a contests-list query.
// Default scope MINE keeps the legacy self/staff user_id behavior; scope ALL
// always reads the caller's own participation and rejects user_id.
func NormalizeContestQuery(principal Principal, query ContestQuery) (ContestQuery, error) {
	scope, err := domain.NormalizeContestScope(query.Scope)
	if err != nil {
		return ContestQuery{}, err
	}
	query, err = normalizeContestOwner(principal, query, scope)
	if err != nil {
		return ContestQuery{}, err
	}
	if err := normalizeContestFilters(&query); err != nil {
		return ContestQuery{}, err
	}
	return query, nil
}

// normalizeContestOwner enforces the MINE (self/staff) vs ALL (caller only) rules.
func normalizeContestOwner(principal Principal, query ContestQuery, scope string) (ContestQuery, error) {
	if scope == domain.ContestScopeAll {
		if principal.UserID == "" {
			return ContestQuery{}, domain.ErrForbiddenView
		}
		if query.UserID != "" && query.UserID != principal.UserID {
			return ContestQuery{}, problem.ErrInvalid("scope=ALL 时 user_id 只能是当前登录用户。")
		}
		query.UserID = principal.UserID
	} else if err := requireSelfOrStaff(principal, query.UserID); err != nil {
		return ContestQuery{}, err
	}
	query.Scope = scope
	return query, nil
}

// normalizeContestFilters validates and canonicalizes the shared filter fields.
func normalizeContestFilters(query *ContestQuery) error {
	if query.Limit < 1 || query.Limit > 100 {
		return problem.ErrInvalid("limit 必须在 1..100 之间。")
	}
	query.Platform = strings.ToUpper(strings.TrimSpace(query.Platform))
	query.Phase = strings.ToUpper(strings.TrimSpace(query.Phase))
	if query.Phase != "" && !domain.ValidPhase(query.Phase) {
		return problem.ErrInvalid("phase 必须是 UPCOMING/RUNNING/FINISHED。")
	}
	if err := domain.ValidateContestSearch(query.Q); err != nil {
		return err
	}
	query.Q = strings.TrimSpace(query.Q)
	if query.Joined && query.Scope != domain.ContestScopeAll {
		return problem.ErrInvalid("joined=true 仅可与 scope=ALL 同时使用。")
	}
	if query.From != nil {
		from := query.From.UTC()
		query.From = &from
	}
	if query.To != nil {
		to := query.To.UTC()
		query.To = &to
	}
	return domain.ValidateContestRange(query.From, query.To)
}

type contestFilterFingerprint struct {
	Scope    string `json:"scope"`
	UserID   string `json:"user_id"`
	Platform string `json:"platform"`
	Phase    string `json:"phase"`
	Q        string `json:"q"`
	From     string `json:"from"`
	To       string `json:"to"`
	Joined   bool   `json:"joined"`
}

// ContestFilterFingerprint returns a stable digest of every filter that shapes a
// contests page. Cursors carry it so changing filters mid-scroll is a 400.
func ContestFilterFingerprint(query ContestQuery) string {
	payload := contestFilterFingerprint{
		Scope: query.Scope, UserID: query.UserID, Platform: query.Platform,
		Phase: query.Phase, Q: strings.TrimSpace(query.Q), Joined: query.Joined,
	}
	if query.From != nil {
		payload.From = query.From.UTC().Format(time.RFC3339Nano)
	}
	if query.To != nil {
		payload.To = query.To.UTC().Format(time.RFC3339Nano)
	}
	raw, _ := json.Marshal(payload)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}
