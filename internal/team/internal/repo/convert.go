package repo

import (
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"jufe-algo/internal/team/internal/domain"
	teamrepo "jufe-algo/internal/team/internal/repo/db"
)

// parseUUID converts a string id to the uuid.UUID sqlc expects for query params.
func parseUUID(id string) (uuid.UUID, error) {
	parsed, err := uuid.Parse(id)
	if err != nil {
		return uuid.UUID{}, fmt.Errorf("team: invalid uuid %q: %w", id, err)
	}
	return parsed, nil
}

// uuidString renders a non-null uuid column.
func uuidString(id uuid.UUID) string { return id.String() }

// uuidPtrString renders a nullable uuid column ("" when NULL).
func uuidPtrString(id *uuid.UUID) string {
	if id == nil {
		return ""
	}
	return id.String()
}

// optionalUUID converts an optional id string to a nullable query arg.
func optionalUUID(id string) *uuid.UUID {
	if id == "" {
		return nil
	}
	parsed, err := uuid.Parse(id)
	if err != nil {
		return nil
	}
	return &parsed
}

// optionalText maps "" to SQL NULL for nullable text columns.
func optionalText(value string) pgtype.Text {
	return pgtype.Text{String: value, Valid: value != ""}
}

// textValue reads a nullable text column ("" when NULL).
func textValue(value pgtype.Text) string {
	if !value.Valid {
		return ""
	}
	return value.String
}

// reviewedAtPtr keeps the sqlc nullable timestamptz arg explicit at call sites.
func reviewedAtPtr(value time.Time) *time.Time { return &value }

func toTeam(row teamrepo.TeamTeam) domain.Team {
	return domain.Team{
		ID:           uuidString(row.ID),
		Name:         row.Name,
		Intro:        textValue(row.Intro),
		Announcement: textValue(row.Announcement),
		LeaderID:     uuidString(row.LeaderID),
		Status:       row.Status,
		CreatedAt:    row.CreatedAt,
		UpdatedAt:    row.UpdatedAt,
	}
}

func toMember(row teamrepo.TeamTeamMember) domain.Member {
	return domain.Member{
		TeamID:   uuidString(row.TeamID),
		UserID:   uuidString(row.UserID),
		Role:     row.Role,
		JoinedAt: row.JoinedAt,
	}
}

func toApplication(row teamrepo.TeamTeamApplication) domain.Application {
	return domain.Application{
		ID:                uuidString(row.ID),
		TeamID:            uuidString(row.TeamID),
		UserID:            uuidString(row.UserID),
		Status:            row.Status,
		Reason:            textValue(row.Reason),
		ReviewerID:        uuidPtrString(row.ReviewerID),
		ReviewedAt:        row.ReviewedAt,
		ViewedByApplicant: row.ViewedByApplicant,
		CreatedAt:         row.CreatedAt,
	}
}

// uniqueMessage lets each repository method state the business meaning of its
// unique index (team name vs. one-team-per-user vs. duplicate application).
func uniqueMessage(err error, message string) error {
	if err == nil {
		return nil
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case "23505":
			return domain.AlreadyExists("%s", message)
		case "23503":
			return domain.FailedPrecondition("引用的数据不存在，请刷新后重试。")
		case "23514":
			return domain.Unprocessable("数据不满足约束。")
		}
	}
	return fmt.Errorf("team: %s: %w", message, err)
}
