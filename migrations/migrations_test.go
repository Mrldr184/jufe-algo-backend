package migrations

// A2：v1 基线迁移清单测试（不连数据库，纯文本断言，CI 默认可跑）。
//
// 口径来源：
//   - docs/调研-2026-12-05/15-全库数据设计-v1.md（schema 唯一真相源）
//   - docs/调研-2026-12-05/18-v1基线落地决策记录.md（D1~D14 + §3 36 表清单 + §4 逐表 DDL）
//   - Lead 2026-12-05 裁决：goose 版本表含 version=0 哨兵；CHECK/FK/UNIQUE/索引全部显式命名；
//     task_items 的 problem 平台白名单保持 5 平台（LeetCode 只能 count/manual）。
//
// 覆盖：
//   1. 迁移文件列表恰好只有 0001_v1_baseline.sql（版本 1，无旧增量残留）；
//   2. 36 张目标表逐个断言「建表顺序 + 完整列集合」；旧表/旧列/旧索引一律不得出现；
//   3. 全部命名索引/唯一约束/外键/CHECK 断言 + 「所有约束显式命名」的结构性校验；
//   4. 两个学号生成列与 10 位正则、6 平台/5 平台枚举口径；
//   5. Up 段无破坏性 DROP、无 DML；Down 段严格按建表反序 36 条 DROP；
//   6. goose 注解状态机、DO 美元块包裹、StatementEnd 后必须普通行（复用旧扫描器语义）。

import (
	"fmt"
	"io/fs"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/pressly/goose/v3"
)

// baselineFile 是 v1 基线的唯一迁移文件名。
const baselineFile = "0001_v1_baseline.sql"

// expectedTables 是 v1 基线 36 张业务表（18 §3），顺序即 Up 段建表顺序（满足域内 FK 依赖）。
var expectedTables = []string{
	"classes", "users", "plugin_authorizations", "operation_logs", "system_configs",
	"roster_batches", "roster_entries",
	"platforms", "spider_sync_statuses", "spider_refresh_jobs",
	"client_sync_audits", "client_sync_page_receipts",
	"contests", "contest_participations", "contest_calendar",
	"submit_logs", "user_solved_problems", "user_platform_stats", "user_platform_daily_stats",
	"teams", "team_members", "team_applications",
	"tasks", "task_items", "task_targets", "task_item_checks", "task_snapshots",
	"culture_assets", "culture_articles", "culture_likes", "culture_favorites", "culture_honors",
	"bulletins", "direct_message_threads", "direct_messages", "feature_snapshots",
}

// expectedTableColumns 是每张表的完整列集合（顺序即 DDL 中的列顺序）。
// 改造表按 18 §4；保留表照旧 0001~0011 实际结构（D2），但约束名统一显式化。
var expectedTableColumns = map[string][]string{
	"classes":                   {"id", "type", "name", "college", "major", "status", "created_at", "updated_at"},
	"users":                     {"id", "created_at", "updated_at", "deleted_at", "username", "password", "avatar", "name", "email", "role_id", "email_enabled", "token_version", "status", "student_id", "student_id_7", "class_id", "elective_class_id", "is_test"},
	"plugin_authorizations":     {"id", "user_id", "provider", "platform", "oj_uid", "client_kind", "client_version", "token_hash", "risk_version", "scope", "accepted_at", "expires_at", "last_used_at", "revoked_at", "created_at", "updated_at"},
	"operation_logs":            {"id", "service", "action", "operator_id", "operator_role", "target_type", "target_id", "detail", "created_at"},
	"system_configs":            {"key", "value", "updated_by", "updated_at"},
	"roster_batches":            {"id", "kind", "file_name", "file_size_bytes", "file_sha256", "template_version", "parser_version", "uploaded_by", "total_rows", "added_rows", "updated_rows", "status", "diff_json", "error_code", "error_message", "created_at", "committed_at", "aborted_at"},
	"roster_entries":            {"id", "kind", "batch_id", "row_no", "student_id", "student_id_7", "name", "college", "major", "class_name", "user_id", "claim_status", "source_row", "errors", "created_at", "committed_at"},
	"platforms":                 {"id", "user_id", "platform", "username", "binding_version", "bound_at", "created_at", "updated_at"},
	"spider_sync_statuses":      {"user_id", "platform", "mode", "status", "last_started_at", "last_finished_at", "last_success_at", "last_error", "last_fetched_count", "consecutive_failure", "head_submit_id", "pending_full_sync", "updated_at"},
	"spider_refresh_jobs":       {"id", "user_id", "platform", "kind", "source", "requested_by", "status", "attempts", "created_at", "started_at", "finished_at", "error_code", "error_message"},
	"client_sync_audits":        {"session_id", "authorization_id", "user_id", "platform", "oj_uid", "client_kind", "client_version", "status", "completion_reason", "started_at", "updated_at", "terminal_at", "retention_until", "processed_pages", "remote_count", "inserted", "restart_count", "error_code", "error_message"},
	"client_sync_page_receipts": {"session_id", "restart", "page", "digest", "response_json", "created_at"},
	"contests":                  {"id", "platform", "contest_id", "contest_name", "contest_url", "total_count", "time", "end_time", "created_at", "updated_at"},
	"contest_participations":    {"contest_ref_id", "user_id", "rank", "ac_count", "total_count", "updated_at"},
	"contest_calendar":          {"id", "platform", "platform_contest_id", "title", "url", "start_at", "duration_seconds", "end_at", "rule_type", "kind", "source", "raw", "first_seen_at", "last_seen_at", "created_at", "updated_at"},
	"submit_logs":               {"id", "user_id", "platform", "submit_id", "contest_id", "problem_key", "problem_name", "verdict", "language", "raw_status", "time", "created_at"},
	"user_solved_problems":      {"user_id", "platform", "problem_key", "problem_name", "first_ac_time"},
	"user_platform_stats":       {"user_id", "platform", "total_submits", "ac_submits", "total_ac", "recent_logs_source", "updated_at"},
	"user_platform_daily_stats": {"user_id", "platform", "stat_date", "submits", "ac_submits", "ac_count", "updated_at"},
	"teams":                     {"id", "name", "intro", "announcement", "leader_id", "status", "created_at", "updated_at"},
	"team_members":              {"team_id", "user_id", "role", "joined_at"},
	"team_applications":         {"id", "team_id", "user_id", "reason", "status", "viewed_by_applicant", "reviewer_id", "created_at", "reviewed_at"},
	"tasks":                     {"id", "title", "description", "creator_id", "creator_role", "start_at", "due_at", "status", "archived_by", "archived_at", "created_at", "updated_at"},
	"task_items":                {"id", "task_id", "item_type", "sort", "platform", "problem_key", "problem_name", "problem_url", "target_count", "manual_title", "manual_desc"},
	"task_targets":              {"id", "task_id", "target_type", "target_id"},
	"task_item_checks":          {"task_id", "item_id", "user_id", "checked_by", "note", "checked_at"},
	"task_snapshots":            {"task_id", "payload", "created_at"},
	"culture_assets":            {"id", "uploader_id", "stored_name", "original_name", "mime", "size_bytes", "created_at"},
	"culture_articles":          {"id", "category", "title", "summary", "content_md", "cover_asset_id", "tags", "status", "pinned", "author_id", "published_at", "reviewer_id", "reject_reason", "view_count", "like_count", "favorite_count", "created_at", "updated_at"},
	"culture_likes":             {"article_id", "user_id", "created_at"},
	"culture_favorites":         {"article_id", "user_id", "created_at"},
	"culture_honors":            {"id", "contest_name", "award_level", "member_user_ids", "award_date", "certificate_asset_id", "article_id", "link", "created_by", "created_at", "updated_at"},
	"bulletins":                 {"id", "title", "content", "author_id", "author_name", "is_pinned", "created_at", "updated_at"},
	"direct_message_threads":    {"id", "created_at", "updated_at", "deleted_at", "pair_key", "user_a_id", "user_b_id", "last_message_id", "last_message_preview", "last_sender_id", "last_sent_at", "unread_a", "unread_b"},
	"direct_messages":           {"id", "created_at", "updated_at", "deleted_at", "thread_id", "sender_id", "receiver_id", "content", "is_read", "read_at"},
	"feature_snapshots":         {"id", "user_id", "kind", "source_hash", "payload", "generated_at", "created_at", "updated_at"},
}

