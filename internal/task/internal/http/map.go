package http

import (
	"time"

	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"

	privateapi "jufe-algo/api/gen/go/private"
	taskapp "jufe-algo/internal/task/app"
	"jufe-algo/internal/task/internal/domain"
)

// mustUUID converts a stored id string; invalid ids cannot come from the DB.
func mustUUID(value string) openapi_types.UUID {
	parsed, err := uuid.Parse(value)
	if err != nil {
		return openapi_types.UUID{}
	}
	return openapi_types.UUID(parsed)
}

// uuidString renders an optional generated uuid ("" when absent).
func uuidString(value *openapi_types.UUID) string {
	if value == nil {
		return ""
	}
	return value.String()
}

// taskOf maps one app task view to the generated Task schema.
func taskOf(view taskapp.TaskView) privateapi.Task {
	return privateapi.Task{
		Id: mustUUID(view.ID), Title: view.Title, Description: view.Description,
		CreatorId: mustUUID(view.CreatorID), CreatorRole: privateapi.UserRole(view.CreatorRole),
		StartAt: view.StartAt, DueAt: view.DueAt, Status: privateapi.TaskStatus(view.Status),
		CreatedAt: view.CreatedAt, UpdatedAt: view.UpdatedAt, ArchivedAt: view.ArchivedAt,
		ItemCount: view.ItemCount, Items: itemsOf(view.Items), Targets: targetsOf(view.Targets),
		MyCompleted: view.MyCompleted,
	}
}

func tasksOf(rows []taskapp.ListRow) []privateapi.Task {
	items := make([]privateapi.Task, 0, len(rows))
	for _, row := range rows {
		items = append(items, taskOf(row.Task))
	}
	return items
}

func itemsOf(views []taskapp.ItemView) []privateapi.TaskItem {
	items := make([]privateapi.TaskItem, 0, len(views))
	for _, view := range views {
		item := privateapi.TaskItem{
			Id: mustUUID(view.ID), Type: privateapi.TaskItemType(view.Type), Sort: view.Sort,
		}
		if view.Platform != "" {
			platform := privateapi.TaskItemPlatform(view.Platform)
			item.Platform = &platform
		}
		item.ProblemKey = optionalString(view.ProblemKey)
		item.ProblemName = optionalString(view.ProblemName)
		item.ProblemUrl = optionalString(view.ProblemURL)
		item.TargetCount = optionalInt(view.TargetCount)
		item.ManualTitle = optionalString(view.ManualTitle)
		item.ManualDesc = optionalString(view.ManualDesc)
		items = append(items, item)
	}
	return items
}

func targetsOf(views []taskapp.TargetView) []privateapi.TaskTarget {
	targets := make([]privateapi.TaskTarget, 0, len(views))
	for _, view := range views {
		targets = append(targets, privateapi.TaskTarget{
			Type: privateapi.TaskTargetType(view.Type), TargetId: mustUUID(view.ID), Name: view.Name,
		})
	}
	return targets
}

// createInput maps the generated create/patch body to the app input.
func createInput(body privateapi.TaskCreateRequest) taskapp.CreateInput {
	items := make([]domain.ItemInput, 0, len(body.Items))
	for _, item := range body.Items {
		items = append(items, domain.ItemInput{
			Type: string(item.Type), Platform: platformInputString(item.Platform),
			ProblemKey: stringOrEmpty(item.ProblemKey), ProblemName: stringOrEmpty(item.ProblemName),
			ProblemURL: stringOrEmpty(item.ProblemUrl), TargetCount: item.TargetCount,
			ManualTitle: stringOrEmpty(item.ManualTitle), ManualDesc: stringOrEmpty(item.ManualDesc),
			Sort: item.Sort,
		})
	}
	targets := make([]domain.TargetInput, 0, len(body.Targets))
	for _, target := range body.Targets {
		targets = append(targets, domain.TargetInput{Type: string(target.Type), ID: target.TargetId.String()})
	}
	return taskapp.CreateInput{
		Title: body.Title, Description: stringOrEmpty(body.Description),
		StartAt: body.StartAt, DueAt: body.DueAt, Items: items, Targets: targets,
	}
}

