package app

// Operation-log query use case (08 §2.17 #1, private.yaml#getOperationLogs).

import (
	"context"
	"fmt"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"jufe-algo/internal/platform/problem"
)

const (
	// OperationLogDefaultLimit is the contract default page size.
	OperationLogDefaultLimit = 20
	// OperationLogMaxLimit is the contract maximum page size.
	OperationLogMaxLimit = 100
)

// OperationLogCursor is the exclusive (created_at, id) continuation key.
type OperationLogCursor struct {
	CreatedAt time.Time
	ID        uuid.UUID
}

// OperationLogPage is one page plus the cursor for the next page (nil = last).
type OperationLogPage struct {
	Items []OperationLog
	Next  *OperationLogCursor
}

// OperationLogQuery is the validated list request.
type OperationLogQuery struct {
	ActorID         *uuid.UUID
	Action          string
	TargetType      string
	TargetID        string
	From            *time.Time
	To              *time.Time
	BeforeCreatedAt *time.Time
	BeforeID        *uuid.UUID
	Limit           int
}

// OperationLogService owns the audit read model.
type OperationLogService struct {
	repo OperationLogRepo
}

// NewOperationLogService wires the use case.
func NewOperationLogService(repo OperationLogRepo) *OperationLogService {
	if repo == nil {
		panic("adm: OperationLogRepo is required")
	}
	return &OperationLogService{repo: repo}
}

// List returns one bounded page ordered by created_at DESC, id DESC.
func (s *OperationLogService) List(ctx context.Context, query OperationLogQuery) (OperationLogPage, error) {
	limit, err := resolveOperationLogLimit(query.Limit)
	if err != nil {
		return OperationLogPage{}, err
	}
	if err := validateOperationLogFilters(query); err != nil {
		return OperationLogPage{}, err
	}
	if query.From != nil && query.To != nil && !query.From.Before(*query.To) {
		return OperationLogPage{}, problem.ErrInvalid("参数 from 必须早于 to。")
	}
	rows, err := s.repo.ListOperationLogs(ctx, OperationLogFilter{
		ActorID: query.ActorID, Action: query.Action, TargetType: query.TargetType,
		TargetID: query.TargetID, From: query.From, To: query.To,
		BeforeCreatedAt: query.BeforeCreatedAt, BeforeID: query.BeforeID,
		PageSize: int32(limit + 1), // one extra row tells us whether a next page exists
	})
	if err != nil {
		return OperationLogPage{}, fmt.Errorf("list operation logs: %w", err)
	}
	page := OperationLogPage{Items: rows}
	if len(rows) > limit {
		page.Items = rows[:limit]
		last := page.Items[len(page.Items)-1]
		page.Next = &OperationLogCursor{CreatedAt: last.CreatedAt, ID: last.ID}
	}
	if page.Items == nil {
		page.Items = []OperationLog{}
	}
	return page, nil
}

// filter maxLength values from private.yaml#getOperationLogs.
const (
	maxActionLength     = 128
	maxTargetTypeLength = 64
	maxTargetIDLength   = 128
)

// validateOperationLogFilters enforces the contract maxLength (400, no truncation).
func validateOperationLogFilters(query OperationLogQuery) error {
	if utf8.RuneCountInString(query.Action) > maxActionLength {
		return problem.ErrInvalid("参数 action 长度不能超过 128。")
	}
	if utf8.RuneCountInString(query.TargetType) > maxTargetTypeLength {
		return problem.ErrInvalid("参数 target_type 长度不能超过 64。")
	}
	if utf8.RuneCountInString(query.TargetID) > maxTargetIDLength {
		return problem.ErrInvalid("参数 target_id 长度不能超过 128。")
	}
	return nil
}

// resolveOperationLogLimit applies the contract bounds (default 20, 1..100).
// No silent clamping: an out-of-range limit is a 400 (Zalando 160).
func resolveOperationLogLimit(limit int) (int, error) {
	if limit == 0 {
		return OperationLogDefaultLimit, nil
	}
	if limit < 1 || limit > OperationLogMaxLimit {
		return 0, problem.ErrInvalid(fmt.Sprintf("参数 limit 必须在 1..%d 之间。", OperationLogMaxLimit))
	}
	return limit, nil
}