// expectedIndexNames 是 Up 段全部 CREATE [UNIQUE] INDEX 的名字（71 条），必须显式命名。
var expectedIndexNames = []string{
	"uq_classes_type_name_active", "idx_classes_type_status",
	"uq_users_username_active", "uq_users_email_active", "uq_users_student_id",
	"idx_users_class_id", "idx_users_elective_class_id", "idx_users_status",
	"idx_users_deleted_at", "idx_users_ranking_eligible",
	"idx_plugin_auth_user_provider", "idx_plugin_auth_expires_at", "idx_plugin_auth_revoked_at",
	"idx_oplogs_service_action_created", "idx_oplogs_operator_created",
	"uq_roster_batches_kind_sha", "idx_roster_batches_kind_status", "idx_roster_batches_kind_committed",
	"uq_roster_entries_batch_row", "uq_roster_entries_batch_student",
	"idx_roster_entries_kind_student", "idx_roster_entries_student_id", "idx_roster_entries_user",
	"uq_platforms_platform_username",
	"uq_spider_jobs_active", "idx_spider_jobs_status_created",
	"idx_client_sync_audits_retention", "idx_client_sync_audits_user_started", "idx_client_sync_audits_authorization",
	"idx_contests_time_desc", "idx_contests_plat_time_desc",
	"idx_contest_part_user",
	"idx_contest_calendar_start", "idx_contest_calendar_platform_start",
	"idx_submit_logs_user_time", "idx_submit_logs_time", "idx_submit_logs_user_time_ac", "idx_submit_logs_contest_matrix",
	"idx_solved_user_plat_first_ac", "idx_solved_platform_problem",
	"idx_platform_daily_stats_date_plat",
	"uq_teams_name_active", "idx_teams_leader",
	"uq_team_members_one_team",
	"uq_team_app_pending", "idx_team_apps_team_status", "idx_team_apps_user", "idx_team_apps_user_unread",
	"idx_tasks_creator_status", "idx_tasks_status_due", "idx_tasks_status_created",
	"idx_task_items_task", "idx_task_targets_lookup",
	"idx_task_item_checks_task_user", "idx_task_item_checks_user",
	"idx_culture_assets_uploader",
	"idx_culture_articles_list", "idx_culture_articles_review", "idx_culture_articles_author", "idx_culture_articles_pinned",
	"idx_culture_likes_user", "idx_culture_favorites_user",
	"idx_culture_honors_award_date", "idx_culture_honors_article",
	"idx_bulletins_pin_created",
	"uq_dm_threads_pair_key", "idx_dm_threads_user_a", "idx_dm_threads_user_b",
	"idx_dm_thread_id_desc", "idx_dm_receiver_unread",
	"idx_feature_snapshots_kind_gen",
}

// expectedUniqueConstraintNames 是表级 UNIQUE 约束（8 条）。
var expectedUniqueConstraintNames = []string{
	"uq_plugin_authorizations_token_hash", "uq_platforms_user_platform",
	"uq_contests_platform_contest_id", "uq_contest_calendar_platform_external",
	"uq_submit_logs_user_platform_submit", "uq_task_targets",
	"uq_culture_assets_stored_name", "uq_feature_snapshot_user_kind",
}

// expectedForeignKeyNames 是全部显式命名外键（15 条，域内 FK）。
var expectedForeignKeyNames = []string{
	"fk_users_class", "fk_users_elective_class", "fk_roster_entries_batch", "fk_spider_sync_platform",
	"fk_client_sync_page_receipts_session", "fk_contest_participations_contest",
	"fk_team_members_team", "fk_team_applications_team",
	"fk_task_items_task", "fk_task_targets_task", "fk_task_item_checks_task",
	"fk_task_item_checks_item", "fk_task_snapshots_task",
	"fk_culture_likes_article", "fk_culture_favorites_article",
}

// expectedCheckConstraintNames 是全部显式命名 CHECK 约束（75 条）。
var expectedCheckConstraintNames = []string{
	"ck_classes_type", "ck_classes_status",
	"ck_users_role_id", "ck_users_status", "ck_users_student_id_format",
	"ck_operation_logs_operator_role",
	"ck_roster_batches_kind", "ck_roster_batches_file_size_bytes", "ck_roster_batches_total_rows",
	"ck_roster_batches_added_rows", "ck_roster_batches_updated_rows", "ck_roster_batches_status",
	"ck_roster_entries_kind", "ck_roster_entries_student_id_format", "ck_roster_entries_claim_status",
	"ck_platforms_platform",
	"ck_spider_sync_statuses_platform", "ck_spider_sync_statuses_mode", "ck_spider_sync_statuses_status",
	"ck_spider_refresh_jobs_platform", "ck_spider_refresh_jobs_kind", "ck_spider_refresh_jobs_status",
	"ck_client_sync_audits_processed_pages", "ck_client_sync_audits_remote_count",
	"ck_client_sync_audits_inserted", "ck_client_sync_audits_restart_count",
	"ck_client_sync_page_receipts_restart", "ck_client_sync_page_receipts_page",
	"ck_contests_platform",
	"ck_contest_calendar_platform", "ck_contest_calendar_duration_seconds",
	"ck_contest_calendar_source", "ck_contest_calendar_end_after_start",
	"ck_submit_logs_platform", "ck_submit_logs_verdict",
	"ck_user_solved_problems_platform",
	"ck_user_platform_stats_platform", "ck_user_platform_stats_total_submits",
	"ck_user_platform_stats_ac_submits", "ck_user_platform_stats_total_ac",
	"ck_user_platform_daily_stats_platform", "ck_user_platform_daily_stats_submits",
	"ck_user_platform_daily_stats_ac_submits", "ck_user_platform_daily_stats_ac_count",
	"ck_teams_name", "ck_teams_status",
	"ck_team_members_role",
	"ck_team_applications_status",
	"ck_tasks_title", "ck_tasks_creator_role", "ck_tasks_status", "ck_tasks_window",
	"ck_task_items_item_type", "ck_task_items_sort", "ck_task_items_shape", "ck_task_items_problem_platform",
	"ck_task_targets_target_type", "ck_task_targets_target_id",
	"ck_culture_assets_uploader_id", "ck_culture_assets_mime", "ck_culture_assets_size_bytes",
	"ck_culture_assets_stored_name",
	"ck_culture_articles_title", "ck_culture_articles_author_id", "ck_culture_articles_view_count",
	"ck_culture_articles_like_count", "ck_culture_articles_favorite_count",
	"ck_culture_articles_category", "ck_culture_articles_status", "ck_culture_articles_published",
	"ck_culture_likes_user_id", "ck_culture_favorites_user_id",
	"ck_culture_honors_contest_name", "ck_culture_honors_award_level", "ck_culture_honors_created_by",
}

// forbiddenLegacyTables 是 15 §1 明确已下线/不建的模型，任何情况下都不许再建。
var forbiddenLegacyTables = []string{
	"groups", "group_invites", "roster_memberships", "domain_events", "consumer_inbox", "roles",
}

// forbiddenLegacyColumns 是各改造表必须删掉/改名的旧列。
var forbiddenLegacyColumns = map[string][]string{
	"users":                     {"student_id_10", "group_id"},
	"classes":                   {"term", "grade", "head_teacher_id"},
	"roster_batches":            {"term", "removed_rows"},
	"roster_entries":            {"student_id_10", "claimed_at"},
	"platforms":                 {"pending_full_sync", "client_sync_head_submit_id", "client_sync_completed_at"},
	"spider_sync_statuses":      {"id", "username", "last_skipped_count", "created_at"},
	"spider_refresh_jobs":       {"requester_id", "target_platform", "current_platform", "need_all", "allow_shrink", "total_platforms", "finished_platforms", "error", "updated_at"},
	"submit_logs":               {"problem", "lang", "contest"},
	"user_solved_problems":      {"first_ac_at", "last_ac_at", "ac_submits", "total_submits"},
	"user_platform_daily_stats": {"submit_cnt"},
	"system_configs":            {"id", "created_at", "deleted_at"},
}

// forbiddenLegacyIndexNames 是旧 0001~0011 里被删除/改名的索引与约束名。
var forbiddenLegacyIndexNames = []string{
	"idx_groups_deleted_at", "idx_users_group_id",
	"idx_group_invites_deleted_at", "idx_group_invites_invitee_status", "uq_group_invites_pending",
	"idx_spider_jobs_user_updated", "idx_spider_jobs_status_updated",
	"idx_solved_user_first_ac", "idx_oplogs_service_created",
	"idx_roster_batches_kind_term", "idx_roster_batches_status",
	"idx_classes_term_type", "idx_roster_entries_lookup",
	"idx_roster_entries_student_id10", "idx_roster_entries_student_id7",
	"uq_roster_entries_batch_ids",
	"uq_users_student_id_7", "uq_users_student_id_10", "uq_system_configs_key",
	"uq_spider_sync_user_platform",
}

var (
	reCreateTable    = regexp.MustCompile(`(?m)^CREATE TABLE ([a-z_][a-z0-9_]*) \(`)
	reCreateTableAny = regexp.MustCompile(`(?m)^CREATE TABLE .+$`)
	reNamedIndex     = regexp.MustCompile(`(?m)^CREATE (?:UNIQUE )?INDEX ([a-z_][a-z0-9_]*) ON`)
	reUniqueCon      = regexp.MustCompile(`CONSTRAINT (uq_[a-z0-9_]+) UNIQUE \(`)
	reNamedFK        = regexp.MustCompile(`CONSTRAINT (fk_[a-z0-9_]+)`)
	reNamedCK        = regexp.MustCompile(`CONSTRAINT (ck_[a-z0-9_]+)`)
	reDropTable      = regexp.MustCompile(`(?m)^DROP TABLE IF EXISTS ([a-z_][a-z0-9_]*) CASCADE;$`)
	reTableBody      = regexp.MustCompile(`(?ms)^CREATE TABLE ([a-z_][a-z0-9_]*) \(
(.*?)^\);`)
	reColumnLine    = regexp.MustCompile(`^  ([a-z_][a-z0-9_]*) +[A-Z]`)
	reMigrationName = regexp.MustCompile(`^\d{4}_[a-z0-9_]+\.sql$`)
)

