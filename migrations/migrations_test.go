package migrations

import (
	"io/fs"
	"regexp"
	"strings"
	"testing"

	"github.com/pressly/goose/v3"
)

// expectedTables 是第 1A 批单库 algo 基线必须建立的业务表（16 张）。
var expectedTables = []string{
	"groups",
	"users",
	"group_invites",
	"direct_message_threads",
	"direct_messages",
	"system_configs",
	"platforms",
	"spider_sync_statuses",
	"spider_refresh_jobs",
	"submit_logs",
	"user_solved_problems",
	"contests",
	"contest_participations",
	"bulletins",
	"feature_snapshots",
	"operation_logs",
}

// expectedIndexes 覆盖 docs/05 要求的唯一约束、部分唯一索引与覆盖索引，以及
// operation_logs 合并后按 service 过滤的两条新索引。
var expectedIndexes = []string{
	"idx_groups_deleted_at",
	"idx_users_deleted_at",
	"idx_users_group_id",
	"uq_users_username_active",
	"idx_group_invites_deleted_at",
	"idx_group_invites_invitee_status",
	"uq_group_invites_pending",
	"uq_dm_threads_pair_key",
	"idx_dm_threads_user_a",
	"idx_dm_threads_user_b",
	"idx_dm_thread_id_desc",
	"idx_dm_receiver_unread",
	"uq_system_configs_key",
	"uq_platforms_user_platform",
	"uq_platforms_platform_username",
	"uq_spider_sync_user_platform",
	"fk_spider_sync_platform",
	"idx_spider_jobs_user_updated",
	"idx_spider_jobs_status_updated",
	"uq_spider_jobs_active",
	"uq_submit_logs_user_platform_submit",
	"idx_submit_logs_user_time",
	"idx_submit_logs_time",
	"idx_submit_logs_contest_matrix",
	"idx_solved_user_plat_first_ac",
	"idx_solved_user_first_ac",
	"uq_contests_platform_contest_id",
	"idx_contests_time_desc",
	"idx_contests_plat_time_desc",
	"idx_contest_part_user",
	"idx_bulletins_pin_created",
	"uq_feature_snapshot_user_kind",
	"idx_feature_snapshots_kind_gen",
	"idx_oplogs_service_action_created",
	"idx_oplogs_service_created",
}

// scanResult 是自建注解扫描器的结果，镜像 goose 内部 sqlparser 的状态机语义。
type scanResult struct {
	upCount        int
	downCount      int
	statementPairs int
	upSQL          strings.Builder
	downSQL        strings.Builder
	// wrapped 保存被 StatementBegin/StatementEnd 包裹的行号区间（1-based，闭区间）。
	wrapped [][2]int
}

// scanAnnotations 按 goose 的规则解析迁移文件的注解（无用例，纯字符串处理，不依赖数据库）。
func scanAnnotations(t *testing.T, body string) *scanResult {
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
					t.Fatalf("line %d: duplicate '-- +goose Up' (state=%d)", lineNo, state)
				}
				state = stateUp
				res.upCount++
			case "Down":
				if state != stateUp && state != stateUpEnd {
					t.Fatalf("line %d: '-- +goose Down' must follow a complete Up section (state=%d)", lineNo, state)
				}
				state = stateDown
				res.downCount++
			case "StatementBegin":
				if state != stateUp && state != stateUpEnd && state != stateDown && state != stateDownEnd {
					t.Fatalf("line %d: StatementBegin outside Up/Down (state=%d)", lineNo, state)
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
					t.Fatalf("line %d: StatementEnd without StatementBegin (state=%d)", lineNo, state)
				}
				res.statementPairs++
				res.wrapped = append(res.wrapped, [2]int{beginLine, lineNo})
			default:
				t.Fatalf("line %d: unknown goose annotation %q", lineNo, annotation)
			}
			continue
		}
		switch state {
		case stateUp, stateUpEnd:
			res.upSQL.WriteString(raw)
			res.upSQL.WriteString("\n")
		case stateDown, stateDownEnd:
			res.downSQL.WriteString(raw)
			res.downSQL.WriteString("\n")
		}
	}
	switch state {
	case stateUpBegin, stateDownBegin:
		t.Fatalf("unclosed StatementBegin block starting at line %d", beginLine)
	}
	return res
}

func loadMigration(t *testing.T) (name, body string) {
	t.Helper()
	names, err := fs.Glob(FS, "*.sql")
	if err != nil {
		t.Fatalf("glob embedded migrations: %v", err)
	}
	if len(names) != 1 {
		t.Fatalf("expected exactly 1 embedded migration, got %v", names)
	}
	content, err := fs.ReadFile(FS, names[0])
	if err != nil {
		t.Fatalf("read embedded migration %s: %v", names[0], err)
	}
	return names[0], string(content)
}

// TestEmbeddedMigrationVersion 验证 embed.FS 可加载，且文件名符合 goose 版本号规范。
func TestEmbeddedMigrationVersion(t *testing.T) {
	name, _ := loadMigration(t)
	version, err := goose.NumericComponent(name)
	if err != nil {
		t.Fatalf("goose.NumericComponent(%q): %v", name, err)
	}
	if version != 1 {
		t.Fatalf("expected migration version 1, got %d", version)
	}
}

