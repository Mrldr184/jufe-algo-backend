package testutil

// Cross-domain adapters for the EXP module wiring. The same adapters are needed
// by test/w5 and internal/export's DSN-gated stack; keeping one copy avoids the
// two stacks drifting apart from cmd/server's wiring shape.

import (
	"context"

	exportapp "jufe-algo/internal/export/app"
	iamapp "jufe-algo/internal/iam/app"
	ojdataapp "jufe-algo/internal/ojdata/app"
	orgapp "jufe-algo/internal/org/app"
)

type iamExportAdapter struct{ reader *iamapp.Reader }

// IAMExportSource adapts IAM's reader to EXP's IdentitySource port.
func IAMExportSource(reader *iamapp.Reader) exportapp.IdentitySource {
	return iamExportAdapter{reader: reader}
}

func (a iamExportAdapter) GetUsersByIDs(ctx context.Context, userIDs []string) ([]exportapp.UserSummary, error) {
	users, err := a.reader.GetUsersByIDs(ctx, userIDs)
	if err != nil {
		return nil, err
	}
	out := make([]exportapp.UserSummary, 0, len(users))
	for _, user := range users {
		out = append(out, exportapp.UserSummary{ID: user.ID, Username: user.Username, Name: user.Name, Role: user.Role})
	}
	return out, nil
}

func (a iamExportAdapter) GetExportIdentities(ctx context.Context, userIDs []string) (map[string]exportapp.ExportIdentity, error) {
	raw, err := a.reader.GetExportIdentities(ctx, userIDs)
	if err != nil {
		return nil, err
	}
	out := make(map[string]exportapp.ExportIdentity, len(raw))
	for id, identity := range raw {
		out[id] = exportapp.ExportIdentity{StudentID: identity.StudentID, Name: identity.Name, Username: identity.Username}
	}
	return out, nil
}

type orgExportAdapter struct{ reader *orgapp.Reader }

// OrgExportSource adapts ORG's reader to EXP's OrgSource port.
func OrgExportSource(reader *orgapp.Reader) exportapp.OrgSource {
	return orgExportAdapter{reader: reader}
}

func (a orgExportAdapter) GetClassBrief(ctx context.Context, classID string) (exportapp.ClassBrief, error) {
	brief, err := a.reader.GetClassBrief(ctx, classID)
	if err != nil {
		return exportapp.ClassBrief{}, orgapp.AsProblem(err)
	}
	return exportapp.ClassBrief{ID: brief.ID, Type: brief.Type, Name: brief.Name}, nil
}

func (a orgExportAdapter) ListClassMembers(ctx context.Context, classID, classType string) ([]string, error) {
	return a.reader.ListClassMembers(ctx, classID, classType)
}

func (a orgExportAdapter) GetUserOrg(ctx context.Context, userID string) (exportapp.UserOrg, error) {
	userOrg, err := a.reader.GetUserOrg(ctx, userID)
	if err != nil {
		return exportapp.UserOrg{}, err
	}
	out := exportapp.UserOrg{}
	if userOrg.AdminClass != nil {
		out.AdminClassID = userOrg.AdminClass.ID
	}
	if userOrg.ElectiveClass != nil {
		out.ElectiveClassID = userOrg.ElectiveClass.ID
	}
	return out, nil
}

type ojdExportAdapter struct{ service *ojdataapp.ExportService }

// OJDExportSource adapts OJD's export read model to EXP's SubmissionSource port.
func OJDExportSource(service *ojdataapp.ExportService) exportapp.SubmissionSource {
	return ojdExportAdapter{service: service}
}

func (a ojdExportAdapter) ExportPage(ctx context.Context, userID string, query exportapp.ExportQuery,
	after exportapp.ExportCursor, limit int) ([]exportapp.ExportRow, exportapp.ExportCursor, error) {
	rows, next, err := a.service.ExportPage(ctx, userID, ojdataapp.ExportQuery{
		From: query.From, To: query.To, Platforms: query.Platforms, OnlyAC: query.OnlyAC,
	}, ojdataapp.ExportCursor{SubmittedAt: after.SubmittedAt, ID: after.ID}, limit)
	if err != nil {
		return nil, exportapp.ExportCursor{}, err
	}
	out := make([]exportapp.ExportRow, 0, len(rows))
	for _, row := range rows {
		out = append(out, exportapp.ExportRow{ID: row.ID, SubmittedAt: row.SubmittedAt, Platform: row.Platform,
			ProblemKey: row.ProblemKey, ProblemName: row.ProblemName, Verdict: row.Verdict})
	}
	return out, exportapp.ExportCursor{SubmittedAt: next.SubmittedAt, ID: next.ID}, nil
}

func (a ojdExportAdapter) CountExportRows(ctx context.Context, userIDs []string, query exportapp.ExportQuery) (int64, error) {
	return a.service.CountExportRows(ctx, userIDs, ojdataapp.ExportQuery{
		From: query.From, To: query.To, Platforms: query.Platforms, OnlyAC: query.OnlyAC,
	})
}
