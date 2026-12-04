package migrations

import (
	"io/fs"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/pressly/goose/v3"
)

// expectedTables 是第 1A 批单库 algo 基线（0001）必须建立的业务表（16 张）。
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

// expectedIndexes 覆盖 docs/05 要求的 0001 基线唯一约束、部分唯一索引与覆盖索引，以及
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

type migrationFile struct {
	version int64
	name    string
	body    string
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
		content, err := fs.ReadFile(FS, name)
		if err != nil {
			t.Fatalf("read embedded migration %s: %v", name, err)
		}
		files = append(files, migrationFile{
			version: version,
			name:    name,
			body:    string(content),
		})
	}
	sort.Slice(files, func(i, j int) bool {
		if files[i].version != files[j].version {
			return files[i].version < files[j].version
		}
		return files[i].name < files[j].name
	})
	return files
}

func loadMigrationByVersion(t *testing.T, version int64) migrationFile {
	t.Helper()
	for _, mf := range loadMigrations(t) {
		if mf.version == version {
			return mf
		}
	}
	t.Fatalf("migration version %d not found", version)
	return migrationFile{}
}

// TestEmbeddedMigrationVersions 验证 embed.FS 可加载，且全部迁移版本号从 1 起严格连续递增无重复。
func TestEmbeddedMigrationVersions(t *testing.T) {
	files := loadMigrations(t)
	if files[0].name != "0001_v2_schema.sql" {
		t.Fatalf("expected version 1 baseline to remain 0001_v2_schema.sql, got %s", files[0].name)
	}
	// 阶段 1 至少要有 0001 基线与 0002 汇总表迁移，避免以后误删 0002 时版本顺序断言仍然通过。
	if len(files) < 2 {
		t.Fatalf("expected at least 0001 baseline and 0002 platform stats migrations, got %d", len(files))
	}
	for i, mf := range files {
		want := int64(i + 1)
		if mf.version != want {
			t.Fatalf("migration %s: expected sequential version %d, got %d", mf.name, want, mf.version)
		}
	}
}

// TestMigrationAnnotations 验证每个迁移文件都有且仅有一对 Up/Down，且 StatementBegin/End 成对闭合。
func TestMigrationAnnotations(t *testing.T) {
	for _, mf := range loadMigrations(t) {
		res := scanAnnotations(t, mf.name, mf.body)
		if res.upCount != 1 {
			t.Fatalf("%s: expected exactly one '-- +goose Up', got %d", mf.name, res.upCount)
		}
		if res.downCount != 1 {
			t.Fatalf("%s: expected exactly one '-- +goose Down', got %d", mf.name, res.downCount)
		}
		if res.statementPairs == 0 {
			t.Fatalf("%s: expected at least one StatementBegin/StatementEnd pair, got 0", mf.name)
		}
		if strings.TrimSpace(res.upSQL.String()) == "" {
			t.Fatalf("%s: up section is empty", mf.name)
		}
		if strings.TrimSpace(res.downSQL.String()) == "" {
			t.Fatalf("%s: down section is empty", mf.name)
		}
		// 0007 按 spec §13.1 明确要求下线旧组模型（groups / group_invites），是唯一允许
		// 在 Up 段出现 DROP TABLE 的迁移；其它迁移一律禁止破坏性 DROP TABLE。
		allowedDrops, allowed := legacyGroupDropWhitelist[mf.name]
		for _, table := range droppedTables(res.upSQL.String()) {
			if !allowed || !slices.Contains(allowedDrops, table) {
				t.Fatalf("%s: up section must not drop table %q (only 0007 legacy group tables may be dropped)", mf.name, table)
			}
		}
	}
}

// legacyGroupDropWhitelist 记录唯一允许在 Up 段 DROP 的旧表（spec §13.1 旧组模型下线）。
var legacyGroupDropWhitelist = map[string][]string{
	"0007_org_classes_roster.sql": {"groups", "group_invites"},
}

// droppedTables 解析 Up 段里 DROP TABLE [IF EXISTS] <table> 语句的表名；
// 纯文本解析，供迁移约束测试使用（不连接数据库）。
func droppedTables(section string) []string {
	re := regexp.MustCompile(`(?i)DROP\s+TABLE\s+(?:IF\s+EXISTS\s+)?([a-z_][a-z0-9_]*)`)
	matches := re.FindAllStringSubmatch(section, -1)
	tables := make([]string, 0, len(matches))
	for _, match := range matches {
		tables = append(tables, strings.ToLower(match[1]))
	}
	return tables
}

// TestDollarQuotedBlocksWrapped 验证所有包含分号的 DO 匿名块都被 StatementBegin/End 包裹，
// 否则 goose 会按分号错误切分 SQL（0B 踩坑点）。
func TestDollarQuotedBlocksWrapped(t *testing.T) {
	for _, mf := range loadMigrations(t) {
		res := scanAnnotations(t, mf.name, mf.body)
		lines := strings.Split(mf.body, "\n")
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
				t.Fatalf("%s line %d: dollar-quoted block marker %q is not wrapped by StatementBegin/StatementEnd", mf.name, i+1, strings.TrimSpace(raw))
			}
		}
		if found == 0 {
			t.Fatalf("%s: expected at least one dollar-quoted DO block for schema post-check, got 0", mf.name)
		}
	}
}

