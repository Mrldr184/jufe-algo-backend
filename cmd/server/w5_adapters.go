package main

// Cross-domain adapters for the EXP module (03 §1.7 single composition root).
//
// Every domain exposes its OWN narrow projection types (iam/app.UserSummary,
// org/app.ClassBrief, ojdata/app.ExportRow ...), so the composition root maps
// them here instead of letting one domain import another domain's app package.
// The same three adapters exist in internal/export/w5_export_stack_test.go; this
// is their production wiring.

import (
	"context"

	exportapp "jufe-algo/internal/export/app"
	iamapp "jufe-algo/internal/iam/app"
	ojdataapp "jufe-algo/internal/ojdata/app"
	orgapp "jufe-algo/internal/org/app"
	"jufe-algo/internal/platform/problem"
	taskmodule "jufe-algo/internal/task"
	taskapp "jufe-algo/internal/task/app"
	teamapp "jufe-algo/internal/team/app"
)

// iamIdentityAdapter implements export/app.IdentitySource on IAM's reader.
type iamIdentityAdapter struct {
	reader *iamapp.Reader
}

// GetUsersByIDs projects IAM summaries onto the EXP actor/name projection.
func (a iamIdentityAdapter) GetUsersByIDs(ctx context.Context, userIDs []string) ([]exportapp.UserSummary, error) {
	users, err := a.reader.GetUsersByIDs(ctx, userIDs)
	if err != nil {
		return nil, err
	}
	out := make([]exportapp.UserSummary, 0, len(users))
	for _, user := range users {
		out = append(out, exportapp.UserSummary{
			ID: user.ID, Username: user.Username, Name: user.Name, Role: user.Role,
		})
	}
	return out, nil
}

// GetExportIdentities projects the file-name identities (学号/姓名 only, 08 §2.15 #8).
func (a iamIdentityAdapter) GetExportIdentities(ctx context.Context,
	userIDs []string) (map[string]exportapp.ExportIdentity, error) {
	identities, err := a.reader.GetExportIdentities(ctx, userIDs)
	if err != nil {
		return nil, err
	}
	out := make(map[string]exportapp.ExportIdentity, len(identities))
	for id, identity := range identities {
		out[id] = exportapp.ExportIdentity{
			StudentID: identity.StudentID, Name: identity.Name, Username: identity.Username,
		}
	}
	return out, nil
}

// orgReaderAdapter implements export/app.OrgSource on ORG's reader.
type orgReaderAdapter struct {
	reader *orgapp.Reader
}

// GetClassBrief projects the class descriptor; a missing class stays NOT_FOUND so
// the EXP use case renders the contract's 403 without leaking existence.
func (a orgReaderAdapter) GetClassBrief(ctx context.Context, classID string) (exportapp.ClassBrief, error) {
	brief, err := a.reader.GetClassBrief(ctx, classID)
	if err != nil {
		return exportapp.ClassBrief{}, orgapp.AsProblem(err)
	}
	return exportapp.ClassBrief{ID: brief.ID, Type: brief.Type, Name: brief.Name}, nil
}

// ListClassMembers returns the class member ids (assistant scope + ZIP members).
func (a orgReaderAdapter) ListClassMembers(ctx context.Context, classID, classType string) ([]string, error) {
	return a.reader.ListClassMembers(ctx, classID, classType)
}

// GetUserOrg projects the caller's current classes (assistant scope check).
func (a orgReaderAdapter) GetUserOrg(ctx context.Context, userID string) (exportapp.UserOrg, error) {
	org, err := a.reader.GetUserOrg(ctx, userID)
	if err != nil {
		return exportapp.UserOrg{}, err
	}
	var out exportapp.UserOrg
	if org.AdminClass != nil {
		out.AdminClassID = org.AdminClass.ID
	}
	if org.ElectiveClass != nil {
		out.ElectiveClassID = org.ElectiveClass.ID
	}
	return out, nil
}

// submissionAdapter implements export/app.SubmissionSource on OJD's read model
// (real rows only; the zero-fake-row rule lives in OJD, 08 §2.15 #5).
type submissionAdapter struct {
	service *ojdataapp.ExportService
}

