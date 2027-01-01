package app

// Registration use cases: teacher invite codes (《用户与登录》) and the student
// Registrar that ORG calls during claim registration (《用户与登录》).

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"jufe-algo/internal/platform/audit"
	"jufe-algo/internal/platform/clock"
	"jufe-algo/internal/platform/ids"
	"jufe-algo/internal/platform/problem"
	"jufe-algo/internal/platform/tx"

	"jufe-algo/internal/iam/internal/domain"
	"jufe-algo/internal/studentid"
)

// TeacherInviteConfigKey is the ops.system_configs key holding the invite hash.
const TeacherInviteConfigKey = "register.invite_code.teacher"

// TeacherRegistration is the public teacher sign-up payload.
type TeacherRegistration struct {
	InviteCode string
	Username   string
	Name       string
	Password   string
}

// StudentRegistration is the claim-registration payload ORG forwards to IAM.
type StudentRegistration struct {
	Username  string
	Name      string
	Password  string
	StudentID string
}

// Registrar is the IAM port ORG calls to create the student account inside its
// own transaction (《用户与登录》 #3). The caller passes its ctx so the insert joins the
// ambient tx; IAM never accepts an explicit tx argument.
type Registrar interface {
	CreateStudent(ctx context.Context, input StudentRegistration) (User, error)
}

// RegistrationService implements teacher registration and Registrar.
type RegistrationService struct {
	users   UserLookup
	writer  UserWriter
	tx      tx.Runner
	ids     ids.Source
	hasher  PasswordHasher
	invites ConfigReader
	clock   clock.Clock
	audit   audit.Writer
	logger  *slog.Logger
}

// NewRegistrationService builds the registration use case.
func NewRegistrationService(users UserLookup, writer UserWriter, tx tx.Runner, ids ids.Source,
	hasher PasswordHasher, invites ConfigReader, clk clock.Clock, auditWriter audit.Writer, logger *slog.Logger) *RegistrationService {
	if logger == nil {
		logger = slog.Default()
	}
	if clk == nil {
		clk = clock.System{}
	}
	return &RegistrationService{users: users, writer: writer, tx: tx, ids: ids,
		hasher: hasher, invites: invites, clock: clk, audit: auditWriter, logger: logger}
}

var _ Registrar = (*RegistrationService)(nil)

// RegisterTeacher validates the invite code and creates a TEACHER account.
//
// 《用户与登录》 #1: 201 with the user summary, no Location (anonymous creation).
func (s *RegistrationService) RegisterTeacher(ctx context.Context, input TeacherRegistration) (User, error) {
	username, name, err := validateRegistration(input.Username, input.Name, input.Password)
	if err != nil {
		return User{}, err
	}
	if err := s.verifyInviteCode(ctx, input.InviteCode); err != nil {
		return User{}, err
	}
	// The invitee chose the password, so it is user-set from the first login on.
	changedAt := s.clock.Now()
	return s.create(ctx, NewUser{
		Username: username, Name: name, Role: domain.RoleTeacher, Status: domain.StatusActive,
	}, input.Password, &changedAt, "iam.teacher.register")
}

// CreateStudent creates a STUDENT account for ORG claim registration.
//
// It runs inside the caller's transaction (nested WithTx reuses the outer one),
// so users + memberships commit atomically (《用户与登录》 #3).
func (s *RegistrationService) CreateStudent(ctx context.Context, input StudentRegistration) (User, error) {
	username, name, err := validateRegistration(input.Username, input.Name, input.Password)
	if err != nil {
		return User{}, err
	}
	// Shared pure rule package (internal/studentid): the claim entry point accepts
	// 7-digit, full-width and Excel-apostrophe input exactly like ORG does, so both
	// registration paths normalize identically instead of keeping two implementations.
	studentID, err := studentid.Normalize(input.StudentID)
	if err != nil {
		return User{}, problem.ErrInvalid(err.Error())
	}
	// No IAM audit row here: ORG owns the claim use case and writes the single
	// auth.claim-register row after its outer transaction commits. Writing
	// iam.student.register inside that tx would both double-count the claim
	// (06 W5-07 P0-10) and violate ADR-009 (audit must not join the business tx).
	// The claimant chose the password, so it is user-set from the first login on.
	changedAt := s.clock.Now()
	return s.create(ctx, NewUser{
		Username: username, Name: name, Role: domain.RoleStudent, Status: domain.StatusActive,
		StudentID: &studentID,
	}, input.Password, &changedAt, "")
}