type migrationFile struct {
	version int64
	name    string
	body    string
}

// scanResult 是自建注解扫描器的结果，镜像 goose 内部 sqlparser 的状态机语义（沿用旧测试）。
type scanResult struct {
	upCount        int
	downCount      int
	statementPairs int
	upSQL          strings.Builder
	downSQL        strings.Builder
	// wrapped 保存被 StatementBegin/StatementEnd 包裹的行号区间（1-based，闭区间）。
	wrapped [][2]int
}

// scanAnnotations 按 goose 的规则解析迁移文件的注解（纯字符串处理，不依赖数据库）。
func scanAnnotations(t *testing.T, name, body string) *scanResult {
	t.Helper()
	const (
		stateStart = iota
		stateUp
		stateUpBegin
		stateUpEnd
		stateDown
		stateDownBegin
		stateDownEnd
	)
	state := stateStart
	res := &scanResult{}
	beginLine := 0

	for i, raw := range strings.Split(body, "\n") {
		lineNo := i + 1
		line := strings.TrimSpace(raw)
		if strings.HasPrefix(line, "--") && strings.Contains(line, "+goose") {
			annotation := strings.TrimSpace(strings.SplitN(line, "+goose", 2)[1])
			switch annotation {
			case "Up":
				if state != stateStart {
					t.Fatalf("%s line %d: duplicate '-- +goose Up' (state=%d)", name, lineNo, state)
				}
				state = stateUp
				res.upCount++
			case "Down":
				if state != stateUp && state != stateUpEnd {
					t.Fatalf("%s line %d: '-- +goose Down' must follow a complete Up section (state=%d)", name, lineNo, state)
				}
				state = stateDown
				res.downCount++
			case "StatementBegin":
				if state != stateUp && state != stateUpEnd && state != stateDown && state != stateDownEnd {
					t.Fatalf("%s line %d: StatementBegin outside Up/Down (state=%d)", name, lineNo, state)
				}
				beginLine = lineNo
				if state == stateUp || state == stateUpEnd {
					state = stateUpBegin
				} else {
					state = stateDownBegin
				}
			case "StatementEnd":
				switch state {
				case stateUpBegin:
					state = stateUpEnd
				case stateDownBegin:
					state = stateDownEnd
				default:
					t.Fatalf("%s line %d: StatementEnd without StatementBegin (state=%d)", name, lineNo, state)
				}
				res.statementPairs++
				res.wrapped = append(res.wrapped, [2]int{beginLine, lineNo})
			default:
				t.Fatalf("%s line %d: unknown goose annotation %q", name, lineNo, annotation)
			}
			continue
		}
		switch state {
		case stateUp, stateUpBegin, stateUpEnd:
			res.upSQL.WriteString(raw)
			res.upSQL.WriteString("\n")
		case stateDown, stateDownBegin, stateDownEnd:
			res.downSQL.WriteString(raw)
			res.downSQL.WriteString("\n")
		}
	}
	switch state {
	case stateUpBegin, stateDownBegin:
		t.Fatalf("%s: unclosed StatementBegin block starting at line %d", name, beginLine)
	}
	return res
}

func loadMigrations(t *testing.T) []migrationFile {
	t.Helper()
	names, err := fs.Glob(FS, "*.sql")
	if err != nil {
		t.Fatalf("glob embedded migrations: %v", err)
	}
	if len(names) == 0 {
		t.Fatal("expected at least 1 embedded migration, got none")
	}
	files := make([]migrationFile, 0, len(names))
	for _, name := range names {
		version, err := goose.NumericComponent(name)
		if err != nil {
			t.Fatalf("goose.NumericComponent(%q): %v", name, err)
		}
		raw, err := fs.ReadFile(FS, name)
		if err != nil {
			t.Fatalf("read embedded migration %s: %v", name, err)
		}
		files = append(files, migrationFile{version: version, name: name, body: string(raw)})
	}
	sort.Slice(files, func(i, j int) bool {
		if files[i].version != files[j].version {
			return files[i].version < files[j].version
		}
		return files[i].name < files[j].name
	})
	return files
}

// loadBaseline 加载唯一基线迁移与其 Up/Down 段扫描结果。
func loadBaseline(t *testing.T) (migrationFile, *scanResult) {
	t.Helper()
	files := loadMigrations(t)
	if len(files) != 1 {
		t.Fatalf("expected exactly 1 migration file %q, got %d: %v", baselineFile, len(files), migrationNames(files))
	}
	if files[0].name != baselineFile {
		t.Fatalf("expected baseline file %q, got %q", baselineFile, files[0].name)
	}
	return files[0], scanAnnotations(t, files[0].name, files[0].body)
}

func migrationNames(files []migrationFile) []string {
	names := make([]string, 0, len(files))
	for _, f := range files {
		names = append(names, f.name)
	}
	return names
}

// stripSQLComments 去掉整行注释（保留 DO 块与 SQL 语句），供结构性计数使用。
func stripSQLComments(section string) string {
	lines := strings.Split(section, "\n")
	kept := lines[:0]
	for _, line := range lines {
		if strings.HasPrefix(strings.TrimSpace(line), "--") {
			continue
		}
		kept = append(kept, line)
	}
	return strings.Join(kept, "\n")
}

// tableBodies 解析 Up 段每张表的列定义正文，返回 表名 -> 正文。
func tableBodies(up string) map[string]string {
	bodies := make(map[string]string, len(expectedTables))
	for _, m := range reTableBody.FindAllStringSubmatch(up, -1) {
		bodies[m[1]] = m[2]
	}
	return bodies
}

// tableColumns 提取建表正文里的列名（按 DDL 顺序；跳过 CONSTRAINT/PRIMARY KEY 等表级行）。
func tableColumns(body string) []string {
	cols := make([]string, 0, 16)
	for _, line := range strings.Split(body, "\n") {
		if m := reColumnLine.FindStringSubmatch(line); m != nil {
			cols = append(cols, m[1])
		}
	}
	return cols
}

func assertSameNameSet(t *testing.T, label string, got, want []string) {
	t.Helper()
	gotSorted := slices.Clone(got)
	wantSorted := slices.Clone(want)
	sort.Strings(gotSorted)
	sort.Strings(wantSorted)
	if !slices.Equal(gotSorted, wantSorted) {
		t.Fatalf("%s mismatch(%d vs %d): got=%v want=%v", label, len(got), len(want), gotSorted, wantSorted)
	}
}

// TestEmbeddedMigrationFilesExactlyBaseline 验证迁移文件列表恰好只有 0001 基线（版本 1）。
func TestEmbeddedMigrationFilesExactlyBaseline(t *testing.T) {
	files := loadMigrations(t)
	if len(files) != 1 {
		t.Fatalf("v1 基线应为唯一迁移，实际 %d 个: %v", len(files), migrationNames(files))
	}
	if files[0].name != baselineFile {
		t.Fatalf("唯一迁移必须是 %q，实际 %q", baselineFile, files[0].name)
	}
	if files[0].version != 1 {
		t.Fatalf("基线版本号必须是 1，实际 %d", files[0].version)
	}
	if !reMigrationName.MatchString(files[0].name) {
		t.Fatalf("迁移文件名必须符合 NNNN_desc.sql 约定: %s", files[0].name)
	}
	// 不允许旧版按模块拆分的 .up.sql/.down.sql 风格残留。
	entries, err := fs.ReadDir(FS, ".")
	if err != nil {
		t.Fatalf("read embedded migrations dir: %v", err)
	}
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasSuffix(name, ".up.sql") || strings.HasSuffix(name, ".down.sql") {
			t.Fatalf("legacy per-module migration file style is not allowed: %s", name)
		}
		if strings.HasSuffix(name, ".sql") && !reMigrationName.MatchString(name) {
			t.Fatalf("migration file name must follow NNNN_desc.sql convention: %s", name)
		}
	}
}

