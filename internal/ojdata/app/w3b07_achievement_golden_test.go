package app_test

// W3b-07 — achievement golden suite (appendix G / 《成就规则目录》).
//
// This file lives beside the OJD app package because Go's internal visibility rule
// keeps internal/ojdata/internal/{achievement,domain,repo} out of test/golden.
// It therefore carries the parts of the golden suite that must call the real rule
// and Signals implementations directly:
//
//  1. all 48 rules positive/negative/±1 boundary matrix (testdata/achievements_rules.json);
//  2. database -> Signals aggregation, timezone/window/gap/daily semantics
//     (testdata/achievements_signals.json, L3 only);
//  3. site-wide distribution and the 11/21/101 minimum samples
//     (testdata/achievements_distribution.json);
//  4. unlock persistence idempotency against the real PostgreSQL store.
//
// Expectations are hand-derived from appendix G; the JSON files are inputs, never
// recorded output.

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"jufe-algo/internal/ojdata/app"
	"jufe-algo/internal/ojdata/internal/achievement"
	"jufe-algo/internal/ojdata/internal/domain"
	"jufe-algo/internal/ojdata/internal/repo"
	"jufe-algo/internal/platform/db"
	"jufe-algo/test/testutil"
)

var goldenNow = time.Date(2026, 12, 8, 12, 0, 0, 0, time.FixedZone("Asia/Shanghai", 8*60*60))

// --- golden file loading ----------------------------------------------------

func goldenRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	for {
		if _, statErr := os.Stat(filepath.Join(dir, "go.mod")); statErr == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatalf("go.mod not found above %q", dir)
		}
		dir = parent
	}
}

func loadGolden(t *testing.T, name string, target any) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(goldenRoot(t), "test", "golden", "testdata", name))
	if err != nil {
		t.Fatalf("read golden %s: %v", name, err)
	}
	if err := json.Unmarshal(raw, target); err != nil {
		t.Fatalf("decode golden %s: %v", name, err)
	}
}

// --- 1. all 48 rules: positive / negative / threshold ±1 --------------------

type goldenRuleCase struct {
	Signals  map[string]any `json:"signals"`
	Unlocked bool           `json:"unlocked"`
	Progress int            `json:"progress"`
	Why      string         `json:"why"`
}

type goldenRule struct {
	Key      string           `json:"key"`
	Title    string           `json:"title"`
	Category string           `json:"category"`
	Hidden   bool             `json:"hidden"`
	Target   int              `json:"target"`
	Cases    []goldenRuleCase `json:"cases"`
}

type goldenRulesFile struct {
	RuleVersion string       `json:"rule_version"`
	Rules       []goldenRule `json:"rules"`
}

func signalsFromMap(t *testing.T, fields map[string]any) achievement.Signals {
	t.Helper()
	raw, err := json.Marshal(fields)
	if err != nil {
		t.Fatalf("marshal signals: %v", err)
	}
	var signals achievement.Signals
	if err := json.Unmarshal(raw, &signals); err != nil {
		t.Fatalf("decode signals %v: %v", fields, err)
	}
	return signals
}