// create runs the uniqueness checks, hash and insert in one transaction.
//
// passwordChangedAt is passed through to Insert: the caller decides whether the
// password was set by the user (non-nil) or machine-issued (nil).
func (s *RegistrationService) create(ctx context.Context, newUser NewUser, password string,
	passwordChangedAt *time.Time, action string) (User, error) {
	var created User
	err := s.tx.WithTx(ctx, func(txCtx context.Context) error {
		if err := s.ensureUnique(txCtx, newUser); err != nil {
			return err
		}
		hash, err := s.hasher.Hash(password)
		if err != nil {
			return err
		}
		newUser.PasswordHash = hash
		created, err = s.writer.Insert(txCtx, newUser, passwordChangedAt)
		return err
	})
	if err != nil {
		return User{}, err
	}
	// An empty action means the caller owns the audit row (student claim is
	// audited by ORG as auth.claim-register after commit).
	if action != "" {
		s.recordAudit(ctx, action, created)
	}
	return created, nil
}

// validateRegistration checks every public field before any DB work.
func validateRegistration(username, name, password string) (string, string, error) {
	username = domain.NormalizeUsername(username)
	if err := domain.ValidateUsername(username); err != nil {
		return "", "", err
	}
	name = domain.NormalizeName(name)
	if err := domain.ValidateName(name); err != nil {
		return "", "", err
	}
	if err := domain.ValidatePasswordPolicy(password); err != nil {
		return "", "", err
	}
	return username, name, nil
}

// errInvalidInviteCode is the single failure for every invite-code problem.
//
// 《用户与登录》 and the public contract require 422 (not 403) and must not reveal whether
// an invite code exists/is configured: unknown code, missing config and wrong hash all
// collapse into this one response.
var errInvalidInviteCode = problem.ErrUnprocessable("邀请码无效。")

// verifyInviteCode compares the submitted code with the stored salted hash.
func (s *RegistrationService) verifyInviteCode(ctx context.Context, code string) error {
	if code == "" {
		return problem.ErrInvalid("教师邀请码不能为空。")
	}
	if s.invites == nil {
		// Client sees exactly the wrong-code 422; ops sees the real cause.
		s.logger.WarnContext(ctx, "teacher registration rejected: invite code is not configured")
		return errInvalidInviteCode
	}
	raw, err := s.invites.Get(ctx, TeacherInviteConfigKey)
	if errors.Is(err, ErrConfigNotFound) {
		s.logger.WarnContext(ctx, "teacher registration rejected: invite code is not configured")
		return errInvalidInviteCode
	}
	if err != nil {
		return fmt.Errorf("load teacher invite config: %w", err)
	}
	var invite struct {
		Salt string `json:"salt"`
		Hash string `json:"hash"`
	}
	if err := json.Unmarshal(raw, &invite); err != nil {
		return fmt.Errorf("decode teacher invite config: %w", err)
	}
	digest, err := HashInviteCode(invite.Salt, code)
	if err != nil {
		return fmt.Errorf("compute invite digest: %w", err)
	}
	if !constantTimeEqualHex(digest, invite.Hash) {
		s.logger.WarnContext(ctx, "teacher registration rejected: invite code mismatch")
		return errInvalidInviteCode
	}
	return nil
}

func (s *RegistrationService) ensureUnique(ctx context.Context, candidate NewUser) error {
	if _, err := s.users.FindByUsername(ctx, candidate.Username); err == nil {
		return domain.ErrUsernameTaken
	} else if !errors.Is(err, domain.ErrUserNotFound) {
		return err
	}
	if candidate.StudentID != nil {
		if _, err := s.users.FindByStudentID(ctx, *candidate.StudentID); err == nil {
			return domain.ErrStudentIDTaken
		} else if !errors.Is(err, domain.ErrUserNotFound) {
			return err
		}
	}
	return nil
}

// recordAudit writes one best-effort audit row (ADR-009: never fails the request).
func (s *RegistrationService) recordAudit(ctx context.Context, action string, user User) {
	audit.BestEffort(ctx, s.logger, s.audit, audit.Entry{
		ActorName:  user.Username,
		Action:     action,
		TargetType: "user",
		TargetID:   user.ID,
	})
}