// TestMigrationAnnotations 验证基线有且仅有一对 Up/Down、3 个 StatementBegin/End 对、无 NO TRANSACTION。
func TestMigrationAnnotations(t *testing.T) {
	mf, res := loadBaseline(t)
	if res.upCount != 1 {
		t.Fatalf("%s: expected exactly one '-- +goose Up', got %d", mf.name, res.upCount)
	}
	if res.downCount != 1 {
		t.Fatalf("%s: expected exactly one '-- +goose Down', got %d", mf.name, res.downCount)
	}
	if res.statementPairs != 3 {
		t.Fatalf("%s: expected 3 StatementBegin/End pairs (post-check DO blocks), got %d", mf.name, res.statementPairs)
	}
	if strings.TrimSpace(res.upSQL.String()) == "" {
		t.Fatalf("%s: up section is empty", mf.name)
	}
	if strings.TrimSpace(res.downSQL.String()) == "" {
		t.Fatalf("%s: down section is empty", mf.name)
	}
	if strings.Contains(mf.body, "+goose NO TRANSACTION") {
		t.Fatal("v1 基线必须依赖 goose 默认事务，禁止 NO TRANSACTION 注解")
	}
}

// TestDollarQuotedBlocksWrapped 验证所有包含分号的 DO 匿名块都被 StatementBegin/End 包裹。
func TestDollarQuotedBlocksWrapped(t *testing.T) {
	mf, res := loadBaseline(t)
	inWrapped := func(lineNo int) bool {
		for _, span := range res.wrapped {
			if lineNo >= span[0] && lineNo <= span[1] {
				return true
			}
		}
		return false
	}
	found := 0
	for i, raw := range strings.Split(mf.body, "\n") {
		if !strings.Contains(raw, "$$") {
			continue
		}
		found++
		if !inWrapped(i + 1) {
			t.Fatalf("%s line %d: dollar-quoted block marker %q is not wrapped by StatementBegin/StatementEnd", mf.name, i+1, strings.TrimSpace(raw))
		}
	}
	if found < 6 {
		t.Fatalf("%s: expected at least 6 dollar-quote markers (3 DO blocks), got %d", mf.name, found)
	}
}

// TestStatementEndFollowedByPlainLine 复刻 goose 切分行为：StatementEnd 后必须紧跟普通行。
func TestStatementEndFollowedByPlainLine(t *testing.T) {
	mf, _ := loadBaseline(t)
	lines := strings.Split(mf.body, "\n")
	for i, raw := range lines {
		if strings.TrimSpace(raw) != "-- +goose StatementEnd" {
			continue
		}
		if i+1 >= len(lines) {
			continue
		}
		if strings.Contains(lines[i+1], "+goose") {
			t.Fatalf("%s line %d: StatementEnd must be followed by a plain line, got goose annotation %q", mf.name, i+1, strings.TrimSpace(lines[i+1]))
		}
	}
}

// TestSchemaInventoryComplete 验证 36 张表按 FK 依赖顺序建立，且逐表列集合与 15/18 完全一致。
func TestSchemaInventoryComplete(t *testing.T) {
	mf, res := loadBaseline(t)
	upClean := stripSQLComments(res.upSQL.String())

	if strings.Contains(upClean, "CREATE TABLE IF NOT EXISTS") {
		t.Fatal("v1 基线必须使用 plain CREATE TABLE（空库基线语义，不得 IF NOT EXISTS）")
	}
	if n := len(reCreateTableAny.FindAllString(upClean, -1)); n != 36 {
		t.Fatalf("Up 段 CREATE TABLE 数量应为 36，实际 %d", n)
	}
	gotTables := make([]string, 0, 36)
	for _, m := range reCreateTable.FindAllStringSubmatch(upClean, -1) {
		gotTables = append(gotTables, m[1])
	}
	if !slices.Equal(gotTables, expectedTables) {
		t.Fatalf("建表顺序/清单与 18 §3 不一致: got=%v want=%v", gotTables, expectedTables)
	}

	bodies := tableBodies(upClean)
	if len(bodies) != 36 {
		t.Fatalf("解析到 %d 张表，期望 36", len(bodies))
	}
	for _, table := range expectedTables {
		body, ok := bodies[table]
		if !ok {
			t.Errorf("表 %q 缺少 CREATE TABLE 正文", table)
			continue
		}
		gotCols := tableColumns(body)
		wantCols := expectedTableColumns[table]
		if !slices.Equal(gotCols, wantCols) {
			t.Errorf("表 %q 列集合/顺序不符: got=%v want=%v", table, gotCols, wantCols)
		}
	}

	// 旧列必须彻底消失（逐表检查列定义，而非注释/DO 块文本）。
	for table, cols := range forbiddenLegacyColumns {
		body, ok := bodies[table]
		if !ok {
			t.Errorf("表 %q 不存在，无法检查旧列", table)
			continue
		}
		gotCols := tableColumns(body)
		for _, col := range cols {
			if slices.Contains(gotCols, col) {
				t.Errorf("表 %q 仍残留旧列 %q（18 §4 要求删除/改名）", table, col)
			}
		}
	}
	if mf.name != baselineFile {
		t.Fatalf("unexpected baseline file %q", mf.name)
	}
}

// TestLegacyModelsAndIndexesRemoved 验证旧组模型/事件表/旧索引名一律不再出现。
func TestLegacyModelsAndIndexesRemoved(t *testing.T) {
	_, res := loadBaseline(t)
	upClean := stripSQLComments(res.upSQL.String())
	downClean := stripSQLComments(res.downSQL.String())

	for _, table := range forbiddenLegacyTables {
		if regexp.MustCompile(`(?m)^CREATE TABLE ` + table + ` \(`).MatchString(upClean) {
			t.Errorf("Up 段不得创建旧模型表 %q", table)
		}
		if regexp.MustCompile(`(?m)^DROP TABLE IF EXISTS ` + table + ` `).MatchString(downClean) {
			t.Errorf("Down 段不得出现旧模型表 %q", table)
		}
	}

	gotIndexes := make([]string, 0, len(expectedIndexNames))
	for _, m := range reNamedIndex.FindAllStringSubmatch(upClean, -1) {
		gotIndexes = append(gotIndexes, m[1])
	}
	for _, legacy := range forbiddenLegacyIndexNames {
		if slices.Contains(gotIndexes, legacy) {
			t.Errorf("Up 段仍残留旧索引/约束名 %q", legacy)
		}
	}
}

// TestNamedConstraintsAndIndexes 验证全部约束/索引显式命名，且数量与清单完全一致。
func TestNamedConstraintsAndIndexes(t *testing.T) {
	_, res := loadBaseline(t)
	upClean := stripSQLComments(res.upSQL.String())

	gotIndexes := make([]string, 0, len(expectedIndexNames))
	for _, m := range reNamedIndex.FindAllStringSubmatch(upClean, -1) {
		gotIndexes = append(gotIndexes, m[1])
	}
	assertSameNameSet(t, "CREATE INDEX 名字清单", gotIndexes, expectedIndexNames)
	for _, name := range gotIndexes {
		if !strings.HasPrefix(name, "idx_") && !strings.HasPrefix(name, "uq_") {
			t.Errorf("索引 %q 未按 idx_/uq_ 约定显式命名", name)
		}
	}

	gotUniques := make([]string, 0, len(expectedUniqueConstraintNames))
	for _, m := range reUniqueCon.FindAllStringSubmatch(upClean, -1) {
		gotUniques = append(gotUniques, m[1])
	}
	assertSameNameSet(t, "UNIQUE 约束名字清单", gotUniques, expectedUniqueConstraintNames)

	gotFKs := make([]string, 0, len(expectedForeignKeyNames))
	for _, m := range reNamedFK.FindAllStringSubmatch(upClean, -1) {
		gotFKs = append(gotFKs, m[1])
	}
	assertSameNameSet(t, "FOREIGN KEY 名字清单", gotFKs, expectedForeignKeyNames)

	gotCKs := make([]string, 0, len(expectedCheckConstraintNames))
	for _, m := range reNamedCK.FindAllStringSubmatch(upClean, -1) {
		gotCKs = append(gotCKs, m[1])
	}
	assertSameNameSet(t, "CHECK 约束名字清单", gotCKs, expectedCheckConstraintNames)

	// 结构性保证：每个 CHECK/UNIQUE/REFERENCES 都有显式 CONSTRAINT 名，不存在匿名约束。
	if got, want := strings.Count(upClean, "CHECK ("), len(expectedCheckConstraintNames); got != want {
		t.Fatalf("CHECK 关键字数量 %d 与命名 CHECK 约束数量 %d 不一致：存在匿名 CHECK", got, want)
	}
	if got, want := strings.Count(upClean, "UNIQUE ("), len(expectedUniqueConstraintNames); got != want {
		t.Fatalf("UNIQUE(...) 数量 %d 与命名 UNIQUE 约束数量 %d 不一致：存在匿名 UNIQUE", got, want)
	}
	if got, want := strings.Count(upClean, "REFERENCES "), len(expectedForeignKeyNames); got != want {
		t.Fatalf("REFERENCES 数量 %d 与命名 FK 数量 %d 不一致：存在匿名外键", got, want)
	}
}