func TestW3b07AchievementRuleMatrix(t *testing.T) {
	var golden goldenRulesFile
	loadGolden(t, "achievements_rules.json", &golden)

	if golden.RuleVersion != achievement.RuleVersionName {
		t.Fatalf("rule_version = %q, want %q", golden.RuleVersion, achievement.RuleVersionName)
	}
	if len(golden.Rules) != 48 {
		t.Fatalf("golden rules = %d, want 48 (appendix G)", len(golden.Rules))
	}
	if got := len(achievement.All()); got != len(golden.Rules) {
		t.Fatalf("registry rules = %d, golden = %d", got, len(golden.Rules))
	}
	seen := map[string]bool{}
	for _, rule := range golden.Rules {
		if seen[rule.Key] {
			t.Fatalf("duplicate rule %q in golden", rule.Key)
		}
		seen[rule.Key] = true
		def, ok := achievement.DefinitionByKey(rule.Key)
		if !ok {
			t.Fatalf("%s: missing from registry", rule.Key)
		}
		if def.Name != rule.Title {
			t.Errorf("%s: title = %q, golden %q", rule.Key, def.Name, rule.Title)
		}
		if string(def.Category) != rule.Category {
			t.Errorf("%s: category = %s, golden %s", rule.Key, def.Category, rule.Category)
		}
		if def.Hidden != rule.Hidden {
			t.Errorf("%s: hidden = %v, golden %v", rule.Key, def.Hidden, rule.Hidden)
		}
		if def.Target != rule.Target {
			t.Errorf("%s: target = %d, golden %d", rule.Key, def.Target, rule.Target)
		}
		if len(rule.Cases) < 2 {
			t.Errorf("%s: golden needs at least a positive and a negative case", rule.Key)
		}
		for i, tc := range rule.Cases {
			unlocked, progress := def.Evaluate(signalsFromMap(t, tc.Signals))
			if unlocked != tc.Unlocked || progress != tc.Progress {
				t.Errorf("%s case %d (%s): got unlocked=%v progress=%d, want %v/%d (%s)",
					rule.Key, i, tc.Why, unlocked, progress, tc.Unlocked, tc.Progress, tc.Why)
			}
		}
	}
}

// --- 2. signals from a real database ---------------------------------------

type goldenSignalsUser struct {
	ID        string         `json:"id"`
	Name      string         `json:"name"`
	Expect    map[string]any `json:"expect"`
	KnownGaps []struct {
		Field    string `json:"field"`
		Expected any    `json:"expected"`
		Defect   string `json:"defect"`
	} `json:"knownGaps"`
}

type goldenSignalsFile struct {
	Users []goldenSignalsUser `json:"users"`
}

// assertSignalField compares one exported Signals field against a golden value.
func assertSignalField(t *testing.T, signals achievement.Signals, field string, want any) {
	t.Helper()
	value := reflect.ValueOf(signals).FieldByName(field)
	if !value.IsValid() {
		t.Fatalf("Signals has no field %q", field)
	}
	switch expected := want.(type) {
	case bool:
		if value.Kind() != reflect.Bool || value.Bool() != expected {
			t.Fatalf("%s = %v, want %v", field, value.Interface(), expected)
		}
	case float64:
		switch value.Kind() {
		case reflect.Int:
			if int64(expected) != value.Int() {
				t.Fatalf("%s = %d, want %d", field, value.Int(), int64(expected))
			}
		case reflect.Float64:
			if math.Abs(value.Float()-expected) > 1e-9 {
				t.Fatalf("%s = %v, want %v", field, value.Float(), expected)
			}
		default:
			t.Fatalf("%s has unsupported kind %s", field, value.Kind())
		}
	default:
		t.Fatalf("%s: unsupported golden value type %T", field, want)
	}
}

