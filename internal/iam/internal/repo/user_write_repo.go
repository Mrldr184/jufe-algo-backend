package repo

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"jufe-algo/internal/iam/app"
	"jufe-algo/internal/iam/internal/domain"
	iamrepo "jufe-algo/internal/iam/internal/repo/db"
)

// IAM user writes: insert, self-service rename, ADMIN roster name sync,
// password/role/status updates and soft delete. Reads stay in user_repo.go.

// Insert creates a user and maps unique-index conflicts onto domain errors.
//
// passwordChangedAt comes from the caller instead of being defaulted here: the
// marker decides whether the first login must change the password, so every call
// site has to state it explicitly (nil = machine-issued, non-nil = user-set).
func (r *UserRepo) Insert(ctx context.Context, user app.NewUser, passwordChangedAt *time.Time) (domain.User, error) {
	id, err := uuid.NewV7()
	if err != nil {
		return domain.User{}, fmt.Errorf("iam: generate user id: %w", err)
	}
	row, err := r.queriesFor(ctx).InsertUser(ctx, iamrepo.InsertUserParams{
		ID: id, Username: user.Username, Name: user.Name,
		Role: user.Role, Status: user.Status,
		StudentID: optionalText(user.StudentID), AvatarUrl: "",
		PasswordHash: user.PasswordHash, PasswordChangedAt: passwordChangedAt,
		IsTest: user.IsTest,
	})
	if err != nil {
		return domain.User{}, mapWriteError(err)
	}
	return domain.User{
		ID: row.ID.String(), Username: row.Username, Name: row.Name,
		Role: row.Role, Status: row.Status, PasswordHash: row.PasswordHash,
		SessionVersion: int(row.SessionVersion), AvatarURL: row.AvatarUrl,
		StudentID:           textOrNil(row.StudentID),
		PasswordChangedAt:   row.PasswordChangedAt,
		PasswordChangeCount: int(row.PasswordChangeCount),
		IsTest:              row.IsTest, CreatedAt: row.CreatedAt,
	}, nil
}