// TestStatementEndFollowedByPlainLine 复刻 goose 的真实切分行为：StatementEnd 之后
// 缓冲区的语句要等到「下一行」才被 flush，若下一行又是 goose 注解就会被跳过，
// 导致两个 StatementBegin 块被合并成一条语句。因此要求 StatementEnd 后紧跟普通行。
func TestStatementEndFollowedByPlainLine(t *testing.T) {
	for _, mf := range loadMigrations(t) {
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
}

// TestSchemaInventoryComplete 保留 0001 基线完整清单断言：16 张表与 docs/05 要求的全部索引/约束都在 0001 Up 段出现。
func TestSchemaInventoryComplete(t *testing.T) {
	mf := loadMigrationByVersion(t, 1)
	res := scanAnnotations(t, mf.name, mf.body)
	up := res.upSQL.String()
	for _, table := range expectedTables {
		if !strings.Contains(up, "CREATE TABLE IF NOT EXISTS "+table+" ") {
			t.Errorf("0001 missing CREATE TABLE for %q", table)
		}
	}
	for _, index := range expectedIndexes {
		if !strings.Contains(up, index) {
			t.Errorf("0001 missing index/constraint %q", index)
		}
	}
	// operation_logs 必须带 service 列与两条按 service 过滤的索引。
	if !regexp.MustCompile(`service\s+VARCHAR\(32\) NOT NULL DEFAULT ''`).MatchString(up) {
		t.Error("0001 operation_logs.service column is missing or has an unexpected definition")
	}
	// Down 段必须按反序清理全部业务表。
	for _, table := range expectedTables {
		if !strings.Contains(res.downSQL.String(), "DROP TABLE IF EXISTS "+table+" ") {
			t.Errorf("0001 down section does not drop table %q", table)
		}
	}
}

// TestIDZeroGroupSeed 验证 0001 中 groups id=0 的「未分组」记录幂等播种存在。
func TestIDZeroGroupSeed(t *testing.T) {
	mf := loadMigrationByVersion(t, 1)
	res := scanAnnotations(t, mf.name, mf.body)
	if !strings.Contains(res.upSQL.String(), "ON CONFLICT (id) DO NOTHING") {
		t.Fatal("0001 groups id=0 seed must use ON CONFLICT (id) DO NOTHING")
	}
	if !strings.Contains(res.upSQL.String(), "VALUES (0, '未分组'") {
		t.Fatal("0001 groups id=0 seed row is missing")
	}
}

// platformCheckTargetTables 解析 0002 Up/Down 段中 target_tables 数组声明的表名，
// 用来确认「放宽/收窄 platform CHECK」的循环精确覆盖同样 5 张表，不漏表。
func platformCheckTargetTables(t *testing.T, label, section string) []string {
	t.Helper()
	match := regexp.MustCompile(`(?s)target_tables TEXT\[\] := ARRAY\[(.*?)\];`).FindStringSubmatch(section)
	if match == nil {
		t.Fatalf("%s: target_tables declaration not found", label)
	}
	names := regexp.MustCompile(`'([^']+)'`).FindAllStringSubmatch(match[1], -1)
	tables := make([]string, 0, len(names))
	for _, name := range names {
		tables = append(tables, name[1])
	}
	return tables
}

// TestMigration0002Inventory 验证 0002 增量迁移包含 LeetCode 约束放宽、双汇总表与断点列。
func TestMigration0002Inventory(t *testing.T) {
	mf := loadMigrationByVersion(t, 2)
	res := scanAnnotations(t, mf.name, mf.body)
	up := res.upSQL.String()
	down := res.downSQL.String()

	for _, mustContain := range []string{
		"'LeetCode'",
		"'platforms'",
		"'spider_sync_statuses'",
		"'submit_logs'",
		"'user_solved_problems'",
		"'contests'",
		"c.contype = 'c'",
		"array_length(c.conkey, 1) = 1",
		"a.attnum = c.conkey[1]",
		"a.attname = 'platform'",
		"NOT VALID",
		"VALIDATE CONSTRAINT",
		"client_sync_head_submit_id VARCHAR(64) NOT NULL DEFAULT ''",
		"CREATE TABLE IF NOT EXISTS user_platform_stats ",
		"CREATE TABLE IF NOT EXISTS user_platform_daily_stats ",
		"idx_platform_daily_stats_date_plat",
	} {
		if !strings.Contains(up, mustContain) {
			t.Errorf("0002 up section missing %q", mustContain)
		}
	}
	if strings.Contains(up, "ILIKE '%platform%'") || strings.Contains(down, "ILIKE '%platform%'") {
		t.Errorf("0002 must locate single-column platform CHECK via pg_constraint.conkey rather than broad ILIKE")
	}

	// ac_submits / recent_logs_source 必须是带约束的完整列定义，而不是只在注释里出现。
	for _, pattern := range []*regexp.Regexp{
		regexp.MustCompile(`ac_submits\s+INT\s+NOT NULL\s+DEFAULT 0\s+CHECK \(ac_submits >= 0\)`),
		regexp.MustCompile(`recent_logs_source\s+VARCHAR\(32\)\s+NOT NULL\s+DEFAULT ''`),
	} {
		if !pattern.MatchString(up) {
			t.Errorf("0002 up section missing column definition matching %q", pattern.String())
		}
	}

	// 后置 DO 校验：两张汇总表、断点列、ac_submits/recent_logs_source 与已 VALIDATE 的约束都要被显式检查。
	for _, mustContain := range []string{
		"RAISE EXCEPTION '0002 migration verification failed",
		"to_regclass('public.user_platform_stats')",
		"to_regclass('public.user_platform_daily_stats')",
		"information_schema.columns",
		"table_name = 'platforms'",
		"column_name = 'client_sync_head_submit_id'",
		"table_name = 'user_platform_stats'",
		"column_name = 'ac_submits'",
		"column_name = 'recent_logs_source'",
		"conname = 'ck_platforms_platform'",
		"convalidated = TRUE",
	} {
		if !strings.Contains(up, mustContain) {
			t.Errorf("0002 up section missing post-check assertion %q", mustContain)
		}
	}

	// Up/Down 的约束替换循环必须精确覆盖同样 5 张表，不得漏表。
	wantTables := []string{"platforms", "spider_sync_statuses", "submit_logs", "user_solved_problems", "contests"}
	if got := platformCheckTargetTables(t, "0002 Up", up); !slices.Equal(got, wantTables) {
		t.Errorf("0002 up target_tables = %v, want %v", got, wantTables)
	}

	for _, mustDrop := range []string{
		"DROP TABLE IF EXISTS user_platform_daily_stats ",
		"DROP TABLE IF EXISTS user_platform_stats ",
		"DROP COLUMN IF EXISTS client_sync_head_submit_id",
	} {
		if !strings.Contains(down, mustDrop) {
			t.Errorf("0002 down section missing %q", mustDrop)
		}
	}

	// Down 必须把 5 张表恢复成不含 LeetCode 的 5 平台约束，且同样走 NOT VALID + VALIDATE。
	if !strings.Contains(down, "CHECK (platform IN (''CodeForces'',''AtCoder'',''NowCoder'',''LuoGu'',''QOJ'')) NOT VALID") {
		t.Errorf("0002 down section must restore five-platform CHECK without LeetCode")
	}
	if got := platformCheckTargetTables(t, "0002 Down", down); !slices.Equal(got, wantTables) {
		t.Errorf("0002 down target_tables = %v, want %v", got, wantTables)
	}
}

// TestNoLegacyPerModuleMigrationFiles 防止再次出现旧版按模块拆分的 .up.sql/.down.sql 风格迁移文件。
func TestNoLegacyPerModuleMigrationFiles(t *testing.T) {
	entries, err := fs.ReadDir(FS, ".")
	if err != nil {
		t.Fatalf("read embedded migrations dir: %v", err)
	}
	versionedName := regexp.MustCompile(`^\d{4}_[a-z0-9_]+\.sql$`)
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasSuffix(name, ".up.sql") || strings.HasSuffix(name, ".down.sql") {
			t.Fatalf("legacy per-module migration file style is not allowed: %s", name)
		}
		if strings.HasSuffix(name, ".sql") && !versionedName.MatchString(name) {
			t.Fatalf("migration file name must follow NNNN_desc.sql convention: %s", name)
		}
	}
}