// TestStudentIDGeneratedColumns 验证学号单列 + 生成列 + 10 位正则 + 部分唯一。
func TestStudentIDGeneratedColumns(t *testing.T) {
	_, res := loadBaseline(t)
	upClean := stripSQLComments(res.upSQL.String())

	for _, mustContain := range []string{
		"student_id        VARCHAR(10)",
		"student_id_7      CHAR(7)      GENERATED ALWAYS AS (substr(student_id, 3, 3) || substr(student_id, 7, 4)) STORED",
		"ck_users_student_id_format CHECK (student_id ~ '^220[0-9]{2}0[0-9]{4}$')",
		"CREATE UNIQUE INDEX uq_users_student_id ON users (student_id) WHERE student_id IS NOT NULL;",
		"student_id   VARCHAR(10)  NOT NULL",
		"student_id_7 CHAR(7)      GENERATED ALWAYS AS (substr(student_id, 3, 3) || substr(student_id, 7, 4)) STORED",
		"ck_roster_entries_student_id_format CHECK (student_id ~ '^220[0-9]{2}0[0-9]{4}$')",
	} {
		if !strings.Contains(upClean, mustContain) {
			t.Errorf("学号方案缺少定义片段 %q", mustContain)
		}
	}
	bodies := tableBodies(upClean)
	for _, table := range []string{"users", "roster_entries"} {
		if slices.Contains(tableColumns(bodies[table]), "student_id_10") {
			t.Fatalf("v1 基线表 %q 不得再出现 student_id_10 列（D4/D5 单学号口径）", table)
		}
	}
	// 9 位错误正则（15 号笔误 E1）不得出现。
	if strings.Contains(upClean, "'^22[0-9]{2}0[0-9]{4}$'") {
		t.Fatal("学号正则仍是 15 号文档的 9 位笔误，必须用 ^220[0-9]{2}0[0-9]{4}$（18 D4/E1）")
	}
}

// TestPlatformEnums 验证 6 平台枚举与 task_items 的 5 平台白名单例外。
func TestPlatformEnums(t *testing.T) {
	_, res := loadBaseline(t)
	upClean := stripSQLComments(res.upSQL.String())

	const sixPlatforms = "('CodeForces','AtCoder','NowCoder','LuoGu','QOJ','LeetCode')"
	if got := strings.Count(upClean, sixPlatforms); got != 9 {
		t.Errorf("6 平台枚举应出现 9 次（platforms/spider_sync_statuses/spider_refresh_jobs/contests/submit_logs/user_solved_problems/user_platform_stats/user_platform_daily_stats/contest_calendar），实际 %d", got)
	}
	const fivePlatforms = "('CodeForces','AtCoder','NowCoder','LuoGu','QOJ')"
	if got := strings.Count(upClean, fivePlatforms); got != 1 {
		t.Errorf("task_items problem 平台白名单应恰好出现 1 次（5 平台），实际 %d", got)
	}
	if !strings.Contains(upClean, "item_type <> 'problem' OR platform IN "+fivePlatforms) {
		t.Error("缺少 ck_task_items_problem_platform 的 5 平台白名单例外（LeetCode 只能 count/manual）")
	}
	// spider_refresh_jobs 的 platform 允许空串（'' = 全部平台）。
	if !strings.Contains(upClean, "platform = '' OR platform IN "+sixPlatforms) {
		t.Error("spider_refresh_jobs.platform CHECK 必须允许空串表示全部平台")
	}
}

// TestMigrationDownReverse 验证 Down 段严格按建表反序 DROP 36 张表，且没有其它破坏性语句。
func TestMigrationDownReverse(t *testing.T) {
	_, res := loadBaseline(t)
	downClean := stripSQLComments(res.downSQL.String())

	drops := make([]string, 0, 36)
	for _, m := range reDropTable.FindAllStringSubmatch(downClean, -1) {
		drops = append(drops, m[1])
	}
	if len(drops) != 36 {
		t.Fatalf("Down 段应 DROP 36 张表，实际 %d: %v", len(drops), drops)
	}
	wantReverse := slices.Clone(expectedTables)
	slices.Reverse(wantReverse)
	if !slices.Equal(drops, wantReverse) {
		t.Fatalf("Down 段必须按建表反序删除: got=%v want=%v", drops, wantReverse)
	}
	// Down 只允许 DROP TABLE IF EXISTS 语句（含注释），不得有 CREATE/ALTER/INSERT。
	for _, line := range strings.Split(downClean, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		if !strings.HasPrefix(trimmed, "DROP TABLE IF EXISTS ") {
			t.Fatalf("Down 段出现非 DROP TABLE 语句: %q", trimmed)
		}
	}
	// Up 段不得有破坏性 DROP TABLE（空库基线只建表）。
	if regexp.MustCompile(`(?m)^DROP TABLE`).MatchString(stripSQLComments(res.upSQL.String())) {
		t.Fatal("Up 段不得包含 DROP TABLE（空库基线只建表）")
	}
}

// TestPostCheckBlocks 验证 Up 末尾有 36 表/旧对象/关键列三类 DO 后置校验。
func TestPostCheckBlocks(t *testing.T) {
	_, res := loadBaseline(t)
	upClean := stripSQLComments(res.upSQL.String())
	for _, mustContain := range []string{
		"RAISE EXCEPTION 'v1 baseline verification failed",
		"expected 36 business tables, found %'",
		"legacy table still exists'",
		"legacy column still exists'",
		"legacy index still exists'",
		"is_generated = 'ALWAYS'",
		"ck_users_student_id_format",
		"'feature_snapshots', 'source_hash', 'text'",
	} {
		if !strings.Contains(upClean, mustContain) {
			t.Errorf("post-check DO 块缺少断言片段 %q", mustContain)
		}
	}
	// 36 张表名必须全部出现在校验（一）的 required 数组里。
	for _, table := range expectedTables {
		if !strings.Contains(upClean, "'"+table+"'") {
			t.Errorf("post-check required 数组缺少表 %q", table)
		}
	}
	// Up 段不得包含 DML（基线只建 schema；管理员/配置由启动引导或 env 播种）。
	for _, pattern := range []*regexp.Regexp{
		regexp.MustCompile(`(?m)^\s*INSERT INTO`),
		regexp.MustCompile(`(?m)^\s*UPDATE `),
		regexp.MustCompile(`(?m)^\s*DELETE FROM`),
	} {
		if pattern.MatchString(upClean) {
			t.Errorf("Up 段不得包含 DML（匹配 %q）", pattern.String())
		}
	}
}

// TestNoLegacyBaselineTraces 验证旧 0001 的 groups 种子/ALTER/旧索引已被 v1 基线取代（防回退）。
func TestNoLegacyBaselineTraces(t *testing.T) {
	mf, _ := loadBaseline(t)
	for _, forbidden := range []string{
		"ON CONFLICT (id) DO NOTHING",
		"CREATE TABLE IF NOT EXISTS users",
		"ALTER TABLE users",
		"uq_group_invites_pending",
	} {
		if strings.Contains(mf.body, forbidden) {
			t.Errorf("v1 基线残留旧迁移痕迹 %q", forbidden)
		}
	}
}

// ----------------------------------------------------------------------------
// L1（用户批准）：结构测试加严——主键组成 + 列类型/可空/默认值/生成列断言。
//
// 做法：用下方 parseBaselineSchema 解析 0001_v1_baseline.sql 的真实 DDL，
// 再与手写 expected* 比对（解析结果 != 期望表，避免「同源自证」）。
// 任何表出现全新 DDL 形态（无法解析）会直接 Fatal，提示补解析器而不是放宽期望。
// ----------------------------------------------------------------------------

// columnSpec 是基线列的最小结构快照（可比对 struct，可直接 == 比较）。
//   - Type：规范化类型文本（含长度/精度/[]），如 VARCHAR(16) / CHAR(7) / TIMESTAMPTZ / TEXT[]；
//   - Nullable：DDL 未写 NOT NULL（且非 PRIMARY KEY）即 true；
//   - Default：规范化 DEFAULT 表达式；空串表示无默认值；
//   - Generated：生成列表达式（GENERATED ALWAYS AS (...) STORED）；空串表示普通列。
type columnSpec struct {
	Type      string
	Nullable  bool
	Default   string
	Generated string
}

// expectedPrimaryKeys 是 36 张表的真实主键列组成（顺序即 DDL PRIMARY KEY 列顺序）。
var expectedPrimaryKeys = map[string][]string{
	"classes":                   {"id"},
	"users":                     {"id"},
	"plugin_authorizations":     {"id"},
	"operation_logs":            {"id"},
	"system_configs":            {"key"},
	"roster_batches":            {"id"},
	"roster_entries":            {"id"},
	"platforms":                 {"id"},
	"spider_sync_statuses":      {"user_id", "platform"},
	"spider_refresh_jobs":       {"id"},
	"client_sync_audits":        {"session_id"},
	"client_sync_page_receipts": {"session_id", "restart", "page"},
	"contests":                  {"id"},
	"contest_participations":    {"contest_ref_id", "user_id"},
	"contest_calendar":          {"id"},
	"submit_logs":               {"id"},
	"user_solved_problems":      {"user_id", "platform", "problem_key"},
	"user_platform_stats":       {"user_id", "platform"},
	"user_platform_daily_stats": {"user_id", "platform", "stat_date"},
	"teams":                     {"id"},
	"team_members":              {"team_id", "user_id"},
	"team_applications":         {"id"},
	"tasks":                     {"id"},
	"task_items":                {"id"},
	"task_targets":              {"id"},
	"task_item_checks":          {"item_id", "user_id"},
	"task_snapshots":            {"task_id"},
	"culture_assets":            {"id"},
	"culture_articles":          {"id"},
	"culture_likes":             {"article_id", "user_id"},
	"culture_favorites":         {"article_id", "user_id"},
	"culture_honors":            {"id"},
	"bulletins":                 {"id"},
	"direct_message_threads":    {"id"},
	"direct_messages":           {"id"},
	"feature_snapshots":         {"id"},
}