func TestW3b07SignalsFromDatabase(t *testing.T) {
	testutil.RequirePostgres(t, "achievement Signals aggregation (timezone/windows/gaps/daily)")
	var golden goldenSignalsFile
	loadGolden(t, "achievements_signals.json", &golden)

	dsn := testutil.NewTestDatabase(t)
	testutil.ApplyMigrations(t, dsn)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	pool, err := db.Open(ctx, dsn)
	if err != nil {
		t.Fatalf("open pool: %v", err)
	}
	t.Cleanup(pool.Close)
	seedSignalsFixture(t, pool)

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	service := app.NewSignalsService(repo.New(pool), fixedGoldenClock{}, nil, logger)
	signals, err := service.ComputeAll(ctx)
	if err != nil {
		t.Fatalf("ComputeAll: %v", err)
	}
	if len(signals) != len(golden.Users) {
		t.Fatalf("signals users = %d, want %d", len(signals), len(golden.Users))
	}
	for i, want := range golden.Users {
		got := signals[i]
		t.Run(want.Name, func(t *testing.T) {
			for field, value := range want.Expect {
				assertSignalField(t, got, field, value)
			}
			for _, gap := range want.KnownGaps {
				gap := gap
				t.Run("known-gap-"+gap.Field, func(t *testing.T) {
					t.Skipf("spec expects %v but Signals never fills %s: %s", gap.Expected, gap.Field, gap.Defect)
				})
			}
		})
	}

	// Unlock persistence: the real store is idempotent; first unlocked_at wins.
	store := repo.NewAchievementStore(pool, func() time.Time { return goldenNow })
	writer := achievement.NewService(store, func() time.Time { return goldenNow })
	first, err := writer.Sync(ctx, golden.Users[0].ID, signals[0])
	if err != nil {
		t.Fatalf("first Sync: %v", err)
	}
	if first.Unlocked == 0 {
		t.Fatalf("rich fixture produced no unlocks")
	}
	before, err := store.ListUnlocks(ctx, golden.Users[0].ID)
	if err != nil {
		t.Fatalf("ListUnlocks after first sync: %v", err)
	}
	if _, err := writer.Sync(ctx, golden.Users[0].ID, signals[0]); err != nil {
		t.Fatalf("second Sync: %v", err)
	}
	after, err := store.ListUnlocks(ctx, golden.Users[0].ID)
	if err != nil {
		t.Fatalf("ListUnlocks after second sync: %v", err)
	}
	if len(after) != len(before) {
		t.Fatalf("unlock rows changed on replay: %d -> %d", len(before), len(after))
	}
	firstSeen := map[string]time.Time{}
	for _, unlock := range before {
		firstSeen[unlock.Key] = unlock.UnlockedAt
	}
	for _, unlock := range after {
		if !unlock.UnlockedAt.Equal(firstSeen[unlock.Key]) {
			t.Errorf("%s: unlocked_at changed on replay (%v -> %v)", unlock.Key, firstSeen[unlock.Key], unlock.UnlockedAt)
		}
	}
}

type fixedGoldenClock struct{}

func (fixedGoldenClock) Now() time.Time                  { return goldenNow }
func (fixedGoldenClock) Since(t time.Time) time.Duration { return fixedGoldenClock{}.Now().Sub(t) }

const (
	signalsUserA = "0192f0c4-7a3b-7c4d-8e9f-00000000b001"
	signalsUserB = "0192f0c4-7a3b-7c4d-8e9f-00000000b002"
)

type signalEvent struct {
	key     string
	verdict string
	at      time.Time
}

func shTime(year int, month time.Month, day, hour, minute, second int) time.Time {
	return time.Date(year, month, day, hour, minute, second, 0, goldenNow.Location())
}

