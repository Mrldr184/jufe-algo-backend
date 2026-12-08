package httpapi

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"jufe-algo/internal/platform/clock"
	"jufe-algo/internal/platform/problem"
)

// IdempotencyTTL is the retention window fixed by 00 §5.4 (24h).
const IdempotencyTTL = 24 * time.Hour

// idempotency states stored in platform.idempotency_keys.ck_idempotency_keys_state.
const (
	stateInProgress = "IN_PROGRESS"
	stateCompleted  = "COMPLETED"
)

// IdempotencyScope identifies one idempotent operation attempt.
//
// user_id + method + path + key_hash is the primary key (07 §3.1).
type IdempotencyScope struct {
	UserID      uuid.UUID
	Method      string
	Path        string
	Key         string
	Fingerprint string
}

// IdempotencyOutcome tells the caller whether it owns the attempt.
type IdempotencyOutcome struct {
	// Replay is true when a completed attempt exists; StatusCode/ResultID then
	// describe the original response (no response body is ever cached).
	Replay     bool
	StatusCode int
	ResultID   *uuid.UUID
}

// IdempotencyStore implements the narrow idempotency requirement from 00 §5.4:
// only export creation and plugin claim, only state + result_id, 24h retention.
//
// It is deliberately NOT a general middleware (附录 I §2 #2). Anonymous plugin
// claim does not use this table: platform.idempotency_keys.user_id is NOT NULL and
// claim replay is already covered by the one-time claim_code (409). See the
// W2 decision note in the task log before adding an anonymous path.
type IdempotencyStore struct {
	db  IdempotencyQuerier
	now func() time.Time
}

// IdempotencyQuerier is the subset of pgxpool the store needs (fake-able in tests).
type IdempotencyQuerier interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// NewIdempotencyStore builds the store; clk nil means clock.System.
func NewIdempotencyStore(db IdempotencyQuerier, clk clock.Clock) *IdempotencyStore {
	if clk == nil {
		clk = clock.System{}
	}
	return &IdempotencyStore{db: db, now: clk.Now}
}

// Begin claims an attempt or reports the previous outcome.
//
//   - new / expired key        -> IN_PROGRESS row, caller proceeds
//   - IN_PROGRESS, same key    -> 409 IDEMPOTENCY_IN_PROGRESS
//   - COMPLETED, same fingerprint -> replay (stored status + result_id)
//   - any state, other fingerprint -> 422 IDEMPOTENCY_KEY_REUSED
func (s *IdempotencyStore) Begin(ctx context.Context, scope IdempotencyScope) (IdempotencyOutcome, error) {
	if err := validateScope(scope); err != nil {
		return IdempotencyOutcome{}, err
	}
	claimed, err := s.tryClaim(ctx, scope)
	if err != nil {
		return IdempotencyOutcome{}, err
	}
	if claimed {
		return IdempotencyOutcome{}, nil
	}
	return s.previousOutcome(ctx, scope)
}

// Complete records the terminal status and result id (never the response body).
func (s *IdempotencyStore) Complete(ctx context.Context, scope IdempotencyScope, statusCode int, resultID *uuid.UUID) error {
	_, err := s.db.Exec(ctx,
		"UPDATE platform.idempotency_keys SET state = $5, status_code = $6, result_id = $7 "+
			"WHERE user_id = $1 AND method = $2 AND path = $3 AND key_hash = $4",
		scope.UserID, scope.Method, scope.Path, hashKey(scope.Key), stateCompleted, statusCode, resultID)
	if err != nil {
		return problem.ErrInternal("idempotency complete failed")
	}
	return nil
}

// DeleteExpired prunes attempts past the 24h window.
func (s *IdempotencyStore) DeleteExpired(ctx context.Context) (int64, error) {
	tag, err := s.db.Exec(ctx, "DELETE FROM platform.idempotency_keys WHERE expires_at < now()")
	if err != nil {
		return 0, fmt.Errorf("delete expired idempotency keys: %w", err)
	}
	return tag.RowsAffected(), nil
}

// validateScope rejects incomplete scopes early (programming errors, 500 not 4xx).
func validateScope(scope IdempotencyScope) error {
	if scope.UserID == uuid.Nil || scope.Method == "" || scope.Path == "" || scope.Key == "" {
		return problem.ErrInternal("incomplete idempotency scope")
	}
	return nil
}

// tryClaim inserts (or revives an expired row) and reports whether we own it.
func (s *IdempotencyStore) tryClaim(ctx context.Context, scope IdempotencyScope) (bool, error) {
	expiresAt := s.now().UTC().Add(IdempotencyTTL)
	var claimedHash string
	err := s.db.QueryRow(ctx,
		"INSERT INTO platform.idempotency_keys "+
			"(user_id, method, path, key_hash, request_hash, state, expires_at) "+
			"VALUES ($1, $2, $3, $4, $5, $6, $7) "+
			"ON CONFLICT (user_id, method, path, key_hash) DO UPDATE "+
			"SET request_hash = EXCLUDED.request_hash, state = EXCLUDED.state, "+
			"status_code = NULL, result_id = NULL, expires_at = EXCLUDED.expires_at "+
			"WHERE platform.idempotency_keys.expires_at < now() "+
			"RETURNING request_hash",
		scope.UserID, scope.Method, scope.Path, hashKey(scope.Key), scope.Fingerprint, stateInProgress, expiresAt,
	).Scan(&claimedHash)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, problem.ErrInternal("idempotency begin failed")
	}
	return true, nil
}

// previousOutcome inspects the existing row and maps it to the contract codes.
func (s *IdempotencyStore) previousOutcome(ctx context.Context, scope IdempotencyScope) (IdempotencyOutcome, error) {
	var storedHash, state string
	var statusCode *int
	var resultID *uuid.UUID
	err := s.db.QueryRow(ctx,
		"SELECT request_hash, state, status_code, result_id FROM platform.idempotency_keys "+
			"WHERE user_id = $1 AND method = $2 AND path = $3 AND key_hash = $4",
		scope.UserID, scope.Method, scope.Path, hashKey(scope.Key),
	).Scan(&storedHash, &state, &statusCode, &resultID)
	if errors.Is(err, pgx.ErrNoRows) {
		// Raced with the 24h pruner; treat as a fresh attempt.
		return IdempotencyOutcome{}, nil
	}
	if err != nil {
		return IdempotencyOutcome{}, problem.ErrInternal("idempotency lookup failed")
	}
	if storedHash != scope.Fingerprint {
		return IdempotencyOutcome{}, problem.New(problem.IdempotencyKeyReused,
			"同一个 Idempotency-Key 请求体不一致，请换一个 Key。")
	}
	if state != stateCompleted {
		return IdempotencyOutcome{}, problem.New(problem.IdempotencyInProgress,
			"相同请求正在处理中，请稍后重试。")
	}
	outcome := IdempotencyOutcome{Replay: true, ResultID: resultID}
	if statusCode != nil {
		outcome.StatusCode = *statusCode
	}
	return outcome, nil
}

// hashKey stores only the SHA-256 of the client key (never the key itself).
func hashKey(key string) string {
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:])
}
