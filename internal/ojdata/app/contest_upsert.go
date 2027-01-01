package app

// Contest / participation write path (《数据从哪里来》, 《数据长什么样》).
//
// Validation happens before the transaction opens, so a malformed row can never
// leave half a batch behind; the whole batch then commits or rolls back inside
// one platform/tx WithTx call. Duplicate contests in one batch are collapsed by
// (platform, external_contest_id) and duplicate participation rows by
// (platform, external_contest_id, user_id); for either case the last row wins
// (fetchers can see the same page twice, and the later sample is fresher).
//
// Idempotency is structural, not "return nil on replay": the repository uses
// ON CONFLICT on the unique key / primary key, so replaying a batch updates the
// same rows instead of inserting duplicates. Nothing here deletes: old contests
// and old participation rows survive every call (《数据从哪里来》: 只 upsert 不删).

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"jufe-algo/internal/ojcatalog"
	"jufe-algo/internal/ojdata/internal/domain"
	"jufe-algo/internal/ojkit"
	"jufe-algo/internal/platform/problem"

	"jufe-algo/internal/platform/clock"
	"jufe-algo/internal/platform/tx"
)

// ErrContestNotFound is returned when a contest id or platform key is unknown.
var ErrContestNotFound = problem.ErrNotFound("比赛不存在。")

// ContestWriteService upserts contests and participation rows (《数据从哪里来》).
type ContestWriteService struct {
	repo  ContestWriteRepo
	tx    tx.Runner
	clock clock.Clock
}

// ContestWriter is implemented by ContestWriteService.
var _ ContestWriter = (*ContestWriteService)(nil)

// NewContestWriteService builds the contest write use case.
func NewContestWriteService(repo ContestWriteRepo, tx tx.Runner, clock clock.Clock) *ContestWriteService {
	return &ContestWriteService{repo: repo, tx: tx, clock: clock}
}

// UpsertContests writes one batch of contests plus the participation rows that
// reference them (in-batch or already stored). It returns the stored contest ids
// in first-appearance order; a replay returns the same ids and leaves the table
// row count unchanged.
func (s *ContestWriteService) UpsertContests(ctx context.Context, input ContestUpsertInput) (ContestUpsertResult, error) {
	batch, err := normalizeContestBatch(input)
	if err != nil {
		return ContestUpsertResult{}, err
	}
	if len(batch.contests) == 0 && len(batch.participations) == 0 {
		return ContestUpsertResult{}, nil
	}
	result := ContestUpsertResult{IDs: make([]string, 0, len(batch.contests))}
	now := s.clock.Now()
	if err := s.tx.WithTx(ctx, func(txCtx context.Context) error {
		return s.writeContestBatch(txCtx, batch, now, &result)
	}); err != nil {
		return ContestUpsertResult{}, err
	}
	return result, nil
}

// UpsertParticipations replaces the given users' results for one stored contest.
// The contest is resolved first so a missing contest is reported as NOT_FOUND
// instead of a foreign-key error; LeetCode rows with ac_count != 0 are rejected
// with a 422 semantic error (《数据从哪里来》).
func (s *ContestWriteService) UpsertParticipations(ctx context.Context, contestID string, participations []Participation) error {
	contestUUID, err := uuid.Parse(strings.TrimSpace(contestID))
	if err != nil {
		return ErrContestNotFound
	}
	rows, err := normalizeParticipations(participations)
	if err != nil {
		return err
	}
	return s.tx.WithTx(ctx, func(txCtx context.Context) error {
		ref, err := s.repo.ContestRefByID(txCtx, contestUUID.String())
		if err != nil {
			return err
		}
		for _, row := range rows {
			if err := validateContestACCount(ref.Platform, row); err != nil {
				return err
			}
		}
		for _, row := range rows {
			if err := s.repo.UpsertContestParticipation(txCtx, ref.ID, row); err != nil {
				return err
			}
		}
		return nil
	})
}