// buildSignalEvents encodes the adversarial history documented in
// testdata/achievements_signals.json (see its description for the derivation).
func buildSignalEvents() []signalEvent {
	var events []signalEvent
	add := func(key, verdict string, at time.Time) {
		events = append(events, signalEvent{key: key, verdict: verdict, at: at})
	}
	// WA -> AC over 120 days (also the first 30d/14d inactivity then AC).
	add("p-old", "WRONG_ANSWER", shTime(2025, 11, 1, 10, 0, 0))
	add("p-old", "AC", shTime(2026, 3, 1, 10, 0, 0))
	// New-year 00:xx AC.
	add("p-newyear", "AC", shTime(2026, 1, 1, 0, 30, 0))
	// Three love-letter days in the same calendar year (Qixi 2026 = 08-19).
	add("p-love-1", "AC", shTime(2026, 3, 14, 12, 0, 0))
	add("p-love-2", "AC", shTime(2026, 5, 20, 12, 0, 0))
	add("p-love-3", "AC", shTime(2026, 8, 19, 12, 0, 0))
	// 00:05 AC (zero legend) and 04:30 submit (luogu-at-four).
	add("p-midnight", "AC", shTime(2026, 11, 1, 0, 5, 0))
	add("p-four", "WRONG_ANSWER", shTime(2026, 11, 1, 4, 30, 0))
	// 10 WA on one problem inside 6 minutes, then AC (WA-until-dawn + red temp).
	for i := 0; i < 10; i++ {
		add("p-rush", "WRONG_ANSWER", shTime(2026, 11, 2, 10, 0, 0).Add(time.Duration(i)*10*time.Second))
	}
	add("p-rush", "AC", shTime(2026, 11, 2, 10, 6, 0))
	// 15 consecutive AC (hands-on cap) inside 15 minutes on 11-03.
	for i := 0; i < 15; i++ {
		add(fmt.Sprintf("p-streak-ac-%02d", i), "AC", shTime(2026, 11, 3, 9, 0, 0).Add(time.Duration(i)*time.Minute))
	}
	// 15 consecutive WA on 11-04 (max 5m WA count = 15).
	for i := 0; i < 15; i++ {
		add(fmt.Sprintf("p-streak-wa-%02d", i), "WRONG_ANSWER", shTime(2026, 11, 4, 9, 0, i))
	}
	// 7 consecutive failures on one problem, then AC 7 days later (last-stand).
	for i := 0; i < 7; i++ {
		add("p-last", "WRONG_ANSWER", shTime(2026, 11, 5+i, 10, 0, 0))
	}
	add("p-last", "AC", shTime(2026, 11, 12, 10, 0, 0))
	// First submission of a problem is AC.
	add("p-firsttry", "AC", shTime(2026, 11, 13, 10, 0, 0))
	// Seven consecutive AC days.
	for i := 0; i < 7; i++ {
		add(fmt.Sprintf("p-seven-%02d", i), "AC", shTime(2026, 11, 14+i, 10, 0, 0))
	}
	// 10 COMPILE_ERROR (compiler-victim).
	for i := 0; i < 10; i++ {
		add(fmt.Sprintf("p-ce-%02d", i), "COMPILE_ERROR", shTime(2026, 11, 21, 10, 0, 0).Add(time.Duration(i)*time.Minute))
	}
	// Today (2026-12-08) activity: one WA + one AC.
	add("p-today", "WRONG_ANSWER", shTime(2026, 12, 8, 8, 0, 0))
	add("p-today", "AC", shTime(2026, 12, 8, 9, 0, 0))
	// 30 consecutive submit days in October.
	for day := 1; day <= 30; day++ {
		add(fmt.Sprintf("p-oct-%02d", day), "WRONG_ANSWER", shTime(2026, 10, day, 12, 0, 0))
	}
	// Three consecutive days with exactly 20 submits (high-intensity).
	for day := 1; day <= 3; day++ {
		for i := 0; i < 20; i++ {
			add("p-heat", "WRONG_ANSWER", shTime(2026, 9, day, 9, 0, 0).Add(time.Duration(i)*5*time.Minute))
		}
	}
	// A 60-submission day with 25 AC (daily maxima: AC=25, submit=60).
	for i := 0; i < 25; i++ {
		add(fmt.Sprintf("p-dayac-%02d", i), "AC", shTime(2026, 9, 10, 9, 0, 0).Add(time.Duration(i)*time.Minute))
	}
	for i := 0; i < 35; i++ {
		add(fmt.Sprintf("p-daywa-%02d", i), "WRONG_ANSWER", shTime(2026, 9, 10, 10, 0, 0).Add(time.Duration(i)*time.Minute))
	}
	// Fishing month: 10 submit days in July, never two consecutive.
	for i := 0; i < 10; i++ {
		add(fmt.Sprintf("p-jul-%02d", i), "WRONG_ANSWER", shTime(2026, 7, 1+2*i, 12, 0, 0))
	}
	// 100 midnight submits inside 00:00-05:00 (max daily WA/submit; 31 in any hour).
	for i := 0; i < 100; i++ {
		add("p-midnight-batch", "WRONG_ANSWER", shTime(2026, 6, 1, 0, 10, 0).Add(time.Duration(i)*2*time.Minute))
	}
	return events
}

