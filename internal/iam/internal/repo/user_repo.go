// Package repo adapts sqlc-generated queries to the IAM app ports.
//
// It owns iam schema access only (ADR-007: 每域只写自己的 schema；跨域读走 app Reader).
// Every call resolves the ambient pgx.Tx from the context, so use cases never pass
// a transaction explicitly and ORG can compose IAM writes into its own tx (《代码怎么组织》).
package repo

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"jufe-algo/internal/iam/app"
	"jufe-algo/internal/iam/internal/domain"
	iamrepo "jufe-algo/internal/iam/internal/repo/db"
	"jufe-algo/internal/platform/session"
	"jufe-algo/internal/platform/tx"
)

// uniqueViolation is the PostgreSQL SQLSTATE for a unique-index conflict.
const uniqueViolation = "23505"

// UserRepo reads and writes iam.users.
type UserRepo struct {
	pool    *pgxpool.Pool
	queries *iamrepo.Queries
}

// NewUserRepo builds the repository around a pgx pool.
func NewUserRepo(pool *pgxpool.Pool) *UserRepo {
	return &UserRepo{pool: pool, queries: iamrepo.New(pool)}
}

// queriesFor returns the sqlc handle bound to the ambient tx, or the pool.
func (r *UserRepo) queriesFor(ctx context.Context) *iamrepo.Queries {
	if ambient, ok := tx.FromContext(ctx); ok {
		return iamrepo.New(ambient)
	}
	return r.queries
}