// TestMigration0003Inventory 验证 0003 把 feature_snapshots.source_hash 扩为 TEXT，并有后置校验与 Down 段。
func TestMigration0003Inventory(t *testing.T) {
	mf := loadMigrationByVersion(t, 3)
	res := scanAnnotations(t, mf.name, mf.body)
	up := res.upSQL.String()
	down := res.downSQL.String()

	for _, mustContain := range []string{
		"ALTER COLUMN source_hash TYPE TEXT",
		"feature_snapshots",
		"data_type = 'text'",
		"RAISE EXCEPTION",
	} {
		if !strings.Contains(up, mustContain) {
			t.Errorf("0003 up section missing %q", mustContain)
		}
	}
	if !strings.Contains(down, "ALTER COLUMN source_hash TYPE VARCHAR(128)") {
		t.Errorf("0003 down section must restore VARCHAR(128)")
	}
	if strings.Contains(up, "DROP TABLE") {
		t.Fatal("0003 up section must not contain destructive DROP TABLE")
	}
}

// TestMigration0004Inventory 验证 0004 是“角色编号互换”数据迁移：
// Up 在 1↔2 之间互换 users.role_id 与 operation_logs.operator_role，并有只含 0/1/2 的后置校验；
// Down 再互换回旧口径；迁移必须依赖 goose 默认事务，不得出现 NO TRANSACTION 注解。
func TestMigration0004Inventory(t *testing.T) {
	mf := loadMigrationByVersion(t, 4)
	res := scanAnnotations(t, mf.name, mf.body)
	up := res.upSQL.String()
	down := res.downSQL.String()

	swapUsers := []string{
		"UPDATE users",
		"CASE role_id",
		"WHEN 1 THEN 2",
		"WHEN 2 THEN 1",
		"ELSE role_id",
		"WHERE role_id IN (1, 2)",
	}
	swapOperationLogs := []string{
		"UPDATE operation_logs",
		"CASE operator_role",
		"WHEN 1 THEN 2",
		"WHEN 2 THEN 1",
		"ELSE operator_role",
		"WHERE operator_role IN (1, 2)",
	}
	swapStatements := append(append([]string{}, swapUsers...), swapOperationLogs...)

	for _, mustContain := range swapStatements {
		if !strings.Contains(up, mustContain) {
			t.Errorf("0004 up section missing %q", mustContain)
		}
	}
	// 后置校验：两张表的角色取值都不允许出现 0/1/2 之外的值。
	for _, mustContain := range []string{
		"role_id NOT IN (0, 1, 2)",
		"operator_role NOT IN (0, 1, 2)",
		"RAISE EXCEPTION",
	} {
		if !strings.Contains(up, mustContain) {
			t.Errorf("0004 up section missing post-check assertion %q", mustContain)
		}
	}

	// Up/Down 必须各含且仅含一次 1↔2 互换（漏表会留下错编号，重复互换会把数据换回去）。
	sections := []struct {
		name string
		sql  string
	}{
		{name: "up", sql: up},
		{name: "down", sql: down},
	}
	for _, section := range sections {
		for _, marker := range []string{"SET role_id = CASE role_id", "SET operator_role = CASE operator_role"} {
			if got := strings.Count(section.sql, marker); got != 1 {
				t.Errorf("0004 %s section must contain exactly one %q, got %d", section.name, marker, got)
			}
		}
	}
	// Down 必须同样按 CASE 把两张表互换回来（迁移可逆）。
	for _, mustContain := range swapStatements {
		if !strings.Contains(down, mustContain) {
			t.Errorf("0004 down section missing %q", mustContain)
		}
	}

	// 单事务：goose 默认把 SQL 迁移包在事务里，出现 NO TRANSACTION 注解会破坏 1↔2 互换的原子性。
	if strings.Contains(mf.body, "+goose NO TRANSACTION") {
		t.Fatal("0004 must rely on goose default transaction; NO TRANSACTION annotation is not allowed")
	}
	if strings.Contains(up, "DROP TABLE") {
		t.Fatal("0004 up section must not contain destructive DROP TABLE")
	}
}