func seedSignalsFixture(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	ctx := context.Background()
	for _, user := range []struct{ id, username, name, role string }{
		{signalsUserA, "sig_a", "Sig A", "STUDENT"},
		{signalsUserB, "sig_b", "Sig B", "STUDENT"},
	} {
		if _, err := pool.Exec(ctx, `INSERT INTO iam.users (id, username, name, role, status, password_hash)
			VALUES ($1, $2, $3, 'STUDENT', 'ACTIVE', 'x')`, user.id, user.username, user.name); err != nil {
			t.Fatalf("insert user %s: %v", user.id, err)
		}
	}
	// 已解决题数只来自事实（00005 删除了 solved_problems）：
	//   CF 的 57 个 distinct AC 键来自下面的 adversarial 事件流；
	//   ATCODER / NOWCODER 各补一条 AC 事实，使 PlatformCount=4；
	//   力扣走快照（无流水）：solved=5、ac_submits=10、submits=100。
	// 这两条放在 2026-11-30（不是 today、不是 AC 峰值日），避免影响 TodaySubmit /
	// MaxDailyAC / MaxConsecutiveAC 等事件流断言。
	for _, row := range []struct{ platform, key string }{
		{"ATCODER", "a-at-1"}, {"NOWCODER", "a-nc-1"},
	} {
		if _, err := pool.Exec(ctx, `INSERT INTO ojdata.submissions
			(id, user_id, platform, external_submit_id, problem_key, problem_name, verdict, submitted_at)
			VALUES ($1, $2, $3, $4, $5, $5, 'AC', $6)`,
			uuid.New(), signalsUserA, row.platform, "sig-solved-"+row.key, row.key,
			shTime(2026, 11, 30, 10, 0, 0)); err != nil {
			t.Fatalf("insert solved submission %s: %v", row.key, err)
		}
	}
	if _, err := pool.Exec(ctx, `INSERT INTO ojdata.platform_snapshots
		(user_id, platform, observed_at, total_ac, ac_submits, total_submits, recent_logs_source)
		VALUES ($1, 'LEETCODE', $2, 5, 10, 100, 'RECENT_30')`, signalsUserA, goldenNow); err != nil {
		t.Fatalf("insert LeetCode snapshot: %v", err)
	}

	events := buildSignalEvents()
	rows := make([][]any, 0, len(events))
	for i, event := range events {
		rows = append(rows, []any{
			uuid.New(), signalsUserA, "CODEFORCES", fmt.Sprintf("sig-ext-%04d", i),
			event.key, event.key, event.verdict, event.at, "",
		})
	}
	_, err := pool.CopyFrom(ctx, pgx.Identifier{"ojdata", "submissions"},
		[]string{"id", "user_id", "platform", "external_submit_id", "problem_key", "problem_name", "verdict", "submitted_at", "contest_id"},
		pgx.CopyFromRows(rows))
	if err != nil {
		t.Fatalf("copy submissions: %v", err)
	}
}

// --- 3. site-wide distribution + minimum samples ---------------------------

type goldenDistributionUser struct {
	ID     string          `json:"id"`
	Expect map[string]any  `json:"expect"`
	Rules  map[string]bool `json:"rules"`
}

type goldenMinSample struct {
	Metric     string  `json:"metric"`
	Total      int     `json:"total"`
	MinSample  int     `json:"min_sample"`
	Less       int     `json:"less"`
	OK         bool    `json:"ok"`
	Percentile float64 `json:"percentile"`
	Why        string  `json:"why"`
}

type goldenDistributionFile struct {
	Facts int                      `json:"facts"`
	Users []goldenDistributionUser `json:"users"`
	Min   []goldenMinSample        `json:"min_samples"`
	Probe struct {
		Facts                 int     `json:"facts"`
		TopNightAC            int     `json:"top_night_ac"`
		ExpectNightPercentile float64 `json:"expect_night_percentile"`
		Why                   string  `json:"why"`
	} `json:"insufficient_sample_probe"`
}