// TestMigrationAnnotations 验证 Up/Down 标记存在且有且仅有一对，StatementBegin/End 成对闭合。
func TestMigrationAnnotations(t *testing.T) {
	_, body := loadMigration(t)
	res := scanAnnotations(t, body)
	if res.upCount != 1 {
		t.Fatalf("expected exactly one '-- +goose Up', got %d", res.upCount)
	}
	if res.downCount != 1 {
		t.Fatalf("expected exactly one '-- +goose Down', got %d", res.downCount)
	}
	if res.statementPairs == 0 {
		t.Fatal("expected at least one StatementBegin/StatementEnd pair, got 0")
	}
	if strings.TrimSpace(res.upSQL.String()) == "" {
		t.Fatal("up section is empty")
	}
	if strings.TrimSpace(res.downSQL.String()) == "" {
		t.Fatal("down section is empty")
	}
}

// TestDollarQuotedBlocksWrapped 验证所有包含分号的 DO 匿名块都被 StatementBegin/End 包裹，
// 否则 goose 会按分号错误切分 SQL（0B 踩坑点）。
func TestDollarQuotedBlocksWrapped(t *testing.T) {
	_, body := loadMigration(t)
	res := scanAnnotations(t, body)
	lines := strings.Split(body, "\n")
	inWrapped := func(lineNo int) bool {
		for _, span := range res.wrapped {
			if lineNo >= span[0] && lineNo <= span[1] {
				return true
			}
		}
		return false
	}
	found := 0
	for i, raw := range lines {
		if !strings.Contains(raw, "$$") {
			continue
		}
		found++
		if !inWrapped(i + 1) {
			t.Fatalf("line %d: dollar-quoted block marker %q is not wrapped by StatementBegin/StatementEnd", i+1, strings.TrimSpace(raw))
		}
	}
	if found == 0 {
		t.Fatal("expected at least one dollar-quoted DO block for schema post-check, got 0")
	}
}

// TestStatementEndFollowedByPlainLine 复刻 goose 的真实切分行为：StatementEnd 之后
// 缓冲区的语句要等到「下一行」才被 flush，若下一行又是 goose 注解就会被跳过，
// 导致两个 StatementBegin 块被合并成一条语句。因此要求 StatementEnd 后紧跟普通行。
func TestStatementEndFollowedByPlainLine(t *testing.T) {
	_, body := loadMigration(t)
	lines := strings.Split(body, "\n")
	for i, raw := range lines {
		if strings.TrimSpace(raw) != "-- +goose StatementEnd" {
			continue
		}
		if i+1 >= len(lines) {
			continue
		}
		if strings.Contains(lines[i+1], "+goose") {
			t.Fatalf("line %d: StatementEnd must be followed by a plain line, got goose annotation %q", i+1, strings.TrimSpace(lines[i+1]))
		}
	}
}

// TestSchemaInventoryComplete 验证 16 张表与 docs/05 要求的全部索引/约束都在 Up 段出现。
func TestSchemaInventoryComplete(t *testing.T) {
	_, body := loadMigration(t)
	res := scanAnnotations(t, body)
	up := res.upSQL.String()
	for _, table := range expectedTables {
		if !strings.Contains(up, "CREATE TABLE IF NOT EXISTS "+table+" ") {
			t.Errorf("missing CREATE TABLE for %q", table)
		}
	}
	for _, index := range expectedIndexes {
		if !strings.Contains(up, index) {
			t.Errorf("missing index/constraint %q", index)
		}
	}
	// operation_logs 必须带 service 列与两条按 service 过滤的索引。
	if !regexp.MustCompile(`service\s+VARCHAR\(32\) NOT NULL DEFAULT ''`).MatchString(up) {
		t.Error("operation_logs.service column is missing or has an unexpected definition")
	}
	// Down 段必须按反序清理全部业务表。
	for _, table := range expectedTables {
		if !strings.Contains(res.downSQL.String(), "DROP TABLE IF EXISTS "+table+" ") {
			t.Errorf("down section does not drop table %q", table)
		}
	}
	// 基线迁移不允许出现破坏性重建（DROP 只允许出现在 Down 段之外的注释中）。
	if idx := strings.Index(up, "DROP TABLE"); idx >= 0 {
		t.Errorf("up section must not contain destructive DROP TABLE (found at offset %d)", idx)
	}
}

// TestIDZeroGroupSeed 验证 groups id=0 的「未分组」记录幂等播种存在。
func TestIDZeroGroupSeed(t *testing.T) {
	_, body := loadMigration(t)
	res := scanAnnotations(t, body)
	if !strings.Contains(res.upSQL.String(), "ON CONFLICT (id) DO NOTHING") {
		t.Fatal("groups id=0 seed must use ON CONFLICT (id) DO NOTHING")
	}
	if !strings.Contains(res.upSQL.String(), "VALUES (0, '未分组'") {
		t.Fatal("groups id=0 seed row is missing")
	}
}

// TestSingleSQLFile 防止再次出现按模块拆分的第二套迁移目录/文件。
func TestSingleSQLFile(t *testing.T) {
	entries, err := fs.ReadDir(FS, ".")
	if err != nil {
		t.Fatalf("read embedded migrations dir: %v", err)
	}
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".sql") && entry.Name() != "0001_v2_schema.sql" {
			t.Fatalf("unexpected extra migration file: %s", entry.Name())
		}
		if strings.HasSuffix(entry.Name(), ".up.sql") || strings.HasSuffix(entry.Name(), ".down.sql") {
			t.Fatalf("legacy per-module migration file style is not allowed: %s", entry.Name())
		}
	}
}