// TestMigration0005Inventory 验证 0005 创建插件授权表、token 哈希唯一约束与三条查询索引，
// 并有后置校验（表/唯一约束/索引）与 Down 段；Up 段不得包含破坏性 DROP TABLE。
func TestMigration0005Inventory(t *testing.T) {
	mf := loadMigrationByVersion(t, 5)
	res := scanAnnotations(t, mf.name, mf.body)
	up := res.upSQL.String()
	down := res.downSQL.String()

	for _, mustContain := range []string{
		"CREATE TABLE IF NOT EXISTS plugin_authorizations (",
		"  user_id        BIGINT       NOT NULL,",
		"  provider       VARCHAR(16)  NOT NULL,",
		"  platform       VARCHAR(16)  NOT NULL,",
		"  oj_uid         VARCHAR(64)  NOT NULL DEFAULT '',",
		"  client_kind    VARCHAR(32)  NOT NULL DEFAULT '',",
		"  client_version VARCHAR(32)  NOT NULL DEFAULT '',",
		"  token_hash     VARCHAR(80)  NOT NULL UNIQUE,",
		"  risk_version   VARCHAR(32)  NOT NULL DEFAULT '',",
		"  scope          VARCHAR(64)  NOT NULL DEFAULT '',",
		"  accepted_at    TIMESTAMPTZ  NOT NULL DEFAULT NOW(),",
		"  expires_at     TIMESTAMPTZ  NOT NULL,",
		"  last_used_at   TIMESTAMPTZ,",
		"  revoked_at     TIMESTAMPTZ,",
		"idx_plugin_auth_user_provider",
		"idx_plugin_auth_expires_at",
		"idx_plugin_auth_revoked_at",
		"RAISE EXCEPTION '0005 migration verification failed",
		"to_regclass('public.plugin_authorizations')",
		"information_schema.columns",
		"c.contype = 'u'",
		"a.attname = 'token_hash'",
	} {
		if !strings.Contains(up, mustContain) {
			t.Errorf("0005 up section missing %q", mustContain)
		}
	}
	if !strings.Contains(down, "DROP TABLE IF EXISTS plugin_authorizations ") {
		t.Errorf("0005 down section must drop plugin_authorizations")
	}
	if strings.Contains(up, "DROP TABLE") {
		t.Fatal("0005 up section must not contain destructive DROP TABLE")
	}
}