// writeContestBatch performs the transactional writes of one normalized batch.
func (s *ContestWriteService) writeContestBatch(ctx context.Context, batch contestUpsertBatch, now time.Time, result *ContestUpsertResult) error {
	known := make(map[contestKey]string, len(batch.contests))
	for _, contest := range batch.contests {
		id, err := s.repo.UpsertContest(ctx, contest, now)
		if err != nil {
			return err
		}
		result.IDs = append(result.IDs, id)
		known[contestKeyOf(contest.Platform, contest.ExternalContestID)] = id
	}
	for _, participation := range batch.participations {
		contestID, err := s.resolveContestID(ctx, known, participation.contestKey)
		if err != nil {
			return err
		}
		if err := s.repo.UpsertContestParticipation(ctx, contestID, participation.row); err != nil {
			return err
		}
	}
	return nil
}

// resolveContestID maps a platform key to the stored uuid, caching lookups.
func (s *ContestWriteService) resolveContestID(ctx context.Context, known map[contestKey]string, key contestKey) (string, error) {
	if id, ok := known[key]; ok {
		return id, nil
	}
	ref, err := s.repo.ContestRefByExternal(ctx, key.platform, key.externalID)
	if err != nil {
		return "", err
	}
	known[key] = ref.ID
	return ref.ID, nil
}

// ── normalization / validation ────────────────────────────────────────

type contestKey struct {
	platform   string
	externalID string
}

type participationKey struct {
	contestKey
	userID string
}

type contestEntry struct {
	key contestKey
	raw ContestInput
}

type contestParticipationWrite struct {
	contestKey contestKey
	row        Participation
}

type contestUpsertBatch struct {
	contests       []ContestWrite
	participations []contestParticipationWrite
}

// normalizeContestBatch validates both halves of the batch before any write.
func normalizeContestBatch(input ContestUpsertInput) (contestUpsertBatch, error) {
	contests, err := normalizeContests(input.Contests)
	if err != nil {
		return contestUpsertBatch{}, err
	}
	participations, err := normalizeParticipationRefs(input.Participations)
	if err != nil {
		return contestUpsertBatch{}, err
	}
	return contestUpsertBatch{contests: contests, participations: participations}, nil
}

// normalizeContests normalizes, deduplicates (last wins) and validates contests.
func normalizeContests(input []ContestInput) ([]ContestWrite, error) {
	entries := make([]contestEntry, 0, len(input))
	position := make(map[contestKey]int, len(input))
	for _, raw := range input {
		key, err := newContestKey(raw.Platform, raw.ExternalContestID)
		if err != nil {
			return nil, err
		}
		entry := contestEntry{key: key, raw: raw}
		if index, ok := position[key]; ok {
			entries[index] = entry
			continue
		}
		position[key] = len(entries)
		entries = append(entries, entry)
	}
	contests := make([]ContestWrite, 0, len(entries))
	for _, entry := range entries {
		contest, err := normalizeContest(entry)
		if err != nil {
			return nil, err
		}
		contests = append(contests, contest)
	}
	return contests, nil
}

// normalizeContest validates one deduplicated contest and resolves end_at.
func normalizeContest(entry contestEntry) (ContestWrite, error) {
	raw := entry.raw
	name := strings.TrimSpace(raw.Name)
	if name == "" {
		return ContestWrite{}, invalidContest(entry.key, "名称不能为空。")
	}
	if raw.StartAt.IsZero() {
		return ContestWrite{}, invalidContest(entry.key, "start_at 不能为零值。")
	}
	if raw.DurationSeconds < 0 {
		return ContestWrite{}, invalidContest(entry.key, "duration_seconds 不能为负数。")
	}
	if raw.TotalCount < 0 {
		return ContestWrite{}, invalidContest(entry.key, "total_count 不能为负数。")
	}
	startAt := raw.StartAt.UTC()
	endAt := utcTimePtr(raw.EndAt)
	if raw.DurationSeconds > 0 {
		computed := startAt.Add(time.Duration(raw.DurationSeconds) * time.Second)
		endAt = &computed
	}
	if endAt != nil && endAt.Before(startAt) {
		return ContestWrite{}, invalidContest(entry.key, "end_at 不能早于 start_at。")
	}
	return ContestWrite{Platform: entry.key.platform, ExternalContestID: entry.key.externalID,
		Name: name, URL: strings.TrimSpace(raw.URL), StartAt: startAt, EndAt: endAt,
		TotalCount: raw.TotalCount}, nil
}