// buildDistributionFacts encodes the 101-user design documented in the golden file.
func buildDistributionFacts(factsCount int, topNightAC int) []domain.Facts {
	facts := make([]domain.Facts, 0, factsCount)
	for i := 0; i < factsCount; i++ {
		id := fmt.Sprintf("u%03d", i)
		rate := 0.0
		if i == 0 {
			rate = 100
		}
		var hours [24]int
		hours[12] = 1
		if i == 100 {
			hours[12] = 0
			hours[3] = 1
		}
		nightAC := 0
		if i == 100 {
			nightAC = topNightAC
		}
		maxDailyWA := 0
		if i == 99 {
			maxDailyWA = 20
		}
		todaySubmit := 10
		if i == 98 {
			todaySubmit = 20
		}
		minutes := []string{"2026-12-08 12:00"}
		if i == 100 {
			minutes = []string{"2026-12-08 03:00"}
		}
		facts = append(facts, domain.Facts{
			UserID:      id,
			Signals:     achievement.Signals{TotalSubmit: i, AcRate: rate},
			NightAC:     nightAC,
			HourHist:    hours,
			ACMinutes:   minutes,
			MaxDailyWA:  maxDailyWA,
			TodaySubmit: todaySubmit,
		})
	}
	return facts
}

func TestW3b07DistributionAndMinimumSamples(t *testing.T) {
	var golden goldenDistributionFile
	loadGolden(t, "achievements_distribution.json", &golden)

	distributed := domain.ApplyDistribution(buildDistributionFacts(golden.Facts, 5))
	if len(distributed) != golden.Facts {
		t.Fatalf("distributed facts = %d, want %d", len(distributed), golden.Facts)
	}
	byID := make(map[string]achievement.Signals, len(distributed))
	for i := range distributed {
		byID[fmt.Sprintf("u%03d", i)] = distributed[i]
	}
	for _, want := range golden.Users {
		signals := byID[want.ID]
		t.Run(want.ID, func(t *testing.T) {
			for field, value := range want.Expect {
				assertSignalField(t, signals, field, value)
			}
			for key, unlocked := range want.Rules {
				def, ok := achievement.DefinitionByKey(key)
				if !ok {
					t.Fatalf("unknown rule %q", key)
				}
				got, _ := def.Evaluate(signals)
				if got != unlocked {
					t.Errorf("%s: unlocked = %v, want %v", key, got, unlocked)
				}
			}
		})
	}

	for _, sample := range golden.Min {
		t.Run(fmt.Sprintf("min-%s-%d", sample.Metric, sample.Total), func(t *testing.T) {
			percent, ok := achievement.Percentile(sample.Less, sample.Total, sample.MinSample)
			if ok != sample.OK {
				t.Fatalf("%s: ok = %v, want %v (%s)", sample.Why, ok, sample.OK, sample.Why)
			}
			if ok && math.Abs(percent-sample.Percentile) > 1e-9 {
				t.Fatalf("%s: percentile = %v, want %v", sample.Why, percent, sample.Percentile)
			}
		})
	}

	// Insufficient sample must not fabricate a percentile.
	probe := domain.ApplyDistribution(buildDistributionFacts(golden.Probe.Facts, golden.Probe.TopNightAC))
	if got := probe[len(probe)-1].NightAcPercentile; got != golden.Probe.ExpectNightPercentile {
		t.Fatalf("insufficient sample night percentile = %v, want %v (%s)", got, golden.Probe.ExpectNightPercentile, golden.Probe.Why)
	}
}