// TestMigration0006Inventory 验证 0006 创建同步会话审计表、分页幂等回执表（复合主键+级联外键），
// 给 platforms 增加 client_sync_completed_at 列，并有后置校验与 Down 段；Up 段不得包含破坏性 DROP TABLE。
func TestMigration0006Inventory(t *testing.T) {
	mf := loadMigrationByVersion(t, 6)
	res := scanAnnotations(t, mf.name, mf.body)
	up := res.upSQL.String()
	down := res.downSQL.String()

	for _, mustContain := range []string{
		"CREATE TABLE IF NOT EXISTS client_sync_audits (",
		"CREATE TABLE IF NOT EXISTS client_sync_page_receipts (",
		"  retention_until   TIMESTAMPTZ NOT NULL,",
		"  processed_pages   INT         NOT NULL DEFAULT 0 CHECK (processed_pages >= 0),",
		"  inserted          INT         NOT NULL DEFAULT 0 CHECK (inserted >= 0),",
		"  session_id    VARCHAR(64) NOT NULL REFERENCES client_sync_audits(session_id) ON DELETE CASCADE,",
		"  response_json JSONB       NOT NULL,",
		"  PRIMARY KEY (session_id, restart, page)",
		"idx_client_sync_audits_retention",
		"idx_client_sync_audits_user_started",
		"idx_client_sync_audits_authorization",
		"ADD COLUMN IF NOT EXISTS client_sync_completed_at TIMESTAMPTZ;",
		"RAISE EXCEPTION '0006 migration verification failed",
		"to_regclass('public.client_sync_audits')",
		"to_regclass('public.client_sync_page_receipts')",
		"udt_name = 'jsonb'",
		"contype = 'p'",
		"contype = 'f'",
		"confdeltype = 'c'",
	} {
		if !strings.Contains(up, mustContain) {
			t.Errorf("0006 up section missing %q", mustContain)
		}
	}
	for _, mustDrop := range []string{
		"DROP TABLE IF EXISTS client_sync_page_receipts ",
		"DROP TABLE IF EXISTS client_sync_audits ",
		"DROP COLUMN IF EXISTS client_sync_completed_at",
	} {
		if !strings.Contains(down, mustDrop) {
			t.Errorf("0006 down section missing %q", mustDrop)
		}
	}
	if strings.Contains(up, "DROP TABLE") {
		t.Fatal("0006 up section must not contain destructive DROP TABLE")
	}
}

// TestMigration0007Inventory 验证 0007 建立班级/名单导入模型、放宽 role CHECK 到 0-3、
// 增加学号双列与班级外键，并按 spec §13.1 下线旧组模型（groups/group_invites/users.group_id）。
func TestMigration0007Inventory(t *testing.T) {
	mf := loadMigrationByVersion(t, 7)
	res := scanAnnotations(t, mf.name, mf.body)
	up := res.upSQL.String()
	down := res.downSQL.String()

	for _, mustContain := range []string{
		"CREATE TABLE IF NOT EXISTS classes (",
		"CREATE TABLE IF NOT EXISTS roster_batches (",
		"CREATE TABLE IF NOT EXISTS roster_entries (",
		"type            VARCHAR(16)  NOT NULL CHECK (type IN ('admin','elective'))",
		"kind         VARCHAR(16)  NOT NULL CHECK (kind IN ('admin','elective'))",
		"claim_status VARCHAR(16)  NOT NULL DEFAULT 'pending' CHECK (claim_status IN ('pending','claimed','left','absent'))",
		"ADD COLUMN IF NOT EXISTS student_id_7      VARCHAR(16)",
		"ADD COLUMN IF NOT EXISTS student_id_10     VARCHAR(16)",
		"ADD COLUMN IF NOT EXISTS class_id          BIGINT",
		"ADD COLUMN IF NOT EXISTS elective_class_id BIGINT",
		"ADD COLUMN IF NOT EXISTS status            VARCHAR(16) NOT NULL DEFAULT 'active'",
		"ADD COLUMN IF NOT EXISTS is_test           BOOLEAN     NOT NULL DEFAULT FALSE",
		"AND con.conkey[1] = (",
		"ck_users_role_id CHECK (role_id IN (0,1,2,3)) NOT VALID",
		"ALTER TABLE users VALIDATE CONSTRAINT ck_users_role_id;",
		"ck_users_student_ids_pair",
		"ck_users_student_id_7_format",
		"ck_users_student_id_10_format",
		"ck_users_student_ids_7to10",
		"ck_users_student_ids_10to7",
		"CHECK (student_id_7 IS NULL OR student_id_10 = '22' || substr(student_id_7,1,3) || '0' || substr(student_id_7,4,4)) NOT VALID",
		"fk_users_class",
		"fk_users_elective_class",
		"ON DELETE SET NULL NOT VALID",
		"uq_users_student_id_7",
		"uq_users_student_id_10",
		"idx_users_class_id ON users (class_id) WHERE deleted_at IS NULL",
		"idx_users_elective_class_id ON users (elective_class_id) WHERE deleted_at IS NULL",
		"ALTER TABLE users DROP COLUMN IF EXISTS group_id;",
		"DROP TABLE IF EXISTS group_invites CASCADE;",
		"DROP TABLE IF EXISTS groups CASCADE;",
		"RAISE EXCEPTION '0007 migration verification failed",
		"to_regclass('public.classes')",
		"to_regclass('public.roster_batches')",
		"to_regclass('public.roster_entries')",
		"table_name = 'users' AND column_name = 'student_id_10'",
		"conname = 'ck_users_role_id'",
		"convalidated = TRUE",
		"to_regclass('public.groups') IS NOT NULL",
		"users.group_id still exists",
	} {
		if !strings.Contains(up, mustContain) {
			t.Errorf("0007 up section missing %q", mustContain)
		}
	}

	// 旧组模型下线是本迁移唯一允许的 DROP TABLE，且只能删这两张表。
	if got := droppedTables(up); !slices.Equal(got, []string{"group_invites", "groups"}) {
		t.Errorf("0007 dropped tables = %v, want [group_invites groups]", got)
	}
	if !slices.Contains(legacyGroupDropWhitelist[mf.name], "groups") {
		t.Fatal("0007 旧组模型 DROP 未登记在 legacyGroupDropWhitelist")
	}

	// Down：恢复 role 0/1/2 约束前必须先把 role3 行降级，且重建旧组模型与 users.group_id。
	for _, mustContain := range []string{
		"UPDATE users SET role_id = 1 WHERE role_id = 3;",
		"ADD CONSTRAINT users_role_id_check CHECK (role_id IN (0,1,2))",
		"DROP INDEX IF EXISTS uq_users_student_id_7;",
		"DROP COLUMN IF EXISTS is_test;",
		"DROP COLUMN IF EXISTS student_id_7;",
		"CREATE TABLE IF NOT EXISTS groups (",
		"INSERT INTO groups (id, name, describe, avatar, owner_id, created_at, updated_at)",
		"ON CONFLICT (id) DO NOTHING",
		"ADD COLUMN IF NOT EXISTS group_id BIGINT NOT NULL DEFAULT 0 REFERENCES groups(id)",
		"CREATE TABLE IF NOT EXISTS group_invites (",
		"DROP TABLE IF EXISTS roster_entries CASCADE;",
		"DROP TABLE IF EXISTS roster_batches CASCADE;",
		"DROP TABLE IF EXISTS classes CASCADE;",
	} {
		if !strings.Contains(down, mustContain) {
			t.Errorf("0007 down section missing %q", mustContain)
		}
	}
}