// expectedColumnSpecs 覆盖 13 张改造/新增表的**每一列**（类型/可空/默认/生成列）。
var expectedColumnSpecs = map[string]map[string]columnSpec{
	"classes": {
		"id":         {"BIGSERIAL", false, "", ""},
		"type":       {"VARCHAR(16)", false, "", ""},
		"name":       {"VARCHAR(128)", false, "", ""},
		"college":    {"VARCHAR(128)", false, "''", ""},
		"major":      {"VARCHAR(128)", false, "''", ""},
		"status":     {"VARCHAR(16)", false, "'active'", ""},
		"created_at": {"TIMESTAMPTZ", false, "NOW()", ""},
		"updated_at": {"TIMESTAMPTZ", false, "NOW()", ""},
	},
	"users": {
		"id":                {"BIGSERIAL", false, "", ""},
		"created_at":        {"TIMESTAMPTZ", true, "", ""},
		"updated_at":        {"TIMESTAMPTZ", true, "", ""},
		"deleted_at":        {"TIMESTAMPTZ", true, "", ""},
		"username":          {"VARCHAR(64)", false, "", ""},
		"password":          {"VARCHAR(255)", false, "", ""},
		"avatar":            {"TEXT", false, "''", ""},
		"name":              {"VARCHAR(64)", false, "''", ""},
		"email":             {"VARCHAR(255)", false, "''", ""},
		"role_id":           {"SMALLINT", false, "0", ""},
		"email_enabled":     {"BOOLEAN", false, "TRUE", ""},
		"token_version":     {"INT", false, "1", ""},
		"status":            {"VARCHAR(16)", false, "'active'", ""},
		"student_id":        {"VARCHAR(10)", true, "", ""},
		"student_id_7":      {"CHAR(7)", true, "", "substr(student_id, 3, 3) || substr(student_id, 7, 4)"},
		"class_id":          {"BIGINT", true, "", ""},
		"elective_class_id": {"BIGINT", true, "", ""},
		"is_test":           {"BOOLEAN", false, "FALSE", ""},
	},
	"roster_batches": {
		"id":               {"BIGSERIAL", false, "", ""},
		"kind":             {"VARCHAR(16)", false, "", ""},
		"file_name":        {"VARCHAR(255)", false, "''", ""},
		"file_size_bytes":  {"BIGINT", false, "0", ""},
		"file_sha256":      {"CHAR(64)", false, "''", ""},
		"template_version": {"VARCHAR(16)", false, "'v1'", ""},
		"parser_version":   {"VARCHAR(32)", false, "''", ""},
		"uploaded_by":      {"BIGINT", false, "0", ""},
		"total_rows":       {"INT", false, "0", ""},
		"added_rows":       {"INT", false, "0", ""},
		"updated_rows":     {"INT", false, "0", ""},
		"status":           {"VARCHAR(16)", false, "'previewed'", ""},
		"diff_json":        {"JSONB", true, "", ""},
		"error_code":       {"VARCHAR(64)", false, "''", ""},
		"error_message":    {"TEXT", false, "''", ""},
		"created_at":       {"TIMESTAMPTZ", false, "NOW()", ""},
		"committed_at":     {"TIMESTAMPTZ", true, "", ""},
		"aborted_at":       {"TIMESTAMPTZ", true, "", ""},
	},
	"roster_entries": {
		"id":           {"BIGSERIAL", false, "", ""},
		"kind":         {"VARCHAR(16)", false, "", ""},
		"batch_id":     {"BIGINT", false, "", ""},
		"row_no":       {"INT", false, "0", ""},
		"student_id":   {"VARCHAR(10)", false, "", ""},
		"student_id_7": {"CHAR(7)", true, "", "substr(student_id, 3, 3) || substr(student_id, 7, 4)"},
		"name":         {"VARCHAR(128)", false, "", ""},
		"college":      {"VARCHAR(128)", false, "''", ""},
		"major":        {"VARCHAR(128)", false, "''", ""},
		"class_name":   {"VARCHAR(128)", false, "''", ""},
		"user_id":      {"BIGINT", false, "0", ""},
		"claim_status": {"VARCHAR(16)", false, "'pending'", ""},
		"source_row":   {"JSONB", true, "", ""},
		"errors":       {"JSONB", false, "'[]'::jsonb", ""},
		"created_at":   {"TIMESTAMPTZ", false, "NOW()", ""},
		"committed_at": {"TIMESTAMPTZ", true, "", ""},
	},
	"platforms": {
		"id":              {"BIGSERIAL", false, "", ""},
		"user_id":         {"BIGINT", false, "", ""},
		"platform":        {"VARCHAR(16)", false, "", ""},
		"username":        {"VARCHAR(128)", false, "", ""},
		"binding_version": {"INT", false, "1", ""},
		"bound_at":        {"TIMESTAMPTZ", false, "NOW()", ""},
		"created_at":      {"TIMESTAMPTZ", false, "NOW()", ""},
		"updated_at":      {"TIMESTAMPTZ", false, "NOW()", ""},
	},
	"spider_sync_statuses": {
		"user_id":             {"BIGINT", false, "", ""},
		"platform":            {"VARCHAR(16)", false, "", ""},
		"mode":                {"VARCHAR(16)", false, "'server'", ""},
		"status":              {"VARCHAR(16)", false, "'idle'", ""},
		"last_started_at":     {"TIMESTAMPTZ", true, "", ""},
		"last_finished_at":    {"TIMESTAMPTZ", true, "", ""},
		"last_success_at":     {"TIMESTAMPTZ", true, "", ""},
		"last_error":          {"TEXT", false, "''", ""},
		"last_fetched_count":  {"BIGINT", false, "0", ""},
		"consecutive_failure": {"BIGINT", false, "0", ""},
		"head_submit_id":      {"VARCHAR(64)", false, "''", ""},
		"pending_full_sync":   {"BOOLEAN", false, "FALSE", ""},
		"updated_at":          {"TIMESTAMPTZ", false, "NOW()", ""},
	},
	"spider_refresh_jobs": {
		"id":            {"BIGSERIAL", false, "", ""},
		"user_id":       {"BIGINT", false, "", ""},
		"platform":      {"VARCHAR(16)", false, "''", ""},
		"kind":          {"VARCHAR(16)", false, "'manual'", ""},
		"source":        {"VARCHAR(32)", false, "''", ""},
		"requested_by":  {"BIGINT", false, "0", ""},
		"status":        {"VARCHAR(16)", false, "", ""},
		"attempts":      {"INT", false, "0", ""},
		"created_at":    {"TIMESTAMPTZ", false, "NOW()", ""},
		"started_at":    {"TIMESTAMPTZ", true, "", ""},
		"finished_at":   {"TIMESTAMPTZ", true, "", ""},
		"error_code":    {"VARCHAR(64)", false, "''", ""},
		"error_message": {"TEXT", false, "''", ""},
	},
	"submit_logs": {
		"id":           {"BIGSERIAL", false, "", ""},
		"user_id":      {"BIGINT", false, "", ""},
		"platform":     {"VARCHAR(16)", false, "", ""},
		"submit_id":    {"VARCHAR(64)", false, "", ""},
		"contest_id":   {"VARCHAR(128)", false, "''", ""},
		"problem_key":  {"VARCHAR(255)", false, "", ""},
		"problem_name": {"TEXT", false, "''", ""},
		"verdict":      {"VARCHAR(16)", false, "", ""},
		"language":     {"VARCHAR(64)", false, "''", ""},
		"raw_status":   {"VARCHAR(128)", false, "''", ""},
		"time":         {"TIMESTAMPTZ", false, "", ""},
		"created_at":   {"TIMESTAMPTZ", false, "NOW()", ""},
	},
	"user_solved_problems": {
		"user_id":       {"BIGINT", false, "", ""},
		"platform":      {"VARCHAR(16)", false, "", ""},
		"problem_key":   {"VARCHAR(255)", false, "", ""},
		"problem_name":  {"TEXT", false, "''", ""},
		"first_ac_time": {"TIMESTAMPTZ", false, "", ""},
	},
	"user_platform_daily_stats": {
		"user_id":    {"BIGINT", false, "", ""},
		"platform":   {"VARCHAR(16)", false, "", ""},
		"stat_date":  {"DATE", false, "", ""},
		"submits":    {"INT", false, "0", ""},
		"ac_submits": {"INT", false, "0", ""},
		"ac_count":   {"INT", false, "0", ""},
		"updated_at": {"TIMESTAMPTZ", false, "NOW()", ""},
	},
	"contest_calendar": {
		"id":                  {"BIGSERIAL", false, "", ""},
		"platform":            {"VARCHAR(16)", false, "", ""},
		"platform_contest_id": {"VARCHAR(128)", false, "", ""},
		"title":               {"TEXT", false, "''", ""},
		"url":                 {"TEXT", false, "''", ""},
		"start_at":            {"TIMESTAMPTZ", false, "", ""},
		"duration_seconds":    {"INT", false, "0", ""},
		"end_at":              {"TIMESTAMPTZ", false, "", ""},
		"rule_type":           {"VARCHAR(32)", false, "''", ""},
		"kind":                {"VARCHAR(16)", false, "'other'", ""},
		"source":              {"VARCHAR(16)", false, "'api'", ""},
		"raw":                 {"JSONB", true, "", ""},
		"first_seen_at":       {"TIMESTAMPTZ", false, "NOW()", ""},
		"last_seen_at":        {"TIMESTAMPTZ", false, "NOW()", ""},
		"created_at":          {"TIMESTAMPTZ", false, "NOW()", ""},
		"updated_at":          {"TIMESTAMPTZ", false, "NOW()", ""},
	},
	"operation_logs": {
		"id":            {"BIGSERIAL", false, "", ""},
		"service":       {"VARCHAR(32)", false, "''", ""},
		"action":        {"VARCHAR(64)", false, "''", ""},
		"operator_id":   {"BIGINT", false, "0", ""},
		"operator_role": {"SMALLINT", false, "0", ""},
		"target_type":   {"VARCHAR(64)", false, "''", ""},
		"target_id":     {"BIGINT", false, "0", ""},
		"detail":        {"JSONB", false, "'{}'::jsonb", ""},
		"created_at":    {"TIMESTAMPTZ", false, "NOW()", ""},
	},
	"system_configs": {
		"key":        {"VARCHAR(128)", false, "", ""},
		"value":      {"TEXT", false, "''", ""},
		"updated_by": {"BIGINT", false, "0", ""},
		"updated_at": {"TIMESTAMPTZ", false, "NOW()", ""},
	},
}

