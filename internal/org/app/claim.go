package app

import (
	"context"
	"log/slog"

	iamapp "jufe-algo/internal/iam/app"
	"jufe-algo/internal/org/internal/domain"
	"jufe-algo/internal/platform/audit"
	"jufe-algo/internal/platform/clock"
	"jufe-algo/internal/platform/problem"
)

// ClaimService orchestrates student claim registration (W2-13 / 08 §2.2).
//
// ORG owns the roster match and the membership write; IAM owns credentials and
// student_id/username uniqueness (iamapp.Registrar runs inside ORG's tx).
type ClaimService struct {
	batches   RosterRepo
	classes   ClassRepo
	members   MembershipRepo
	iam       IAMReader
	registrar iamapp.Registrar
	tx        TxRunner
	clock     clock.Clock
	audit     audit.Writer
	logger    *slog.Logger
}

// NewClaimService wires the claim use case.
func NewClaimService(batches RosterRepo, classes ClassRepo, members MembershipRepo, iam IAMReader, registrar iamapp.Registrar, tx TxRunner, clk clock.Clock, writer audit.Writer, logger *slog.Logger) *ClaimService {
	return &ClaimService{batches: batches, classes: classes, members: members, iam: iam,
		registrar: registrar, tx: tx, clock: clk, audit: writer, logger: logger}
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
	UserID        string
	Username      string
	StudentID     string
	Name          string
	Role          string
	Status        string
	AvatarURL     string
	AdminClass    string
	ElectiveClass string
}

// Claim matches the roster, creates the IAM user and writes memberships in one
// transaction. Concurrent claims for the same student succeed at most once:
// IAM's unique constraints on student_id/username are the final guard.
func (s *ClaimService) Claim(ctx context.Context, in ClaimInput) (ClaimResult, error) {
	studentID, name, err := domain.ValidateClaimInput(in.StudentID, in.Name)
	if err != nil {
		return ClaimResult{}, err
	}
	var result ClaimResult
	err = s.tx.WithTx(ctx, func(ctx context.Context) error {
		entries, err := s.batches.LatestCommittedForStudent(ctx, studentID)
		if err != nil {
			return err
		}
		match, err := domain.ResolveClaim(toClaimEntries(entries), studentID, name)
		if err != nil {
			return err
		}
		classIDs, err := s.resolveClaimClasses(ctx, match)
		if err != nil {
			return err
		}
		user, err := s.registrar.CreateStudent(ctx, iamapp.StudentRegistration{
			Username: in.Username, Name: match.Name, Password: in.Password, StudentID: studentID,
		})
		if err != nil {
			return err
		}
		if err := s.writeClaimMemberships(ctx, user.ID, entries, classIDs); err != nil {
			return err
		}
		result = ClaimResult{
			UserID: user.ID, Username: user.Username, StudentID: studentID, Name: match.Name,
			Role: user.Role, Status: user.Status, AvatarURL: user.AvatarURL,
			AdminClass: match.AdminClass, ElectiveClass: match.ElectiveClass,
		}
		return nil
	})
	if err != nil {
		return ClaimResult{}, err
	}
	// Detail must stay PII-free (08 §2.15-9): no student id, name or email.
	writeAudit(ctx, s.logger, s.audit, Actor{ID: result.UserID, Name: result.Name, Role: result.Role,
		RequestID: problem.TraceID(ctx)},
		"auth.claim-register", "user", result.UserID, map[string]any{
			"adminClassMatched":    result.AdminClass != "",
			"electiveClassMatched": result.ElectiveClass != "",
		})
	return result, nil
}

// toClaimEntries adapts committed roster rows to the domain claim projection.
func toClaimEntries(entries []CommittedEntry) []domain.ClaimEntry {
	out := make([]domain.ClaimEntry, 0, len(entries))
	for _, entry := range entries {
		out = append(out, domain.ClaimEntry{
			Kind: entry.Kind, StudentID: entry.StudentID, Name: entry.Name, ClassName: entry.ClassName,
		})
	}
	return out
}

// resolveClaimClasses maps the matched class names to active class ids.
// The names come from committed roster rows, so a missing class is a data fault.
func (s *ClaimService) resolveClaimClasses(ctx context.Context, match domain.ClaimMatch) (map[string]string, error) {
	ids := map[string]string{}
	for _, name := range []string{match.AdminClass, match.ElectiveClass} {
		if name == "" {
			continue
		}
		class, found, err := s.classes.GetByTypeAndName(ctx, classTypeForName(name, match), name)
		if err != nil {
			return nil, err
		}
		if !found || !class.IsActive() {
			// 422 UNPROCESSABLE (project owner ruling): the roster data points at a class
			// that does not exist / is archived — the data does not satisfy a
			// precondition. 409 is reserved for CAS/uniqueness conflicts.
			return nil, domain.Unprocessable("名单中的班级 %q 不存在或已归档，请联系管理员重新导入名单", name)
		}
		ids[name] = class.ID
	}
	return ids, nil
}

// classTypeForName picks the class kind by comparing against the claim match.
func classTypeForName(name string, match domain.ClaimMatch) string {
	if name == match.ElectiveClass {
		return domain.ClassTypeElective
	}
	return domain.ClassTypeAdmin
}

// writeClaimMemberships writes both membership columns with the source batch id.
func (s *ClaimService) writeClaimMemberships(ctx context.Context, userID string, entries []CommittedEntry, classIDs map[string]string) error {
	for _, entry := range entries {
		classID := classIDs[entry.ClassName]
		if classID == "" {
			continue
		}
		switch entry.Kind {
		case domain.RosterKindAdmin:
			if err := s.members.UpsertAdmin(ctx, userID, classID, entry.BatchID); err != nil {
				return err
			}
		case domain.RosterKindElective:
			if err := s.members.UpsertElective(ctx, userID, classID, entry.BatchID); err != nil {
				return err
			}
		}
	}
	return nil
}