// FindForLogin returns the user matching lower(username), or domain.ErrInvalidCredentials.
func (r *UserRepo) FindForLogin(ctx context.Context, username string) (domain.User, error) {
	row, err := r.queriesFor(ctx).GetUserForLogin(ctx, domain.NormalizeUsername(username))
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.User{}, domain.ErrInvalidCredentials
	}
	if err != nil {
		return domain.User{}, fmt.Errorf("iam: find user for login: %w", err)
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

// FindByID loads the same projection for an existing session.
func (r *UserRepo) FindByID(ctx context.Context, userID string) (domain.User, error) {
	id, err := uuid.Parse(userID)
	if err != nil {
		return domain.User{}, domain.ErrUserNotFound
	}
	row, err := r.queriesFor(ctx).GetUserByID(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.User{}, domain.ErrUserNotFound
	}
	if err != nil {
		return domain.User{}, fmt.Errorf("iam: load user %s: %w", userID, err)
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

// FindByUsername returns the non-deleted user with this username.
func (r *UserRepo) FindByUsername(ctx context.Context, username string) (domain.User, error) {
	row, err := r.queriesFor(ctx).GetUserByUsername(ctx, domain.NormalizeUsername(username))
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.User{}, domain.ErrUserNotFound
	}
	if err != nil {
		return domain.User{}, fmt.Errorf("iam: find user by username: %w", err)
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

// FindByStudentID returns the non-deleted user with this student number.
func (r *UserRepo) FindByStudentID(ctx context.Context, studentID string) (domain.User, error) {
	row, err := r.queriesFor(ctx).GetUserByStudentID(ctx, studentID)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.User{}, domain.ErrUserNotFound
	}
	if err != nil {
		return domain.User{}, fmt.Errorf("iam: find user by student id: %w", err)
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

// List returns one keyset page (created_at, id descending).
func (r *UserRepo) List(ctx context.Context, filter app.ListFilter) ([]domain.User, error) {
	params := iamrepo.ListUsersParams{
		Role: optionalString(filter.Role), Status: optionalString(filter.Status),
		// The keyword is escaped here — the single place ListUsersParams is built —
		// so no caller can reach the SQL pattern with raw wildcards (see escapeLike).
		Keyword: optionalString(escapeLike(filter.Keyword)), Limit: int32(filter.Limit),
	}
	if filter.After != nil {
		afterID, err := uuid.Parse(filter.After.ID)
		if err != nil {
			return nil, fmt.Errorf("iam: invalid list cursor: %w", err)
		}
		createdAt := filter.After.CreatedAt
		params.AfterCreatedAt = &createdAt
		params.AfterID = &afterID
	}
	rows, err := r.queriesFor(ctx).ListUsers(ctx, params)
	if err != nil {
		return nil, fmt.Errorf("iam: list users: %w", err)
	}
	users := make([]domain.User, 0, len(rows))
	for _, row := range rows {
		users = append(users, domain.User{
			ID: row.ID.String(), Username: row.Username, Name: row.Name,
			Role: row.Role, Status: row.Status, PasswordHash: row.PasswordHash,
			SessionVersion: int(row.SessionVersion), AvatarURL: row.AvatarUrl,
			StudentID:           textOrNil(row.StudentID),
			PasswordChangedAt:   row.PasswordChangedAt,
			PasswordChangeCount: int(row.PasswordChangeCount),
			IsTest:              row.IsTest, CreatedAt: row.CreatedAt,
		})
	}
	return users, nil
}

// CountByRole counts non-deleted users with the given role.
func (r *UserRepo) CountByRole(ctx context.Context, role string) (int, error) {
	count, err := r.queriesFor(ctx).CountUsersByRole(ctx, role)
	if err != nil {
		return 0, fmt.Errorf("iam: count users by role: %w", err)
	}
	return int(count), nil
}

// textOrNil converts a nullable text column into *string (NULL, not empty string).
func textOrNil(value pgtype.Text) *string {
	if !value.Valid {
		return nil
	}
	text := value.String
	return &text
}

// optionalText converts a *string into a nullable text argument.
func optionalText(value *string) pgtype.Text {
	if value == nil {
		return pgtype.Text{}
	}
	return pgtype.Text{String: *value, Valid: true}
}

// optionalString converts "" into SQL NULL (《数据长什么样》: 未赋值一律 NULL).
func optionalString(value string) pgtype.Text {
	if value == "" {
		return pgtype.Text{}
	}
	return pgtype.Text{String: value, Valid: true}
}

// UsersByStudentIDs maps canonical student ids to user ids in one query.
//
// ORG's roster commit calls this through its IAMReader port. An empty input returns
// an empty map without touching the database (a commit with no existing students is
// a normal, not an error, case).
func (r *UserRepo) UsersByStudentIDs(ctx context.Context, studentIDs []string) (map[string]string, error) {
	result := make(map[string]string, len(studentIDs))
	if len(studentIDs) == 0 {
		return result, nil
	}
	rows, err := r.queriesFor(ctx).GetUsersByStudentIDs(ctx, studentIDs)
	if err != nil {
		return nil, fmt.Errorf("iam: load users by student ids: %w", err)
	}
	for _, row := range rows {
		if row.StudentID.Valid {
			result[row.StudentID.String] = row.ID.String()
		}
	}
	return result, nil
}

// UsersByIDs loads public member summaries in one query (ORG class members).
//
// It deliberately selects only the public projection from 《权限与可见性》: a class member
// list must never expose student numbers or emails.
func (r *UserRepo) UsersByIDs(ctx context.Context, ids []uuid.UUID) ([]app.UserSummary, error) {
	if len(ids) == 0 {
		return []app.UserSummary{}, nil
	}
	rows, err := r.queriesFor(ctx).GetUsersByIDs(ctx, ids)
	if err != nil {
		return nil, fmt.Errorf("iam: load users by ids: %w", err)
	}
	summaries := make([]app.UserSummary, 0, len(rows))
	for _, row := range rows {
		summaries = append(summaries, app.UserSummary{
			ID:        row.ID.String(),
			Username:  row.Username,
			Name:      row.Name,
			Role:      row.Role,
			Status:    row.Status,
			AvatarURL: row.AvatarUrl,
		})
	}
	return summaries, nil
}

// SearchUsersByNameOrUsername resolves a name/username keyword to public user
// summaries in one query (OJI sync-job filter). LIKE wildcards are matched
// literally, matching the admin keyword rule; soft-deleted accounts are absent.
func (r *UserRepo) SearchUsersByNameOrUsername(ctx context.Context, keyword string, limit int) ([]app.UserSummary, error) {
	if keyword == "" || limit <= 0 {
		return []app.UserSummary{}, nil
	}
	rows, err := r.queriesFor(ctx).SearchUsersByNameOrUsername(ctx, iamrepo.SearchUsersByNameOrUsernameParams{
		Keyword: escapeLike(keyword), Limit: int32(limit),
	})
	if err != nil {
		return nil, fmt.Errorf("iam: search users by name or username: %w", err)
	}
	summaries := make([]app.UserSummary, 0, len(rows))
	for _, row := range rows {
		summaries = append(summaries, app.UserSummary{
			ID: row.ID.String(), Username: row.Username, Name: row.Name,
			Role: row.Role, Status: row.Status, AvatarURL: row.AvatarUrl,
		})
	}
	return summaries, nil
}

// UsersStudentIDs maps existing non-deleted user ids to their student numbers in
// one query. It deliberately carries PII for staff-only views (TASK progress) and
// is separate from UsersByIDs, whose public projection never includes it. A NULL
// student_id is returned as a nil value; unknown or soft-deleted ids are absent.
func (r *UserRepo) UsersStudentIDs(ctx context.Context, ids []uuid.UUID) (map[string]*string, error) {
	result := make(map[string]*string, len(ids))
	if len(ids) == 0 {
		return result, nil
	}
	rows, err := r.queriesFor(ctx).GetUsersStudentIDs(ctx, ids)
	if err != nil {
		return nil, fmt.Errorf("iam: load users student ids: %w", err)
	}
	for _, row := range rows {
		result[row.ID.String()] = textOrNil(row.StudentID)
	}
	return result, nil
}

// escapeLike keeps an admin keyword literal inside the SQL ILIKE pattern.
//
// "%" and "_" are LIKE wildcards: without escaping, searching "2202_1" would also
// match "22021" and "%" would match every user. Same rule as the ORG roster and
// TEAM list queries; the query declares ESCAPE '\' so the escape character never
// depends on the server default.
func escapeLike(keyword string) string {
	if keyword == "" {
		return ""
	}
	return strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`).Replace(keyword)
}

// ActiveUserIDs returns every ACTIVE, non-deleted user id in one query.
//
// CNT's broadcast fan-out reads this through IAM's Reader when the River job runs
// (《文化与公告》 #3); the list is deliberately not snapshotted at creation time.
func (r *UserRepo) ActiveUserIDs(ctx context.Context) ([]uuid.UUID, error) {
	rows, err := r.queriesFor(ctx).GetActiveUserIDs(ctx)
	if err != nil {
		return nil, fmt.Errorf("iam: load active user ids: %w", err)
	}
	return rows, nil
}

// SessionVersion reads the authoritative counter used to invalidate stale sessions.
//
// A missing row means the account was deleted (or hard-removed): the middleware maps
// that sentinel to 401 and destroys the session, instead of the generic 503 used for
// infrastructure failures.
func (r *UserRepo) SessionVersion(ctx context.Context, userID string) (int, error) {
	id, err := uuid.Parse(userID)
	if err != nil {
		return 0, session.ErrSessionUserGone
	}
	version, err := r.queriesFor(ctx).GetSessionVersion(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, session.ErrSessionUserGone
	}
	if err != nil {
		return 0, fmt.Errorf("iam: read session version for %s: %w", userID, err)
	}
	return int(version), nil
}

// IAM export identity read (《导出》 #8): only the EXP worker calls it and the
// projection exists solely to name export files.

// UsersExportIdentities loads the export-only projection in one query.
//
// Unlike UsersByIDs this includes soft-deleted users: an export job can finish
// after the account deletion races with the worker, and the file name still needs
// the last known identity. It returns the student number, so it is never used by
// a public contract (《导出》 #9).
func (r *UserRepo) UsersExportIdentities(ctx context.Context, ids []uuid.UUID) ([]app.ExportIdentity, error) {
	if len(ids) == 0 {
		return []app.ExportIdentity{}, nil
	}
	rows, err := r.queriesFor(ctx).GetUsersExportIdentities(ctx, ids)
	if err != nil {
		return nil, fmt.Errorf("iam: load export identities: %w", err)
	}
	identities := make([]app.ExportIdentity, 0, len(rows))
	for _, row := range rows {
		identities = append(identities, app.ExportIdentity{
			UserID:    row.ID.String(),
			StudentID: textOrNil(row.StudentID),
			Name:      row.Name,
			Username:  row.Username,
		})
	}
	return identities, nil
}