// normalizeParticipationRefs deduplicates and validates the in-batch references.
func normalizeParticipationRefs(input []ContestParticipationRef) ([]contestParticipationWrite, error) {
	refs := make([]contestParticipationWrite, 0, len(input))
	position := make(map[participationKey]int, len(input))
	for _, raw := range input {
		key, err := newContestKey(raw.Platform, raw.ExternalContestID)
		if err != nil {
			return nil, err
		}
		row := trimParticipation(raw.Participation)
		full := participationKey{contestKey: key, userID: row.UserID}
		ref := contestParticipationWrite{contestKey: key, row: row}
		if index, ok := position[full]; ok {
			refs[index] = ref
			continue
		}
		position[full] = len(refs)
		refs = append(refs, ref)
	}
	for _, ref := range refs {
		if err := validateParticipationFields(ref.row); err != nil {
			return nil, err
		}
		if err := validateContestACCount(ref.contestKey.platform, ref.row); err != nil {
			return nil, err
		}
	}
	return refs, nil
}

// normalizeParticipations deduplicates (last wins) and validates one contest's rows.
func normalizeParticipations(input []Participation) ([]Participation, error) {
	rows := make([]Participation, 0, len(input))
	position := make(map[string]int, len(input))
	for _, raw := range input {
		row := trimParticipation(raw)
		if index, ok := position[row.UserID]; ok {
			rows[index] = row
			continue
		}
		position[row.UserID] = len(rows)
		rows = append(rows, row)
	}
	for _, row := range rows {
		if err := validateParticipationFields(row); err != nil {
			return nil, err
		}
	}
	return rows, nil
}

// trimParticipation trims the user id before it becomes part of a dedupe key.
func trimParticipation(row Participation) Participation {
	row.UserID = strings.TrimSpace(row.UserID)
	return row
}

// validateParticipationFields rejects malformed/negative participation values.
func validateParticipationFields(row Participation) error {
	if _, err := uuid.Parse(row.UserID); err != nil {
		return problem.ErrInvalid("user_id 必须是合法 UUID。")
	}
	if row.Rank < 0 {
		return problem.ErrInvalid("rank 不能为负数。")
	}
	if row.ACCount < 0 {
		return problem.ErrInvalid("ac_count 不能为负数。")
	}
	if row.TotalCount < 0 {
		return problem.ErrInvalid("total_count 不能为负数。")
	}
	return nil
}

// validateContestACCount enforces the "no per-contest AC" rule of aggregate-only
// platforms (currently LeetCode), derived from the catalogue capability.
func validateContestACCount(platform string, row Participation) error {
	if ojcatalog.IsAggregateOnly(platform) && row.ACCount != 0 {
		return problem.ErrUnprocessable(fmt.Sprintf("%s比赛不公开过题数，ac_count 必须为 0。", ojcatalog.LabelFor(platform)))
	}
	return nil
}

// newContestKey normalizes the platform enum and requires a non-empty external id.
func newContestKey(rawPlatform, rawExternalID string) (contestKey, error) {
	parsed, ok := ojkit.PlatformOf(rawPlatform)
	if !ok {
		return contestKey{}, problem.ErrInvalid(fmt.Sprintf("platform %q 不受支持，必须是 6 个平台之一。", strings.TrimSpace(rawPlatform)))
	}
	externalID := strings.TrimSpace(rawExternalID)
	if externalID == "" {
		return contestKey{}, problem.ErrInvalid("external_contest_id 不能为空。")
	}
	return contestKey{platform: domain.DBPlatform(parsed), externalID: externalID}, nil
}

// contestKeyOf is the key of an already-normalized contest row.
func contestKeyOf(platform, externalID string) contestKey {
	return contestKey{platform: platform, externalID: externalID}
}

// invalidContest names the offending contest in a 400 detail.
func invalidContest(key contestKey, reason string) error {
	return problem.ErrInvalid(fmt.Sprintf("比赛 %s/%s：%s", key.platform, key.externalID, reason))
}

// utcTimePtr converts an optional instant to UTC (stored as timestamptz).
func utcTimePtr(value *time.Time) *time.Time {
	if value == nil {
		return nil
	}
	utc := value.UTC()
	return &utc
}
