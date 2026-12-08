package app

// Cross-domain read port: ORG resolves student numbers to user ids during roster
// commits (名单 COMMITTED) without touching the iam schema itself (ADR-007).

import (
	"context"
	"fmt"

	"github.com/google/uuid"
)

// StudentIDLookup is the repo-side port (batched queries only, no N+1).
type StudentIDLookup interface {
	UsersByStudentIDs(ctx context.Context, studentIDs []string) (map[string]string, error)
	UsersByIDs(ctx context.Context, ids []uuid.UUID) ([]UserSummary, error)
	ActiveUserIDs(ctx context.Context) ([]uuid.UUID, error)
	SessionVersion(ctx context.Context, userID string) (int, error)
}

// UserSummary is the public member projection (08 §0.1: no student id, no email).
type UserSummary struct {
	ID        string
	Username  string
	Name      string
	Role      string
	Status    string
	AvatarURL string
}

// Reader is IAM's cross-domain read surface. ORG depends on the narrow method set
// it needs (org.Deps.IAMReader), never on the whole repository.
type Reader struct {
	users StudentIDLookup
}

// NewReader builds the cross-domain reader.
func NewReader(users StudentIDLookup) *Reader { return &Reader{users: users} }

// GetUsersByStudentIDs returns student_id -> user_id for the ids that already exist.
//
// Unknown student numbers are simply absent from the map: a roster commit is
// allowed to introduce students who cannot claim an account yet.
func (r *Reader) GetUsersByStudentIDs(ctx context.Context, studentIDs []string) (map[string]string, error) {
	if len(studentIDs) == 0 {
		return map[string]string{}, nil
	}
	result, err := r.users.UsersByStudentIDs(ctx, studentIDs)
	if err != nil {
		return nil, fmt.Errorf("reader: users by student ids: %w", err)
	}
	return result, nil
}

// GetUsersByIDs returns public summaries for existing users (ORG class members).
//
// Unknown or soft-deleted ids are simply absent; the caller renders what exists.
func (r *Reader) GetUsersByIDs(ctx context.Context, ids []string) ([]UserSummary, error) {
	if len(ids) == 0 {
		return []UserSummary{}, nil
	}
	parsed := make([]uuid.UUID, 0, len(ids))
	for _, raw := range ids {
		id, err := uuid.Parse(raw)
		if err != nil {
			continue // a malformed id cannot come from the DB; skip instead of failing the page
		}
		parsed = append(parsed, id)
	}
	if len(parsed) == 0 {
		return []UserSummary{}, nil
	}
	result, err := r.users.UsersByIDs(ctx, parsed)
	if err != nil {
		return nil, fmt.Errorf("reader: users by ids: %w", err)
	}
	return result, nil
}

// GetActiveUserIDs returns every ACTIVE, non-deleted user id (CNT broadcast
// fan-out). The list is read when the River job runs, not when the broadcast is
// created, so users activated later still receive it (08 §2.14 #3).
func (r *Reader) GetActiveUserIDs(ctx context.Context) ([]uuid.UUID, error) {
	ids, err := r.users.ActiveUserIDs(ctx)
	if err != nil {
		return nil, fmt.Errorf("reader: active user ids: %w", err)
	}
	return ids, nil
}

// SessionVersion implements platform/session.VersionReader.
//
// The session middleware calls it on every request that carries a session: a
// mismatch (password change, admin reset, disable, delete) invalidates the session.
func (r *Reader) SessionVersion(ctx context.Context, userID string) (int, error) {
	return r.users.SessionVersion(ctx, userID)
}