// expectedKeyColumnSpecs 是保留类表的关键列抽样（JSONB / 数组 / 部分唯一索引依赖列等）；
// 保留表至少要断 PK + 关键列，防止「保留表」被顺手改坏却无人发现。
var expectedKeyColumnSpecs = map[string]map[string]columnSpec{
	"plugin_authorizations": {
		"token_hash": {"VARCHAR(80)", false, "", ""},
		"expires_at": {"TIMESTAMPTZ", false, "", ""},
		"revoked_at": {"TIMESTAMPTZ", true, "", ""},
	},
	"client_sync_page_receipts": {
		"response_json": {"JSONB", false, "", ""},
		"digest":        {"VARCHAR(64)", false, "", ""},
	},
	"contests": {
		"contest_id": {"VARCHAR(128)", false, "", ""},
		"time":       {"TIMESTAMPTZ", true, "", ""},
	},
	"contest_participations": {
		"ac_count":    {"INT", false, "0", ""},
		"total_count": {"INT", false, "0", ""},
	},
	"task_snapshots": {
		"payload": {"JSONB", false, "", ""},
	},
	"culture_articles": {
		"tags":   {"TEXT[]", false, "'{}'", ""},
		"status": {"VARCHAR(16)", false, "'pending'", ""},
	},
	"culture_honors": {
		"member_user_ids": {"BIGINT[]", false, "'{}'", ""},
	},
	"feature_snapshots": {
		"source_hash": {"TEXT", false, "''", ""},
		"payload":     {"JSONB", false, "'{}'::jsonb", ""},
	},
	"direct_message_threads": {
		"pair_key": {"VARCHAR(64)", false, "", ""},
	},
	"teams": {
		"intro": {"TEXT", false, "''", ""},
	},
}

// ----------------------------------------------------------------------------
// 基线 DDL 解析器（仅解析 0001_v1_baseline.sql 用到的语法形态；无法识别即报错，绝不静默放宽）
// ----------------------------------------------------------------------------

// parsedTableSchema 是单张表的解析结果：列顺序 + 每列 spec + 主键组成。
type parsedTableSchema struct {
	columns []string
	specs   map[string]columnSpec
	pk      []string
}

var (
	reSchemaColumnType  = regexp.MustCompile(`^([A-Z][A-Z0-9]*(?:\([0-9]+(?:,[0-9]+)?\))?(?:\[\])?)`)
	reSchemaDefault     = regexp.MustCompile(`\bDEFAULT\b`)
	reSchemaGenerated   = regexp.MustCompile(`\bGENERATED ALWAYS AS \((.+)\) STORED\b`)
	reSchemaTablePK     = regexp.MustCompile(`^PRIMARY KEY\s*\(([^)]*)\)$`)
	reSchemaNotNullOrPK = regexp.MustCompile(`\bNOT\s+NULL\b|\bPRIMARY\s+KEY\b`)
)

// splitCreateTableItems 把建表正文切成顶层项：
// 恰好两个前导空格的 lowercase/表级约束行是「新项」，更深缩进是上一项的续行（列内 CHECK/FK 常跨行）。
func splitCreateTableItems(body string) []string {
	items := make([]string, 0, 16)
	cur := make([]string, 0, 2)
	flush := func() {
		if len(cur) == 0 {
			return
		}
		item := strings.TrimSpace(strings.Join(cur, " "))
		item = strings.TrimSpace(strings.TrimSuffix(item, ","))
		items = append(items, item)
		cur = cur[:0]
	}
	parenDepth := 0
	for _, raw := range strings.Split(body, "\n") {
		line := strings.TrimRight(raw, " \t")
		if strings.TrimSpace(line) == "" {
			continue
		}
		trimmed := strings.TrimSpace(line)
		// 只有位于顶层（括号深度 0）、恰好两个前导空格的行才是新项；
		// 多行 CHECK/FK 的续行（含 2 空格缩进的收尾 ")"）归入当前项。
		startsNewItem := parenDepth == 0 && strings.HasPrefix(line, "  ") && !strings.HasPrefix(line, "   ")
		if startsNewItem {
			flush()
		}
		cur = append(cur, trimmed)
		parenDepth += strings.Count(trimmed, "(") - strings.Count(trimmed, ")")
	}
	flush()
	return items
}

// isTableLevelConstraintItem 判断表级 CONSTRAINT/UNIQUE/FOREIGN KEY/CHECK 项（不含 PRIMARY KEY）。
func isTableLevelConstraintItem(item string) bool {
	for _, prefix := range []string{"CONSTRAINT ", "UNIQUE (", "FOREIGN KEY", "CHECK ("} {
		if strings.HasPrefix(item, prefix) {
			return true
		}
	}
	return false
}

// canonicalSQLExpr 规范化表达式空白（连续空白折叠为 1 个空格），供期望值与解析值可比。
func canonicalSQLExpr(expr string) string {
	return strings.Join(strings.Fields(expr), " ")
}

// parseSchemaTablePrimaryKey 解析表级 `PRIMARY KEY (a, b)`。
func parseSchemaTablePrimaryKey(item string) ([]string, bool, error) {
	if !strings.HasPrefix(item, "PRIMARY KEY") {
		return nil, false, nil
	}
	m := reSchemaTablePK.FindStringSubmatch(item)
	if m == nil {
		return nil, false, fmt.Errorf("无法解析表级 PRIMARY KEY: %q", item)
	}
	cols := make([]string, 0, 3)
	for _, col := range strings.Split(m[1], ",") {
		col = strings.TrimSpace(col)
		if col == "" {
			return nil, false, fmt.Errorf("PRIMARY KEY 含空列名: %q", item)
		}
		cols = append(cols, col)
	}
	if len(cols) == 0 {
		return nil, false, fmt.Errorf("PRIMARY KEY 没有列: %q", item)
	}
	return cols, true, nil
}

// parseSchemaColumnItem 解析单列定义：列名 / 类型 / 可空 / DEFAULT / 生成列 / 是否内联主键。
func parseSchemaColumnItem(item string) (string, columnSpec, bool, error) {
	fields := strings.Fields(item)
	if len(fields) < 2 {
		return "", columnSpec{}, false, fmt.Errorf("列定义过短: %q", item)
	}
	name := fields[0]
	rest := strings.TrimSpace(item[len(name):])
	m := reSchemaColumnType.FindStringSubmatch(rest)
	if m == nil {
		return "", columnSpec{}, false, fmt.Errorf("列 %q 无法解析类型: %q", name, rest)
	}
	typ := m[1]
	remainder := strings.TrimSpace(rest[len(typ):])

	spec := columnSpec{Type: typ, Nullable: !reSchemaNotNullOrPK.MatchString(remainder)}
	inlinePK := strings.Contains(remainder, "PRIMARY KEY")
	if inlinePK {
		spec.Nullable = false
	}
	if loc := reSchemaDefault.FindStringIndex(remainder); loc != nil {
		spec.Default = cutDefaultExpression(strings.TrimSpace(remainder[loc[1]:]))
	}
	if gm := reSchemaGenerated.FindStringSubmatch(remainder); gm != nil {
		spec.Generated = canonicalSQLExpr(gm[1])
	}
	return name, spec, inlinePK, nil
}