// UpdateUsername changes one user's username (self-service; 《用户与登录》).
func (r *UserRepo) UpdateUsername(ctx context.Context, userID, username string) (domain.User, error) {
	id, err := uuid.Parse(userID)
	if err != nil {
		return domain.User{}, domain.ErrUserNotFound
	}
	row, err := r.queriesFor(ctx).UpdateUserUsername(ctx, iamrepo.UpdateUserUsernameParams{
		Username: username, ID: id,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.User{}, domain.ErrUserNotFound
	}
	if err != nil {
		if mapped := mapUniqueViolation(err); mapped != nil {
			return domain.User{}, mapped
		}
		return domain.User{}, fmt.Errorf("iam: update username: %w", err)
	}
	return domain.User{
		ID: row.ID.String(), Username: row.Username, Name: row.Name,
		Role: row.Role, Status: row.Status, PasswordHash: row.PasswordHash,
		SessionVersion: int(row.SessionVersion), AvatarURL: row.AvatarUrl,
		StudentID:           textOrNil(row.StudentID),
		PasswordChangedAt:   row.PasswordChangedAt,
		PasswordChangeCount: int(row.PasswordChangeCount),
		IsTest:              row.IsTest, CreatedAt: row.CreatedAt,
	}, nil
}

// UpdateNames bulk-renames claimed accounts (ADMIN roster import; 《班级与名单》).
//
// The map key is the user id; unknown/deleted users are skipped by the query.
// It runs inside the caller's transaction, so a failed import rolls the names back.
func (r *UserRepo) UpdateNames(ctx context.Context, updates map[string]string) (int64, error) {
	if len(updates) == 0 {
		return 0, nil
	}
	ids := make([]uuid.UUID, 0, len(updates))
	names := make([]string, 0, len(updates))
	for rawID, name := range updates {
		id, err := uuid.Parse(rawID)
		if err != nil {
			continue // cannot come from the DB; skip instead of failing the import
		}
		ids = append(ids, id)
		names = append(names, name)
	}
	if len(ids) == 0 {
		return 0, nil
	}
	updated, err := r.queriesFor(ctx).UpdateUserNames(ctx, iamrepo.UpdateUserNamesParams{
		UserIds: ids, Names: names,
	})
	if err != nil {
		return 0, fmt.Errorf("iam: update user names: %w", err)
	}
	return updated, nil
}

// UpdatePassword applies hash/marker/counters in one statement.
func (r *UserRepo) UpdatePassword(ctx context.Context, update app.PasswordUpdate) error {
	id, err := uuid.Parse(update.UserID)
	if err != nil {
		return domain.ErrUserNotFound
	}
	bumpCount := int32(0)
	if update.BumpChangeCount {
		bumpCount = 1
	}
	bumpSession := int32(0)
	if update.BumpSessionVersion {
		bumpSession = 1
	}
	err = r.queriesFor(ctx).UpdateUserPassword(ctx, iamrepo.UpdateUserPasswordParams{
		PasswordHash: update.PasswordHash, PasswordChangedAt: update.PasswordChangedAt,
		BumpChangeCount: bumpCount, BumpSessionVersion: bumpSession, ID: id,
	})
	if err != nil {
		return fmt.Errorf("iam: update password: %w", err)
	}
	return nil
}

// UpdateRoleStatus rewrites role/status and bumps session_version.
func (r *UserRepo) UpdateRoleStatus(ctx context.Context, userID, role, status string) error {
	id, err := uuid.Parse(userID)
	if err != nil {
		return domain.ErrUserNotFound
	}
	err = r.queriesFor(ctx).UpdateUserRoleStatus(ctx, iamrepo.UpdateUserRoleStatusParams{
		Role: role, Status: status, BumpSessionVersion: 1, ID: id,
	})
	if err != nil {
		return fmt.Errorf("iam: update role/status: %w", err)
	}
	return nil
}

// SoftDelete stamps deleted_at and bumps session_version (《用户与登录》).
func (r *UserRepo) SoftDelete(ctx context.Context, userID string, deletedAt time.Time) error {
	id, err := uuid.Parse(userID)
	if err != nil {
		return domain.ErrUserNotFound
	}
	err = r.queriesFor(ctx).SoftDeleteUser(ctx, iamrepo.SoftDeleteUserParams{DeletedAt: deletedAt, ID: id})
	if err != nil {
		return fmt.Errorf("iam: soft delete user: %w", err)
	}
	return nil
}

// mapWriteError turns unique-index conflicts into domain errors.
func mapWriteError(err error) error {
	if mapped := mapUniqueViolation(err); mapped != nil {
		return mapped
	}
	return fmt.Errorf("iam: insert user: %w", err)
}

// mapUniqueViolation translates the two IAM unique indexes into domain errors.
func mapUniqueViolation(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == uniqueViolation {
		switch pgErr.ConstraintName {
		case "uq_users_username_lower":
			return domain.ErrUsernameTaken
		case "uq_users_student_id":
			return domain.ErrStudentIDTaken
		}
	}
	return nil
}

// Account-deletion existence check (《用户与登录》).
//
// GetUserByID filters deleted_at IS NULL, so a repeated DELETE of a soft-deleted
// account must be told apart from an id that never existed.

// UserExistsIncludingDeleted reports whether the id ever existed, soft-deleted
// rows included. Account deletion uses it to answer 204 for a repeated DELETE
// without re-running the purgers (《用户与登录》 / private.yaml#deleteUser).
func (r *UserRepo) UserExistsIncludingDeleted(ctx context.Context, userID string) (bool, error) {
	id, err := uuid.Parse(userID)
	if err != nil {
		return false, nil // malformed ids cannot exist; the caller maps them to 404
	}
	exists, err := r.queriesFor(ctx).UserExistsIncludingDeleted(ctx, id)
	if err != nil {
		return false, fmt.Errorf("iam: user exists including deleted: %w", err)
	}
	return exists, nil
}