// ExportPage maps one ascending keyset page between the two app projections.
func (a submissionAdapter) ExportPage(ctx context.Context, userID string, query exportapp.ExportQuery,
	after exportapp.ExportCursor, limit int) ([]exportapp.ExportRow, exportapp.ExportCursor, error) {
	rows, next, err := a.service.ExportPage(ctx, userID, ojdataapp.ExportQuery{
		From: query.From, To: query.To, Platforms: query.Platforms, OnlyAC: query.OnlyAC,
	}, ojdataapp.ExportCursor{SubmittedAt: after.SubmittedAt, ID: after.ID}, limit)
	if err != nil {
		return nil, exportapp.ExportCursor{}, err
	}
	out := make([]exportapp.ExportRow, 0, len(rows))
	for _, row := range rows {
		out = append(out, exportapp.ExportRow{
			ID: row.ID, SubmittedAt: row.SubmittedAt, Platform: row.Platform,
			ProblemKey: row.ProblemKey, ProblemName: row.ProblemName, Verdict: row.Verdict,
		})
	}
	return out, exportapp.ExportCursor{SubmittedAt: next.SubmittedAt, ID: next.ID}, nil
}

// CountExportRows is the synchronous precheck before any file is written.
func (a submissionAdapter) CountExportRows(ctx context.Context, userIDs []string,
	query exportapp.ExportQuery) (int64, error) {
	return a.service.CountExportRows(ctx, userIDs, ojdataapp.ExportQuery{
		From: query.From, To: query.To, Platforms: query.Platforms, OnlyAC: query.OnlyAC,
	})
}

// --- TEAM/TASK export targets (W5-04/05) ------------------------------------

// teamSourceAdapter implements export/app.TeamSource on TEAM's Reader.
type teamSourceAdapter struct {
	reader *teamapp.Reader
}

// TeamBrief projects the team header; missing/dissolved teams stay ok=false and
// the EXP use case renders the contract's 403 (no existence leak).
func (a teamSourceAdapter) TeamBrief(ctx context.Context, teamID string) (exportapp.TeamBrief, bool, error) {
	brief, ok, err := a.reader.TeamBrief(ctx, teamID)
	if err != nil || !ok {
		return exportapp.TeamBrief{}, ok, err
	}
	return exportapp.TeamBrief{ID: brief.ID, Name: brief.Name, Status: brief.Status}, true, nil
}

// ListTeamMembers returns the current team member ids (TEAM export members).
func (a teamSourceAdapter) ListTeamMembers(ctx context.Context, teamID string) ([]string, error) {
	return a.reader.ListTeamMembers(ctx, teamID)
}

// taskSourceAdapter implements export/app.TaskSource on TASK's Reader.
//
// TASK's Reader already returns snapshot membership for ARCHIVED tasks, so the
// export gets 08 §2.11-4 semantics without reading task.* itself.
type taskSourceAdapter struct {
	reader *taskmodule.Reader
}

// TaskBrief projects the task header; a missing task stays ok=false (403 at the
// EXP boundary).
func (a taskSourceAdapter) TaskBrief(ctx context.Context, taskID string) (exportapp.TaskBrief, bool, error) {
	brief, err := a.reader.TaskBrief(ctx, taskID)
	if err != nil {
		if taskNotFound(err) {
			return exportapp.TaskBrief{}, false, nil
		}
		return exportapp.TaskBrief{}, false, err
	}
	title := brief.Title
	if brief.Status == "ARCHIVED" {
		// 08 §2.11-4: an archived export reads the frozen title from the snapshot,
		// not the live row. TaskMembers below already returns frozen membership.
		if snapshot, ok, snapErr := a.reader.TaskSnapshot(ctx, taskID); snapErr != nil {
			return exportapp.TaskBrief{}, false, snapErr
		} else if ok {
			title = snapshot.Title
		}
	}
	return exportapp.TaskBrief{ID: brief.ID, Title: title, Status: brief.Status}, true, nil
}

// TaskMembers returns current members for ACTIVE tasks and the frozen snapshot
// for ARCHIVED ones.
func (a taskSourceAdapter) TaskMembers(ctx context.Context, taskID string) ([]exportapp.TaskMember, error) {
	members, err := a.reader.TaskMembers(ctx, taskID)
	if err != nil {
		return nil, err
	}
	out := make([]exportapp.TaskMember, 0, len(members))
	for _, member := range members {
		out = append(out, exportapp.TaskMember{UserID: member.UserID, Name: member.Name})
	}
	return out, nil
}

// taskNotFound classifies TASK's domain NOT_FOUND through its problem mapping.
func taskNotFound(err error) bool {
	boundary := problem.AsError(taskapp.AsProblem(err))
	return boundary != nil && boundary.Code == problem.NotFound
}