// cutDefaultExpression 截取 DEFAULT 表达式（在后续关键字前结束）：DEFAULT 值可能带 ::jsonb 等后缀。
func cutDefaultExpression(after string) string {
	cut := len(after)
	for _, terminator := range []string{" NOT NULL", " PRIMARY KEY", " CONSTRAINT ", " CHECK ", " GENERATED ", " UNIQUE ", " REFERENCES "} {
		if idx := strings.Index(after, terminator); idx >= 0 && idx < cut {
			cut = idx
		}
	}
	return canonicalSQLExpr(strings.TrimSpace(after[:cut]))
}

// parseBaselineSchema 解析基线 Up 段的全部 CREATE TABLE；任何未知 DDL 形态直接 Fatal（提示补解析器）。
func parseBaselineSchema(t *testing.T, upClean string) map[string]*parsedTableSchema {
	t.Helper()
	bodies := tableBodies(upClean)
	if len(bodies) != len(expectedTables) {
		t.Fatalf("DDL 解析到 %d 张表，期望 %d 张", len(bodies), len(expectedTables))
	}
	result := make(map[string]*parsedTableSchema, len(bodies))
	for table, body := range bodies {
		items := splitCreateTableItems(body)
		parsed := &parsedTableSchema{specs: make(map[string]columnSpec, len(items))}
		for _, item := range items {
			if pkCols, ok, err := parseSchemaTablePrimaryKey(item); err != nil {
				t.Fatalf("表 %q: %v", table, err)
			} else if ok {
				if len(parsed.pk) > 0 {
					t.Fatalf("表 %q 出现多个 PRIMARY KEY 定义", table)
				}
				parsed.pk = pkCols
				continue
			}
			if isTableLevelConstraintItem(item) {
				continue
			}
			name, spec, inlinePK, err := parseSchemaColumnItem(item)
			if err != nil {
				t.Fatalf("表 %q: %v", table, err)
			}
			if _, dup := parsed.specs[name]; dup {
				t.Fatalf("表 %q 列 %q 重复定义", table, name)
			}
			parsed.columns = append(parsed.columns, name)
			parsed.specs[name] = spec
			if inlinePK {
				if len(parsed.pk) > 0 {
					t.Fatalf("表 %q 内联 PRIMARY KEY 与表级主键冲突", table)
				}
				parsed.pk = []string{name}
			}
		}
		if len(parsed.pk) == 0 {
			t.Fatalf("表 %q 未解析到主键", table)
		}
		result[table] = parsed
	}
	return result
}

// mustSpecTables 是「必须逐列断言 spec」的 13 张改造/新增表（18 §4.1~4.4/4.12~4.13 与 §6 C1 范围）。
var mustSpecTables = []string{
	"users", "classes", "roster_batches", "roster_entries", "platforms",
	"spider_sync_statuses", "spider_refresh_jobs", "submit_logs",
	"user_solved_problems", "user_platform_daily_stats", "contest_calendar",
	"operation_logs", "system_configs",
}

// mapKeys 返回 map 的 key 集合（用于集合自检）。
func mapKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	return keys
}

// TestSchemaSpecExpectationsSelfCheck 防止漏表/漏列/写错表名：
// 期望表集合必须与基线表清单一一对应（36 表 PK、13 表逐列 spec），关键列必须在既有列清单内。
func TestSchemaSpecExpectationsSelfCheck(t *testing.T) {
	assertSameNameSet(t, "expectedPrimaryKeys 表集合", mapKeys(expectedPrimaryKeys), expectedTables)
	assertSameNameSet(t, "expectedColumnSpecs 表集合", mapKeys(expectedColumnSpecs), mustSpecTables)
	for table, cols := range expectedColumnSpecs {
		assertSameNameSet(t, "expectedColumnSpecs["+table+"] 列集合", mapKeys(cols), expectedTableColumns[table])
	}
	for table, cols := range expectedKeyColumnSpecs {
		if !slices.Contains(expectedTables, table) {
			t.Fatalf("expectedKeyColumnSpecs 含未知表 %q", table)
		}
		for col := range cols {
			if !slices.Contains(expectedTableColumns[table], col) {
				t.Fatalf("expectedKeyColumnSpecs[%s] 含未知列 %q", table, col)
			}
		}
	}
	if len(mustSpecTables) != 13 {
		t.Fatalf("mustSpecTables 应恰好 13 张改造/新增表，实际 %d", len(mustSpecTables))
	}
	for _, table := range mustSpecTables {
		if !slices.Contains(expectedTables, table) {
			t.Fatalf("mustSpecTables 含未知表 %q", table)
		}
		if _, ok := expectedColumnSpecs[table]; !ok {
			t.Fatalf("expectedColumnSpecs 缺少必须逐列断言的表 %q", table)
		}
	}
}

// TestPrimaryKeyComposition 36 张表逐个断言主键列组成（含复合主键，顺序即 DDL 列顺序）。
func TestPrimaryKeyComposition(t *testing.T) {
	_, res := loadBaseline(t)
	parsed := parseBaselineSchema(t, stripSQLComments(res.upSQL.String()))
	if len(parsed) != len(expectedTables) {
		t.Fatalf("解析到 %d 张表，期望 %d 张", len(parsed), len(expectedTables))
	}
	if len(expectedPrimaryKeys) != len(expectedTables) {
		t.Fatalf("expectedPrimaryKeys 应有 %d 张表，实际 %d", len(expectedTables), len(expectedPrimaryKeys))
	}
	for _, table := range expectedTables {
		want := expectedPrimaryKeys[table]
		if len(want) == 0 {
			t.Fatalf("expectedPrimaryKeys 缺少表 %q 的主键定义", table)
		}
		if got := parsed[table].pk; !slices.Equal(got, want) {
			t.Errorf("表 %q 主键组成不符: got=%v want=%v", table, got, want)
		}
		// 解析器覆盖度：每表解析出的列数必须与既有列名清单一致（防止漏解析某列后 PK 仍然“碰巧”对上）。
		if got := len(parsed[table].columns); got != len(expectedTableColumns[table]) {
			t.Errorf("表 %q DDL 解析列数 %d，期望 %d（解析器可能漏项）", table, got, len(expectedTableColumns[table]))
		}
	}
}

// TestColumnSpecs 断言 13 张改造/新增表的每一列（类型/可空/默认值/生成列）与基线 DDL 一致，
// 并抽样断言保留类表的关键列（JSONB/数组/部分唯一索引依赖列）。
func TestColumnSpecs(t *testing.T) {
	_, res := loadBaseline(t)
	parsed := parseBaselineSchema(t, stripSQLComments(res.upSQL.String()))

	for _, table := range mustSpecTables {
		wantCols := expectedColumnSpecs[table]
		if len(wantCols) == 0 {
			t.Fatalf("expectedColumnSpecs 缺少表 %q", table)
		}
		if got := parsed[table].columns; !slices.Equal(got, expectedTableColumns[table]) {
			t.Fatalf("表 %q 解析列顺序与 expectedTableColumns 不一致: got=%v want=%v", table, got, expectedTableColumns[table])
		}
		for _, col := range expectedTableColumns[table] {
			want, ok := wantCols[col]
			if !ok {
				t.Fatalf("expectedColumnSpecs[%s] 缺少列 %q", table, col)
			}
			got := parsed[table].specs[col]
			if got != want {
				t.Errorf("表 %q 列 %q spec 不符: got=%+v want=%+v", table, col, got, want)
			}
		}
	}

	for table, wantCols := range expectedKeyColumnSpecs {
		for col, want := range wantCols {
			got := parsed[table].specs[col]
			if got != want {
				t.Errorf("保留表 %q 关键列 %q spec 不符: got=%+v want=%+v", table, col, got, want)
			}
		}
	}
}

// TestSchemaParserRejectsUnknownDDL 保证解析器对未知 DDL 形态 fail-fast（不会静默当成合法列/主键）。
func TestSchemaParserRejectsUnknownDDL(t *testing.T) {
	for _, item := range []string{"", "col", "col          "} {
		if _, _, _, err := parseSchemaColumnItem(item); err == nil {
			t.Errorf("parseSchemaColumnItem(%q) 应返回错误", item)
		}
	}
	if _, _, err := parseSchemaTablePrimaryKey("PRIMARY KEY x"); err == nil {
		t.Error("parseSchemaTablePrimaryKey 对非法写法应返回错误")
	}
}