// TestMigration0008Inventory 验证 0008 建立申请制团队三张表、一人一队唯一索引、
// active 队名唯一（表达式+部分索引）、组长索引与 pending 部分唯一索引，并有后置校验与 Down 段。
func TestMigration0008Inventory(t *testing.T) {
	mf := loadMigrationByVersion(t, 8)
	res := scanAnnotations(t, mf.name, mf.body)
	up := res.upSQL.String()
	down := res.downSQL.String()

	for _, mustContain := range []string{
		"CREATE TABLE IF NOT EXISTS teams (",
		"CREATE TABLE IF NOT EXISTS team_members (",
		"CREATE TABLE IF NOT EXISTS team_applications (",
		"leader_id    BIGINT       NOT NULL,",
		"status       VARCHAR(16)  NOT NULL DEFAULT 'active' CHECK (status IN ('active','disbanded'))",
		"CREATE UNIQUE INDEX IF NOT EXISTS uq_teams_name_active ON teams (LOWER(name)) WHERE status = 'active';",
		"CREATE INDEX IF NOT EXISTS idx_teams_leader ON teams (leader_id) WHERE status = 'active';",
		"PRIMARY KEY (team_id, user_id)",
		"CREATE UNIQUE INDEX IF NOT EXISTS uq_team_members_one_team ON team_members (user_id);",
		"viewed_by_applicant BOOLEAN     NOT NULL DEFAULT FALSE",
		"reviewer_id         BIGINT      NOT NULL DEFAULT 0",
		"CHECK (status IN ('pending','approved','rejected','cancelled'))",
		"CREATE UNIQUE INDEX IF NOT EXISTS uq_team_app_pending",
		"ON team_applications (team_id, user_id) WHERE status = 'pending';",
		"idx_team_apps_team_status",
		"idx_team_apps_user_unread",
		"RAISE EXCEPTION '0008 migration verification failed",
		"to_regclass('public.teams')",
		"to_regclass('public.team_members')",
		"to_regclass('public.team_applications')",
		"table_name = 'team_applications'",
		"column_name = 'viewed_by_applicant'",
		"conrelid = 'public.team_members'::regclass",
		"contype = 'p'",
		"indexname = 'uq_teams_name_active'",
		"indexname = 'idx_teams_leader'",
		"indexname = 'uq_team_members_one_team'",
		"indexname = 'uq_team_app_pending'",
	} {
		if !strings.Contains(up, mustContain) {
			t.Errorf("0008 up section missing %q", mustContain)
		}
	}

	// 团队迁移只建表/索引，不得在 Up 段做破坏性 DROP TABLE（旧组模型已在 0007 下线）。
	if got := droppedTables(up); len(got) != 0 {
		t.Errorf("0008 up section must not drop tables, got %v", got)
	}

	for _, mustDrop := range []string{
		"DROP TABLE IF EXISTS team_applications CASCADE;",
		"DROP TABLE IF EXISTS team_members CASCADE;",
		"DROP TABLE IF EXISTS teams CASCADE;",
	} {
		if !strings.Contains(down, mustDrop) {
			t.Errorf("0008 down section missing %q", mustDrop)
		}
	}

	if strings.Contains(mf.body, "+goose NO TRANSACTION") {
		t.Fatal("0008 must rely on goose default transaction")
	}
}

