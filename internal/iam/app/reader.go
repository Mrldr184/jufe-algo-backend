package app

import (
	"context"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"

	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/problem"
)

// Cross-domain read port: ORG resolves student numbers to user ids during roster
// imports (名单导入) without touching the iam schema itself (ADR-007).

// StudentIDLookup is the repo-side port (batched queries only, no N+1).
type StudentIDLookup interface {
	UsersByStudentIDs(ctx context.Context, studentIDs []string) (map[string]string, error)
	UsersByIDs(ctx context.Context, ids []uuid.UUID) ([]UserSummary, error)
	SearchUsersByNameOrUsername(ctx context.Context, keyword string, limit int) ([]UserSummary, error)
	UsersStudentIDs(ctx context.Context, ids []uuid.UUID) (map[string]*string, error)
	UsersExportIdentities(ctx context.Context, ids []uuid.UUID) ([]ExportIdentity, error)
	ActiveUserIDs(ctx context.Context) ([]uuid.UUID, error)
	SessionVersion(ctx context.Context, userID string) (int, error)
}

// ExportIdentity is the EXP-only projection used to name export files
// (《导出》 #8: 学号/姓名只在文件名，不进文件内容/日志/审计).
//
// It deliberately carries the student number, so it must never be exposed on a
// public contract: only the EXP worker calls GetExportIdentities.
type ExportIdentity struct {
	UserID    string
	StudentID *string
	Name      string
	Username  string
}

// UserSummary is the public member projection (《权限与可见性》: no student id, no email).
type UserSummary struct {
	ID        string
	Username  string
	Name      string
	Role      string
	Status    string
	AvatarURL string
}

// UserDirectory is IAM's cross-domain batch read port for public user summaries.
// Cross-domain consumers depend on this one shared interface instead of declaring
// identical copies; *Reader implements it.
type UserDirectory interface {
	GetUsersByIDs(ctx context.Context, userIDs []string) ([]UserSummary, error)
}

// UserSearchDirectory extends UserDirectory with the name/username candidate
// search used by admin filters and sync-job user resolution.
type UserSearchDirectory interface {
	UserDirectory
	SearchUsers(ctx context.Context, keyword string, limit int) ([]UserSummary, error)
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

// SearchUsers returns public summaries whose username or name contains keyword
// (case-insensitive; LIKE wildcards are matched literally), ordered by username
// then id. The keyword is trimmed and must be non-empty; limit bounds the
// candidate set so callers can pass max+1 and reject an ambiguous filter.
func (r *Reader) SearchUsers(ctx context.Context, keyword string, limit int) ([]UserSummary, error) {
	keyword = strings.TrimSpace(keyword)
	if keyword == "" || limit <= 0 {
		return []UserSummary{}, nil
	}
	result, err := r.users.SearchUsersByNameOrUsername(ctx, keyword, limit)
	if err != nil {
		return nil, fmt.Errorf("reader: search users: %w", err)
	}
	return result, nil
}

// MaxUserQueryRunes bounds a name/username keyword filter. It matches the
// longest identity column (iam.users.name is 1..64 characters).
const MaxUserQueryRunes = 64

// NormalizeUserQuery trims a name/username filter keyword and rejects
// overlong or control-character input. Empty means "no keyword filter".
// Cross-domain callers (sync jobs, operation logs) share these rules.
func NormalizeUserQuery(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	if utf8.RuneCountInString(trimmed) > MaxUserQueryRunes {
		return "", problem.ErrInvalid("用户筛选不能超过 64 个字符。")
	}
	if strings.IndexFunc(trimmed, unicode.IsControl) >= 0 {
		return "", problem.ErrInvalid("用户筛选包含非法字符。")
	}
	return trimmed, nil
}

// GetStudentIDsByUserIDs returns user_id -> 10-digit student number for existing
// (non-deleted) users. It deliberately carries student numbers, so it is a
// separate staff-only read port: public summaries (UserSummary) never include
// them. A present key with a nil value means the account exists without a
// student number; unknown, soft-deleted or malformed ids are absent.
func (r *Reader) GetStudentIDsByUserIDs(ctx context.Context, userIDs []string) (map[string]*string, error) {
	ids := make([]uuid.UUID, 0, len(userIDs))
	for _, raw := range userIDs {
		id, err := uuid.Parse(raw)
		if err != nil {
			continue // malformed ids cannot come from the database
		}
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		return map[string]*string{}, nil
	}
	result, err := r.users.UsersStudentIDs(ctx, ids)
	if err != nil {
		return nil, fmt.Errorf("reader: student ids by user ids: %w", err)
	}
	return result, nil
}

// GetExportIdentities returns the export-only identity of the requested users.
//
// Unknown or malformed ids are simply absent from the map: the EXP worker falls
// back to user-<id> in the file name (《导出》 #8) instead of failing the job.
func (r *Reader) GetExportIdentities(ctx context.Context, userIDs []string) (map[string]ExportIdentity, error) {
	result := make(map[string]ExportIdentity, len(userIDs))
	ids := make([]uuid.UUID, 0, len(userIDs))
	for _, raw := range userIDs {
		id, err := uuid.Parse(raw)
		if err != nil {
			continue // malformed ids cannot come from the database
		}
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		return result, nil
	}
	rows, err := r.users.UsersExportIdentities(ctx, ids)
	if err != nil {
		return nil, fmt.Errorf("reader: export identities: %w", err)
	}
	for _, row := range rows {
		result[row.UserID] = row
	}
	return result, nil
}

// GetActiveUserIDs returns every ACTIVE, non-deleted user id (CNT broadcast
// fan-out). The list is read when the River job runs, not when the broadcast is
// created, so users activated later still receive it (《文化与公告》 #3).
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

// Principal implements platform/httpapi.PrincipalSource: the role and the audit
// display-name snapshot come from the account row, never from the client. A
// session whose user row is gone (deleted, or never a valid id) is simply
// unauthenticated; a row that is not the requested account is never trusted.
func (r *Reader) Principal(ctx context.Context, userID string) (authz.Principal, error) {
	users, err := r.GetUsersByIDs(ctx, []string{userID})
	if err != nil {
		return authz.Principal{}, err
	}
	if len(users) == 0 || users[0].ID != userID {
		return authz.Principal{}, problem.ErrUnauthenticated("请先登录。")
	}
	user := users[0]
	name := user.Name
	if name == "" {
		name = user.Username
	}
	return authz.Principal{UserID: user.ID, Role: authz.Role(user.Role), Name: name}, nil
}

// ReportStructure is IAM's read-only account projection for the admin period report.
type ReportStructure struct {
	AccountsTotal, EligibleMembers                                    int64
	ExcludedDeleted, ExcludedTest, ExcludedTeacher, ExcludedNonActive int64
	NewMembers                                                        int64
	RoleStudent, RoleAssistant, RoleAdmin, RoleTeacher                int64
}

// ReportStore is the tx-aware persistence seam owned by IAM.
type ReportStore interface {
	ReportStructure(ctx context.Context, from, to time.Time) (ReportStructure, error)
	EligibleUserIDs(ctx context.Context) ([]string, error)
}

// ReportService exposes IAM's report read surface to the ADM orchestrator.
type ReportService struct{ store ReportStore }

func NewReportService(store ReportStore) *ReportService { return &ReportService{store: store} }

func (s *ReportService) ReportStructure(ctx context.Context, from, to time.Time) (ReportStructure, error) {
	return s.store.ReportStructure(ctx, from, to)
}

func (s *ReportService) EligibleUserIDs(ctx context.Context) ([]string, error) {
	return s.store.EligibleUserIDs(ctx)
}
