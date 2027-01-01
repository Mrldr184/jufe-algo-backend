package app

import (
	"context"
	"log/slog"

	iamapp "jufe-algo/internal/iam/app"
	"jufe-algo/internal/org/internal/domain"
	"jufe-algo/internal/platform/audit"
	"jufe-algo/internal/platform/clock"

	"jufe-algo/internal/platform/tx"

	"jufe-algo/internal/platform/authz"
)

// ClaimService orchestrates student claim registration (《用户与登录》).
//
// ORG owns the roster row and the membership write; IAM owns credentials and
// student_id/username uniqueness (iamapp.Registrar runs inside ORG's tx).
type ClaimService struct {
	placement *PlacementService
	registrar iamapp.Registrar
	tx        tx.Runner
	clock     clock.Clock
	audit     audit.Writer
	logger    *slog.Logger
}

// NewClaimService wires the claim use case.
func NewClaimService(placement *PlacementService, registrar iamapp.Registrar, tx tx.Runner,
	clk clock.Clock, writer audit.Writer, logger *slog.Logger) *ClaimService {
	return &ClaimService{placement: placement, registrar: registrar, tx: tx,
		clock: clk, audit: writer, logger: logger}
}

// ClaimInput is the public claim payload.
type ClaimInput struct {
	StudentID string
	Name      string
	Username  string
	Password  string
}

// ClaimResult is the created account summary (no session: login follows).
//
// Identity fields are passed through from IAM's CreateStudent projection so the
// HTTP layer renders exactly what IAM decided (role/status stay single-sourced).
type ClaimResult struct {
	UserID          string
	Username        string
	StudentID       string
	Name            string
	Role            string
	Status          string
	AvatarURL       string
	AdminClassID    string
	ElectiveClassID string
}

// Claim locks the roster row, creates the IAM user and writes the membership in
// one transaction. Concurrent claims for the same student succeed at most once:
// IAM's unique constraints on student_id/username are the final guard.
func (s *ClaimService) Claim(ctx context.Context, in ClaimInput) (ClaimResult, error) {
	studentID, name, err := domain.ValidateClaimInput(in.StudentID, in.Name)
	if err != nil {
		return ClaimResult{}, err
	}
	var result ClaimResult
	err = s.tx.WithTx(ctx, func(ctx context.Context) error {
		student, err := s.placement.StudentForClaim(ctx, studentID)
		if err != nil {
			return err
		}
		if err := domain.MatchClaimName(student, name); err != nil {
			return err
		}
		user, err := s.registrar.CreateStudent(ctx, iamapp.StudentRegistration{
			Username: in.Username, Name: student.Name, Password: in.Password, StudentID: studentID,
		})
		if err != nil {
			return err
		}
		if err := s.placement.PlaceUser(ctx, user.ID, student); err != nil {
			return err
		}
		result = ClaimResult{
			UserID: user.ID, Username: user.Username, StudentID: studentID, Name: student.Name,
			Role: user.Role, Status: user.Status, AvatarURL: user.AvatarURL,
			AdminClassID: student.AdminClassID, ElectiveClassID: student.ElectiveClassID,
		}
		return nil
	})
	if err != nil {
		return ClaimResult{}, err
	}
	// Detail must stay PII-free (《导出》): no student id or name.
	writeAudit(ctx, s.logger, s.audit, authz.Principal{UserID: result.UserID, Name: result.Name,
		Role: authz.Role(result.Role)},
		"auth.claim-register", "user", result.UserID, map[string]any{
			"adminClassMatched":    result.AdminClassID != "",
			"electiveClassMatched": result.ElectiveClassID != "",
		})
	return result, nil
}
