// Package repo adapts sqlc-generated queries to the IAM app ports.
//
// It owns iam schema access only (ADR-007: 每域只写自己的 schema；跨域读走 app Reader).
package repo

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"jufe-algo/internal/iam/internal/domain"
	iamrepo "jufe-algo/internal/iam/internal/repo/db"
)

// UserRepo reads iam.users for authentication.
type UserRepo struct {
	queries *iamrepo.Queries
}

// NewUserRepo builds the repository around a pgx pool.
func NewUserRepo(pool *pgxpool.Pool) *UserRepo {
	return &UserRepo{queries: iamrepo.New(pool)}
}

// FindForLogin returns the user matching lower(username), or domain.ErrInvalidCredentials.
//
// Soft-deleted rows are excluded by the query; the status decision belongs to the
// domain layer so a future audit hook can tell "disabled" from "unknown" internally
// while the client still sees one uniform 401.
func (r *UserRepo) FindForLogin(ctx context.Context, username string) (domain.User, error) {
	row, err := r.queries.GetUserForLogin(ctx, domain.NormalizeUsername(username))
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.User{}, domain.ErrInvalidCredentials
	}
	if err != nil {
		return domain.User{}, fmt.Errorf("iam: find user for login: %w", err)
	}
	return domain.User{
		ID:             row.ID.String(),
		Username:       row.Username,
		Name:           row.Name,
		Role:           row.Role,
		Status:         row.Status,
		PasswordHash:   row.PasswordHash,
		SessionVersion: int(row.SessionVersion),
		AvatarURL:      row.AvatarUrl,
		StudentID:      textOrNil(row.StudentID),
	}, nil
}

// FindByID loads the same projection for an existing session.
//
// It returns domain.ErrInvalidCredentials when the row is gone (soft-deleted),
// which the caller maps to the uniform 401.
func (r *UserRepo) FindByID(ctx context.Context, userID string) (domain.User, error) {
	id, err := uuid.Parse(userID)
	if err != nil {
		return domain.User{}, domain.ErrInvalidCredentials
	}
	row, err := r.queries.GetUserByID(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.User{}, domain.ErrInvalidCredentials
	}
	if err != nil {
		return domain.User{}, fmt.Errorf("iam: load user %s: %w", userID, err)
	}
	return domain.User{
		ID:             row.ID.String(),
		Username:       row.Username,
		Name:           row.Name,
		Role:           row.Role,
		Status:         row.Status,
		PasswordHash:   row.PasswordHash,
		SessionVersion: int(row.SessionVersion),
		AvatarURL:      row.AvatarUrl,
		StudentID:      textOrNil(row.StudentID),
	}, nil
}

// textOrNil converts a nullable text column into *string (NULL, not empty string).
func textOrNil(value pgtype.Text) *string {
	if !value.Valid {
		return nil
	}
	text := value.String
	return &text
}