// statisticsOf maps the app statistics projection.
func statisticsOf(stats taskapp.TaskStatistics) privateapi.TaskStatistics {
	items := make([]privateapi.TaskItemStatistics, 0, len(stats.Items))
	for _, item := range stats.Items {
		items = append(items, privateapi.TaskItemStatistics{
			ItemId: mustUUID(item.ItemID), Type: privateapi.TaskItemType(item.Type),
			Sort: item.Sort, Label: item.Label, DoneCount: item.Done,
		})
	}
	return privateapi.TaskStatistics{
		TaskId: mustUUID(stats.TaskID), Title: stats.TaskTitle,
		Status: privateapi.TaskStatus(stats.Status), StartAt: stats.StartAt, DueAt: stats.DueAt,
		TotalMembers: stats.TotalMembers, DoneMembers: stats.CompletedMembers,
		CompletionRate: stats.CompletionRate, Items: items,
		FromSnapshot: stats.FromSnapshot, GeneratedAt: stats.GeneratedAt,
	}
}

// progressOf maps the member progress matrix.
func progressOf(view taskapp.TaskProgressView) privateapi.TaskProgress {
	members := make([]privateapi.TaskProgressMember, 0, len(view.Members))
	for _, member := range view.Members {
		items := make([]privateapi.TaskProgressItem, 0, len(member.Items))
		for _, item := range member.Items {
			items = append(items, privateapi.TaskProgressItem{
				ItemId: mustUUID(item.ItemID), Done: item.Done, Checked: item.Checked,
			})
		}
		members = append(members, privateapi.TaskProgressMember{
			UserId: mustUUID(member.UserID), Username: member.Username, Name: member.Name,
			StudentId: member.StudentID,
			ClassName: optionalString(member.ClassName), TeamName: optionalString(member.TeamName),
			Done: member.Done, Total: member.Total, Percent: member.Percent,
			Completed: member.Completed, Items: items,
		})
	}
	return privateapi.TaskProgress{
		TaskId: mustUUID(view.TaskID), Status: privateapi.TaskStatus(view.Status),
		Totals: privateapi.TaskProgressTotals{
			Done: view.Totals.Done, Total: view.Totals.Total, Percent: view.Totals.Percent,
		},
		Members: members, FromSnapshot: view.FromSnapshot, GeneratedAt: view.GeneratedAt,
	}
}

// checkResultOf maps the idempotent confirmation result.
func checkResultOf(result taskapp.ManualCheckResult) privateapi.TaskCheckResult {
	return privateapi.TaskCheckResult{
		TaskId: mustUUID(result.TaskID), ItemId: mustUUID(result.ItemID),
		UserId: mustUUID(result.UserID), Checked: result.Checked,
		CheckedBy: mustUUID(result.CheckedBy), CheckedAt: result.CheckedAt, Note: result.Note,
	}
}

// summaryRowsOf maps object-summary rows.
func summaryRowsOf(rows []taskapp.TargetSummaryRow) []privateapi.TaskTargetSummary {
	items := make([]privateapi.TaskTargetSummary, 0, len(rows))
	for _, row := range rows {
		items = append(items, privateapi.TaskTargetSummary{
			TaskId: mustUUID(row.TaskID), Title: row.Title, Status: privateapi.TaskStatus(row.Status),
			DueAt: row.DueAt, ItemCount: row.ItemCount, TotalMembers: row.TotalMembers,
			DoneMembers: row.DoneMembers, CompletionRate: row.CompletionRate,
		})
	}
	return items
}

// statusFilterString dereferences the optional status filter ("" = ACTIVE default).
func statusFilterString(value *privateapi.TaskStatusFilter) string {
	if value == nil {
		return ""
	}
	return string(*value)
}

// targetTypeFilterString dereferences the optional target_type filter.
func targetTypeFilterString(value *privateapi.TaskTargetType) string {
	if value == nil {
		return ""
	}
	return string(*value)
}

func platformInputString(value *privateapi.TaskItemInputPlatform) string {
	if value == nil {
		return ""
	}
	return string(*value)
}

func stringOrEmpty(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

func intOrZero(value *privateapi.Limit) int {
	if value == nil {
		return 0
	}
	return int(*value)
}

func optionalString(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}

func optionalInt(value int) *int {
	if value <= 0 {
		return nil
	}
	return &value
}

// listCursor is the decoded keyset continuation.
type listCursor struct {
	BeforeCreatedAt *time.Time
	BeforeID        string
}