// TestMigration0009Inventory 验证 0009 建立任务五张表（tasks/task_items/task_targets/
// task_item_checks/task_snapshots）、三类 item 形态 CHECK、problem 平台白名单、
// (task_id,target_type,target_id) 唯一约束与人工确认主键，并有后置校验与 Down 段。
func TestMigration0009Inventory(t *testing.T) {
	mf := loadMigrationByVersion(t, 9)
	res := scanAnnotations(t, mf.name, mf.body)
	up := res.upSQL.String()
	down := res.downSQL.String()

	for _, mustContain := range []string{
		"CREATE TABLE IF NOT EXISTS tasks (",
		"CREATE TABLE IF NOT EXISTS task_items (",
		"CREATE TABLE IF NOT EXISTS task_targets (",
		"CREATE TABLE IF NOT EXISTS task_item_checks (",
		"CREATE TABLE IF NOT EXISTS task_snapshots (",
		"title        VARCHAR(200) NOT NULL CHECK (length(btrim(title)) BETWEEN 1 AND 200)",
		"creator_role INT          NOT NULL DEFAULT 0 CHECK (creator_role IN (0,1,2,3))",
		"status       VARCHAR(16)  NOT NULL DEFAULT 'active' CHECK (status IN ('active','archived'))",
		"CONSTRAINT ck_tasks_window CHECK (due_at > start_at)",
		"idx_tasks_creator_status",
		"idx_tasks_status_due",
		"item_type     VARCHAR(16)  NOT NULL CHECK (item_type IN ('problem','count','manual'))",
		"CONSTRAINT ck_task_items_shape CHECK (",
		"CONSTRAINT ck_task_items_problem_platform CHECK (",
		"platform IN ('CodeForces','AtCoder','NowCoder','LuoGu','QOJ')",
		"target_type VARCHAR(16) NOT NULL CHECK (target_type IN ('class','team','user'))",
		"CONSTRAINT uq_task_targets UNIQUE (task_id, target_type, target_id)",
		"idx_task_targets_lookup",
		"checked_by BIGINT       NOT NULL",
		"note       VARCHAR(200) NOT NULL DEFAULT ''",
		"PRIMARY KEY (item_id, user_id)",
		"payload    JSONB       NOT NULL",
		"RAISE EXCEPTION '0009 migration verification failed",
		"to_regclass('public.tasks')",
		"to_regclass('public.task_items')",
		"to_regclass('public.task_targets')",
		"to_regclass('public.task_item_checks')",
		"to_regclass('public.task_snapshots')",
		"conname = 'ck_task_items_shape'",
		"conname = 'ck_task_items_problem_platform'",
		"conname = 'uq_task_targets'",
		"conrelid = 'public.task_item_checks'::regclass",
		"column_name = 'payload'",
		"udt_name = 'jsonb'",
		"indexname = 'idx_task_targets_lookup'",
	} {
		if !strings.Contains(up, mustContain) {
			t.Errorf("0009 up section missing %q", mustContain)
		}
	}

	// 任务迁移只建表/索引，不得在 Up 段做破坏性 DROP TABLE。
	if got := droppedTables(up); len(got) != 0 {
		t.Errorf("0009 up section must not drop tables, got %v", got)
	}

	for _, mustDrop := range []string{
		"DROP TABLE IF EXISTS task_snapshots CASCADE;",
		"DROP TABLE IF EXISTS task_item_checks CASCADE;",
		"DROP TABLE IF EXISTS task_targets CASCADE;",
		"DROP TABLE IF EXISTS task_items CASCADE;",
		"DROP TABLE IF EXISTS tasks CASCADE;",
	} {
		if !strings.Contains(down, mustDrop) {
			t.Errorf("0009 down section missing %q", mustDrop)
		}
	}

	if strings.Contains(mf.body, "+goose NO TRANSACTION") {
		t.Fatal("0009 must rely on goose default transaction")
	}
}

