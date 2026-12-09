// Package seed bootstraps the one thing that cannot exist before seed runs: the
// initial ADMIN account (08 §2.3-2, 06 W1-B19).
//
// Rules:
//   - seed is the ONLY production entry point that creates an ADMIN; serve never
//     creates accounts, it only verifies that at least one ADMIN exists.
//   - the password is read from the environment exactly once and is never
//     logged, never stored in plaintext, and never returned by this package.
//   - repeated runs are a no-op (idempotent): an existing ADMIN with the same
//     username is reported as "already present".
//
// This package is the documented bootstrap exception to G1: ADM does not own
// iam.users, but the first ADMIN must exist before any domain is wired. IAM's
// Registrar (iam/app.RegistrationService) creates STUDENT accounts inside ORG's
// claim flow and stays bound to a fully wired module; seed is an out-of-band
// bootstrap that deliberately keeps its own direct iam.users insert.
package seed

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/alexedwards/argon2id"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// ADR-017 hard parameters: Argon2id m=64MiB, t=3, p=2, salt 16B, key 32B.
// Do not use argon2id.DefaultParams: its iteration count is not the ADR value.
var argonParams = &argon2id.Params{
	Memory:      64 * 1024, // 64 MiB
	Iterations:  3,
	Parallelism: 2,
	SaltLength:  16,
	KeyLength:   32,
}

// Password length policy (ADR-017): 10..128 characters.
const (
	minPasswordLen = 10
	maxPasswordLen = 128
)

// usernamePattern mirrors the iam.users CHECK constraint (07 §3.2).
var usernamePattern = regexp.MustCompile(`^[A-Za-z0-9_]{3,32}$`)

// Params is the environment-derived seed input (BOOTSTRAP_ADMIN_*).
type Params struct {
	Username string
	Name     string
	Password string
}

// Result reports what a seed run did.
type Result struct {
	// Created is true when this run inserted the ADMIN, false when it already existed.
	Created  bool
	UserID   uuid.UUID
	Username string
}

// Run creates the initial ADMIN idempotently.
//
// The insert relies on the partial unique index uq_users_username_lower
// (lower(username) WHERE deleted_at IS NULL) so concurrent seed runs cannot
// create duplicates; the loser of the race falls through to the "already
// exists" branch.
func Run(ctx context.Context, pool *pgxpool.Pool, params Params) (Result, error) {
	if pool == nil {
		return Result{}, errors.New("seed: nil database pool")
	}
	normalized, err := validateParams(params)
	if err != nil {
		return Result{}, err
	}
	existing, err := lookupExistingAdmin(ctx, pool, normalized.Username)
	if err != nil {
		return Result{}, err
	}
	if existing != nil {
		return *existing, nil
	}
	return insertAdmin(ctx, pool, normalized)
}

// validateParams trims the input and enforces the username format plus the
// ADR-017 password policy before the expensive hash runs.
func validateParams(params Params) (Params, error) {
	username := strings.TrimSpace(params.Username)
	name := strings.TrimSpace(params.Name)
	if username == "" {
		return Params{}, errors.New("seed: BOOTSTRAP_ADMIN_USERNAME is empty")
	}
	if !usernamePattern.MatchString(username) {
		return Params{}, fmt.Errorf("seed: BOOTSTRAP_ADMIN_USERNAME %q must match ^[A-Za-z0-9_]{3,32}$", username)
	}
	if name == "" {
		name = "管理员"
	}
	if params.Password == "" {
		return Params{}, errors.New("seed: BOOTSTRAP_ADMIN_PASSWORD is required (read once from the environment; it is never persisted in plaintext)")
	}
	if len(params.Password) < minPasswordLen || len(params.Password) > maxPasswordLen {
		return Params{}, fmt.Errorf("seed: BOOTSTRAP_ADMIN_PASSWORD length must be %d..%d characters", minPasswordLen, maxPasswordLen)
	}
	return Params{Username: username, Name: name, Password: params.Password}, nil
}

// lookupExistingAdmin returns the "already present" result, nil when the
// username is free, or an error when another role holds it (never auto-promote).
func lookupExistingAdmin(ctx context.Context, pool *pgxpool.Pool, username string) (*Result, error) {
	existingID, existingRole, err := findUserByUsername(ctx, pool, username)
	if err != nil {
		return nil, err
	}
	if existingID == uuid.Nil {
		return nil, nil
	}
	if existingRole != "ADMIN" {
		return nil, fmt.Errorf("seed: user %q already exists with role %s; refusing to promote it silently", username, existingRole)
	}
	return &Result{Created: false, UserID: existingID, Username: username}, nil
}

// insertAdmin hashes the password and inserts the ADMIN row. When a concurrent
// seed run wins the unique-index race, it reports that winner instead.
func insertAdmin(ctx context.Context, pool *pgxpool.Pool, params Params) (Result, error) {
	hash, err := argon2id.CreateHash(params.Password, argonParams)
	if err != nil {
		return Result{}, fmt.Errorf("seed: hash password: %w", err)
	}
	id, err := uuid.NewV7()
	if err != nil {
		return Result{}, fmt.Errorf("seed: generate user id: %w", err)
	}
	tag, err := pool.Exec(ctx, `
INSERT INTO iam.users (id, username, name, role, status, password_hash)
VALUES ($1, $2, $3, 'ADMIN', 'ACTIVE', $4)
ON CONFLICT DO NOTHING`, id, params.Username, params.Name, hash)
	if err != nil {
		return Result{}, fmt.Errorf("seed: insert admin: %w", err)
	}
	if tag.RowsAffected() == 0 {
		existingID, existingRole, err := findUserByUsername(ctx, pool, params.Username)
		if err != nil {
			return Result{}, err
		}
		if existingID == uuid.Nil || existingRole != "ADMIN" {
			return Result{}, errors.New("seed: username was taken concurrently by a non-ADMIN account")
		}
		return Result{Created: false, UserID: existingID, Username: params.Username}, nil
	}
	return Result{Created: true, UserID: id, Username: params.Username}, nil
}

// HasAdmin reports whether at least one non-deleted ADMIN exists.
//
// serve calls this at startup and fails fast with "run seed first" when it
// returns false (08 §2.3-2 / W2-08); serve never creates the account itself.
func HasAdmin(ctx context.Context, pool *pgxpool.Pool) (bool, error) {
	if pool == nil {
		return false, errors.New("seed: nil database pool")
	}
	var exists bool
	err := pool.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM iam.users WHERE role = 'ADMIN' AND deleted_at IS NULL)`).Scan(&exists)
	if err != nil {
		return false, fmt.Errorf("seed: check admin existence: %w", err)
	}
	return exists, nil
}

// findUserByUsername returns the user id and role, or uuid.Nil when absent.
// Soft-deleted rows are included so seed never resurrects a deleted account.
func findUserByUsername(ctx context.Context, pool *pgxpool.Pool, username string) (uuid.UUID, string, error) {
	var (
		id   uuid.UUID
		role string
	)
	err := pool.QueryRow(ctx,
		`SELECT id, role FROM iam.users WHERE lower(username) = lower($1) ORDER BY created_at LIMIT 1`,
		username).Scan(&id, &role)
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, "", nil
	}
	if err != nil {
		return uuid.Nil, "", fmt.Errorf("seed: look up user %q: %w", username, err)
	}
	return id, role, nil
}