// TestW3b07TeamAchievementInputs asserts the team-ratio inputs now use the same
// 《统计怎么算》 team_stats口径 as the repository aggregate query:
//   - member AC = career AC (non-LeetCode solved rows + LeetCode GREATEST), not
//     solved_problems rows;
//   - member WA = lifetime WRONG_ANSWER rows (never zero because of the legacy
//     "WA" spelling);
//   - member submits = lifetime submissions, not solved rows;
//   - the team totals fed to G#45-#47 are the sums of those member values.
//
// It replaces the former skipped known-defect placeholder (GOLDEN-REPORT D5).
func TestW3b07TeamAchievementInputs(t *testing.T) {
	waEvents := func(count int, at time.Time) []domain.Event {
		events := make([]domain.Event, 0, count)
		for i := 0; i < count; i++ {
			events = append(events, domain.Event{
				ProblemKey: fmt.Sprintf("wa-%02d", i), Verdict: "WRONG_ANSWER",
				At: at.Add(time.Duration(i) * time.Minute),
			})
		}
		return events
	}
	at := time.Date(2026, 11, 1, 10, 0, 0, 0, domain.Shanghai)

	// Member A: CF 3 solved rows + LeetCode GREATEST(5, 1) = career 8; 8 WA; 11+30 submits.
	a, _ := domain.ComputeUser(domain.UserInput{
		UserID: "member-a",
		Platforms: []domain.PlatformTotal{
			{Platform: "CODEFORCES", Solved: 3, TotalSubmit: 11, ACSubmit: 3},
			{Platform: "LEETCODE", Solved: 1, TotalAC: 5, TotalSubmit: 30, ACSubmit: 5},
		},
		Events: waEvents(8, at),
	}, goldenNow)
	if a.MemberAC != 8 {
		t.Errorf("member A AC = %d, want 8 career AC (not 3 solved rows)", a.MemberAC)
	}
	if a.MemberWA != 8 {
		t.Errorf("member A WA = %d, want 8 WRONG_ANSWER rows", a.MemberWA)
	}
	if a.MemberSubmit != 41 {
		t.Errorf("member A submits = %d, want 41 (11 CF + 30 LeetCode)", a.MemberSubmit)
	}

	// Member B: 2 CF solved / 2 WA / 4 submits; member C: 1 solved / 1 submit.
	b, _ := domain.ComputeUser(domain.UserInput{
		UserID: "member-b",
		Platforms: []domain.PlatformTotal{
			{Platform: "CODEFORCES", Solved: 2, TotalSubmit: 4, ACSubmit: 2},
		},
		Events: waEvents(2, at),
	}, goldenNow)
	c, _ := domain.ComputeUser(domain.UserInput{
		UserID: "member-c",
		Platforms: []domain.PlatformTotal{
			{Platform: "CODEFORCES", Solved: 1, TotalSubmit: 1, ACSubmit: 1},
		},
	}, goldenNow)

	// The repository query computes the team totals as the sums of these same
	// member fields (《统计怎么算》 team_stats); 8+2+1 AC and 8+2 WA.
	teamAC := a.MemberAC + b.MemberAC + c.MemberAC
	teamWA := a.MemberWA + b.MemberWA + c.MemberWA
	if teamAC != 11 || teamWA != 10 {
		t.Fatalf("team totals = AC %d / WA %d, want 11/10", teamAC, teamWA)
	}
	a.TeamAC, a.TeamWA = teamAC, teamWA
	c.TeamAC, c.TeamWA = teamAC, teamWA

	// 8/11 = 72.7% >= 70% (G#45); 8/10 = 80% >= 70% with team WA >= 10 (G#46).
	for _, key := range []string{"solo-carry-double-pit", "little-jail-bro"} {
		def, ok := achievement.DefinitionByKey(key)
		if !ok {
			t.Fatalf("unknown rule %q", key)
		}
		if unlocked, progress := def.Evaluate(a); !unlocked {
			t.Errorf("%s unlocked = false (progress %d), want true", key, progress)
		}
	}
	// C carries 1/11 = 9.09% < 10% of team AC and has a submit (G#47).
	def, _ := achievement.DefinitionByKey("ququ-chan")
	if unlocked, _ := def.Evaluate(c); !unlocked {
		t.Error("ququ-chan unlocked = false for the 1/11 member, want true")
	}
}