// TestMigration0010Inventory 验证 0010 建立文化板块五张表（culture_assets/culture_articles/
// culture_likes/culture_favorites/culture_honors）、5 栏目与审核状态 CHECK、TEXT[] 标签列、
// BIGINT[] 成员列、点赞/收藏双列主键，并有后置校验与 Down 段。
func TestMigration0010Inventory(t *testing.T) {
	mf := loadMigrationByVersion(t, 10)
	res := scanAnnotations(t, mf.name, mf.body)
	up := res.upSQL.String()
	down := res.downSQL.String()

	for _, mustContain := range []string{
		"CREATE TABLE IF NOT EXISTS culture_assets (",
		"CREATE TABLE IF NOT EXISTS culture_articles (",
		"CREATE TABLE IF NOT EXISTS culture_likes (",
		"CREATE TABLE IF NOT EXISTS culture_favorites (",
		"CREATE TABLE IF NOT EXISTS culture_honors (",
		"mime          VARCHAR(64)  NOT NULL CHECK (mime IN ('image/jpeg','image/png','image/webp'))",
		"size_bytes    INT          NOT NULL CHECK (size_bytes > 0 AND size_bytes <= 2097152)",
		"CONSTRAINT uq_culture_assets_stored_name UNIQUE (stored_name)",
		"tags           TEXT[]       NOT NULL DEFAULT '{}'",
		"CONSTRAINT ck_culture_articles_category CHECK (category IN ('news','note','gallery','honor','club'))",
		"CONSTRAINT ck_culture_articles_status CHECK (status IN ('draft','pending','published','rejected','archived'))",
		"CONSTRAINT ck_culture_articles_published CHECK (status <> 'published' OR published_at IS NOT NULL)",
		"idx_culture_articles_list",
		"idx_culture_articles_review",
		"idx_culture_articles_author",
		"idx_culture_articles_pinned",
		"member_user_ids      BIGINT[]     NOT NULL DEFAULT '{}'",
		"PRIMARY KEY (article_id, user_id)",
		"REFERENCES culture_articles(id) ON DELETE CASCADE",
		"RAISE EXCEPTION '0010 migration verification failed",
		"to_regclass('public.culture_assets')",
		"to_regclass('public.culture_articles')",
		"to_regclass('public.culture_likes')",
		"to_regclass('public.culture_favorites')",
		"to_regclass('public.culture_honors')",
		"column_name = 'tags' AND udt_name = '_text'",
		"column_name = 'member_user_ids' AND udt_name = '_int8'",
		"conname = 'ck_culture_articles_category'",
		"conname = 'ck_culture_articles_status'",
		"conname = 'uq_culture_assets_stored_name'",
		"indexname = 'idx_culture_articles_list'",
		"indexname = 'idx_culture_articles_pinned'",
	} {
		if !strings.Contains(up, mustContain) {
			t.Errorf("0010 up section missing %q", mustContain)
		}
	}

	// 文化迁移只建表/索引，不得在 Up 段做破坏性 DROP TABLE。
	if got := droppedTables(up); len(got) != 0 {
		t.Errorf("0010 up section must not drop tables, got %v", got)
	}

	for _, mustDrop := range []string{
		"DROP TABLE IF EXISTS culture_honors CASCADE;",
		"DROP TABLE IF EXISTS culture_favorites CASCADE;",
		"DROP TABLE IF EXISTS culture_likes CASCADE;",
		"DROP TABLE IF EXISTS culture_articles CASCADE;",
		"DROP TABLE IF EXISTS culture_assets CASCADE;",
	} {
		if !strings.Contains(down, mustDrop) {
			t.Errorf("0010 down section missing %q", mustDrop)
		}
	}

	if strings.Contains(mf.body, "+goose NO TRANSACTION") {
		t.Fatal("0010 must rely on goose default transaction")
	}
}

// TestMigration0011Inventory 验证 0011 建立 B5 统计/排行榜辅助索引：
// submit_logs 的 AC 部分索引（Index Only Scan）、users 的榜单参与者部分覆盖索引，
// 并有 post-check DO 块与 Down 段；Up 段不得破坏性 DROP。
func TestMigration0011Inventory(t *testing.T) {
	mf := loadMigrationByVersion(t, 11)
	res := scanAnnotations(t, mf.name, mf.body)
	up := res.upSQL.String()
	down := res.downSQL.String()

	for _, mustContain := range []string{
		"CREATE INDEX IF NOT EXISTS idx_submit_logs_user_time_ac",
		"ON submit_logs (user_id, time DESC)",
		"INCLUDE (platform, problem_key)",
		"WHERE verdict = 'AC'",
		"CREATE INDEX IF NOT EXISTS idx_users_ranking_eligible",
		"ON users (id)",
		"INCLUDE (username, name, avatar, role_id, status, is_test, class_id, elective_class_id)",
		"WHERE deleted_at IS NULL AND role_id <> 3 AND is_test = FALSE AND status = 'active'",
		"RAISE EXCEPTION '0011 migration verification failed",
		"to_regclass('public.idx_submit_logs_user_time_ac')",
		"to_regclass('public.idx_users_ranking_eligible')",
		"indexname = 'idx_submit_logs_user_time_ac'",
		"indexname = 'idx_users_ranking_eligible'",
	} {
		if !strings.Contains(up, mustContain) {
			t.Errorf("0011 up section missing %q", mustContain)
		}
	}

	// 排行榜索引迁移只建索引，不得在 Up 段做破坏性 DROP。
	if got := droppedTables(up); len(got) != 0 {
		t.Errorf("0011 up section must not drop tables, got %v", got)
	}

	for _, mustDrop := range []string{
		"DROP INDEX IF EXISTS idx_users_ranking_eligible;",
		"DROP INDEX IF EXISTS idx_submit_logs_user_time_ac;",
	} {
		if !strings.Contains(down, mustDrop) {
			t.Errorf("0011 down section missing %q", mustDrop)
		}
	}

	if strings.Contains(mf.body, "+goose NO TRANSACTION") {
		t.Fatal("0011 must rely on goose default transaction")
	}
}
