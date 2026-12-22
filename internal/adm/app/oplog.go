package app

// Operation-log query use case (《部署与运维》 #1, private.yaml#getOperationLogs).

import (
	"context"
	"fmt"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	iamapp "jufe-algo/internal/iam/app"
	"jufe-algo/internal/platform/problem"
)

const (
	// OperationLogDefaultLimit is the contract default page size.
	OperationLogDefaultLimit = 20
	// OperationLogMaxLimit is the contract maximum page size.
	OperationLogMaxLimit = 100
	// maxOperationLogActorCandidates bounds how many users one actor keyword may
	// resolve to; a broader keyword is rejected instead of silently hiding rows.
	maxOperationLogActorCandidates = 200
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
	ActorKeyword    string // name/username keyword; normalized by the service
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
	repo  OperationLogRepo
	users UserReader
}

// NewOperationLogService wires the use case.
// users resolves actor name/username candidates and target_type=user display
// names; nil disables enrichment (keyword filtering then returns 503).
func NewOperationLogService(repo OperationLogRepo, users UserReader) *OperationLogService {
	if repo == nil {
		panic("adm: OperationLogRepo is required")
	}
	return &OperationLogService{repo: repo, users: users}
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
	actorKeyword, err := iamapp.NormalizeUserQuery(query.ActorKeyword)
	if err != nil {
		return OperationLogPage{}, err
	}
	actorIDs, err := s.resolveActorCandidates(ctx, actorKeyword)
	if err != nil {
		return OperationLogPage{}, err
	}
	if actorKeyword != "" && len(actorIDs) == 0 {
		return OperationLogPage{Items: []OperationLog{}}, nil
	}
	rows, err := s.repo.ListOperationLogs(ctx, OperationLogFilter{
		ActorID: query.ActorID, ActorIDs: actorIDs, Action: query.Action, TargetType: query.TargetType,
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
	if err := s.enrichTargetNames(ctx, page.Items); err != nil {
		return OperationLogPage{}, err
	}
	return page, nil
}

// resolveActorCandidates turns a name/username keyword into actor ids through
// IAM's shared read port. Empty keyword means no keyword filter (nil slice);
// a keyword that matches nobody yields an empty non-nil slice.
func (s *OperationLogService) resolveActorCandidates(ctx context.Context, keyword string) ([]uuid.UUID, error) {
	if keyword == "" {
		return nil, nil
	}
	if s.users == nil {
		return nil, problem.ErrUnavailable("用户读取端口未接线。")
	}
	summaries, err := s.users.SearchUsers(ctx, keyword, maxOperationLogActorCandidates+1)
	if err != nil {
		return nil, fmt.Errorf("resolve operation log actor filter: %w", err)
	}
	if len(summaries) > maxOperationLogActorCandidates {
		return nil, problem.ErrInvalid("匹配到的用户过多，请输入更完整的姓名或用户名。")
	}
	ids := make([]uuid.UUID, 0, len(summaries))
	for _, summary := range summaries {
		if id, parseErr := uuid.Parse(summary.ID); parseErr == nil {
			ids = append(ids, id)
		}
	}
	return ids, nil
}

// enrichTargetNames fills TargetName for target_type=user rows in one batched
// IAM read. Non-user targets and unknown/deleted users keep nil.
func (s *OperationLogService) enrichTargetNames(ctx context.Context, rows []OperationLog) error {
	if s.users == nil || len(rows) == 0 {
		return nil
	}
	seen := map[string]struct{}{}
	ids := make([]string, 0, len(rows))
	for _, row := range rows {
		if row.TargetType == nil || *row.TargetType != "user" || row.TargetID == nil || *row.TargetID == "" {
			continue
		}
		if _, ok := seen[*row.TargetID]; ok {
			continue
		}
		seen[*row.TargetID] = struct{}{}
		ids = append(ids, *row.TargetID)
	}
	if len(ids) == 0 {
		return nil
	}
	summaries, err := s.users.GetUsersByIDs(ctx, ids)
	if err != nil {
		return fmt.Errorf("resolve operation log target names: %w", err)
	}
	byID := make(map[string]UserSummary, len(summaries))
	for _, summary := range summaries {
		byID[summary.ID] = summary
	}
	for i := range rows {
		rows[i].TargetName = nil
		if rows[i].TargetType == nil || *rows[i].TargetType != "user" || rows[i].TargetID == nil {
			continue
		}
		summary, ok := byID[*rows[i].TargetID]
		if !ok {
			continue
		}
		name := summary.Name
		if name == "" {
			name = summary.Username
		}
		if name != "" {
			rows[i].TargetName = &name
		}
	}
	return nil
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
		return 0, problem.ErrInvalid(fmt.Sprintf("每页数量需在 1 到 %d 之间。", OperationLogMaxLimit))
	}
	return limit, nil
}
