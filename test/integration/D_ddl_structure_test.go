//go:build integration

package integration_test

// Group D — DDL structure assertions against the database built by migrate.
// Spec: 《数据长什么样》 (12 schemas, 44 tables + 2 ojdata read-model views, 19 intra-schema FKs),
// ADR-008:12 (no DB-side UUID generation), ADR-019 (no cross-domain views) narrowed by
// ADR-029 (ojdata read model = v_platform_totals / v_solved_problems),
// W0-05 review R-1~R-4 (4 redundant indexes removed) and 07:202/07:250 (CHECK + composite FK).

import (
	"strings"
	"testing"
)

// migratedDSN returns the DSN of the shared baseline database prepared in TestMain.
func migratedDSN(t *testing.T) string {
	t.Helper()
	if sharedDSN == "" {
		t.Fatalf("shared baseline database is not ready (TestMain must migrate it first)")
	}
	return sharedDSN
}

// sharedProbe lets newTestDatabase bind its cleanup to a decoy testing.T-like value.
// (newTestDatabase needs *testing.T only for Fatalf/t.Cleanup; a decoy keeps the
// shared database alive for the whole package run.)
type sharedProbe struct{ t *testing.T }

// businessSchemas is the fixed set from 07:13 / 07:45-58.
var businessSchemas = []string{"platform", "iam", "org", "team", "oj", "ojdata", "task", "culture", "content", "export", "ops"}

// TestSchemaSetExact covers 07:13「schema 数 12」: the set must match exactly.
func TestSchemaSetExact(t *testing.T) {
	conn := connect(t, migratedDSN(t))
	got := stringSet(t, conn, "SELECT nspname FROM pg_namespace WHERE nspname IN "+
		"('platform','iam','org','team','oj','ojdata','task','culture','content','export','ops','river')")
	want := append(append([]string{}, businessSchemas...), "river")
	for _, name := range want {
		if !got[name] {
			t.Errorf("schema %q missing (07:13)", name)
		}
	}
	if len(got) != len(want) {
		t.Errorf("schema set = %v, want exactly %v", got, want)
	}
	// A reporting/audit schema would be a W0-05 "只减不增" violation (《测试怎么做》:123).
	for _, forbidden := range []string{"reporting", "audit", "analytics"} {
		if got[forbidden] {
			t.Errorf("unexpected extra schema %q (《测试怎么做》 只减不增)", forbidden)
		}
	}
}

// TestBusinessTableCount covers 07:14「44 业务表 + 2 视图」and the per-schema distribution.
func TestBusinessTableCount(t *testing.T) {
	conn := connect(t, migratedDSN(t))
	total := scalarInt(t, conn, "SELECT count(*) FROM pg_tables WHERE schemaname = ANY($1)", businessSchemas)
	if total != 44 {
		t.Fatalf("business table count = %d, want 44 (07:14：00006 新增 oj.source_health)", total)
	}
	wantDistribution := map[string]int{
		"platform": 2, "iam": 1, "org": 4, "team": 3, "oj": 8, "ojdata": 8,
		"task": 5, "culture": 5, "content": 5, "export": 1, "ops": 2,
	}
	for schema, want := range wantDistribution {
		got := scalarInt(t, conn, "SELECT count(*) FROM pg_tables WHERE schemaname = $1", schema)
		if got != want {
			t.Errorf("schema %s has %d tables, want %d (07:51-57)", schema, got, want)
		}
	}
}

// TestOnlyDomainReadModelViews covers ADR-029 (收窄 ADR-019 决定第 1 条为「不建跨域只读视图」):
// the only allowed views are ojdata.v_platform_totals / ojdata.v_solved_problems, and their
// column sets are the 《统计怎么算》 read model (no derived-table columns may sneak back in).
func TestOnlyDomainReadModelViews(t *testing.T) {
	conn := connect(t, migratedDSN(t))
	got := stringSet(t, conn, "SELECT schemaname || '.' || viewname FROM pg_views WHERE schemaname = ANY($1)", businessSchemas)
	want := map[string][]string{
		"ojdata.v_platform_totals": {"ac_submits", "platform", "solved", "submits", "user_id"},
		"ojdata.v_solved_problems": {"first_ac_at", "platform", "problem_key", "problem_name", "user_id"},
	}
	for name, columns := range want {
		if !got[name] {
			t.Errorf("view %q missing; ADR-029 allows exactly the two ojdata read-model views", name)
			continue
		}
		actual := stringSet(t, conn, "SELECT column_name FROM information_schema.columns WHERE table_schema = 'ojdata' AND table_name = $1", strings.TrimPrefix(name, "ojdata."))
		for _, column := range columns {
			if !actual[column] {
				t.Errorf("%s missing column %q (《统计怎么算》)", name, column)
			}
		}
		if len(actual) != len(columns) {
			t.Errorf("%s columns = %v, want exactly %v (《统计怎么算》)", name, actual, columns)
		}
	}
	if len(got) != len(want) {
		t.Fatalf("views found %v, want exactly %v (ADR-029；跨域只读视图仍禁止)", got, want)
	}
}

// TestForeignKeyCountAndNoCrossSchema covers 06 W0-05「无跨 schema FK」/ 《数据长什么样》
func TestForeignKeyCountAndNoCrossSchema(t *testing.T) {
	conn := connect(t, migratedDSN(t))
	crossSchema := scalarInt(t, conn, `
		SELECT count(*)
		FROM pg_constraint c
		JOIN pg_class t ON t.oid = c.conrelid
		JOIN pg_namespace n ON n.oid = t.relnamespace
		JOIN pg_class rt ON rt.oid = c.confrelid
		JOIN pg_namespace rn ON rn.oid = rt.relnamespace
		WHERE c.contype = 'f' AND n.nspname <> rn.nspname`)
	if crossSchema != 0 {
		t.Fatalf("cross-schema foreign keys = %d, want 0 (06 W0-05 验收)", crossSchema)
	}
	totalFK := scalarInt(t, conn, `
		SELECT count(*)
		FROM pg_constraint c
		JOIN pg_class t ON t.oid = c.conrelid
		JOIN pg_namespace n ON n.oid = t.relnamespace
		WHERE c.contype = 'f' AND n.nspname = ANY($1)`, businessSchemas)
	if totalFK != 19 {
		t.Fatalf("intra-schema foreign key count = %d, want 19 (W0-05 评审结论)", totalFK)
	}
}

// TestRemovedRedundantIndexesStayRemoved covers W0-05 rev3 M1: the four indexes deleted
// after review must not come back, while their replacement unique indexes stay.
func TestRemovedRedundantIndexesStayRemoved(t *testing.T) {
	conn := connect(t, migratedDSN(t))
	removed := []string{
		"idx_users_deleted_at",
		"idx_team_members_user",
		"idx_roster_entries_batch",
		"idx_solved_problems_user",
	}
	for _, name := range removed {
		// Remove any schema qualification so the comparison is by index name.
		found := scalarInt(t, conn, "SELECT count(*) FROM pg_indexes WHERE schemaname = ANY($1) AND indexname = $2", businessSchemas, name)
		if found != 0 {
			t.Errorf("index %q still exists; it was removed in W0-05 rev3 (M1)", name)
		}
	}
	kept := []string{"uq_team_members_user", "idx_students_admin_class", "idx_students_elective_class", "idx_roster_imports_created", "idx_submissions_user_platform_ac", "idx_users_role_status"}
	for _, name := range kept {
		found := scalarInt(t, conn, "SELECT count(*) FROM pg_indexes WHERE schemaname = ANY($1) AND indexname = $2", businessSchemas, name)
		if found == 0 {
			t.Errorf("index %q is missing but must be kept — the deletion went too far", name)
		}
	}
	// 00005 : 任务判定 / 成就 / 导出点查用 AC 部分索引（partial WHERE verdict='AC'）。
	var definition string
	if err := conn.QueryRow(t.Context(), "SELECT indexdef FROM pg_indexes WHERE schemaname = 'ojdata' AND indexname = 'idx_submissions_user_platform_ac'").Scan(&definition); err != nil {
		t.Fatalf("read idx_submissions_user_platform_ac: %v", err)
	}
	if !strings.Contains(definition, "(user_id, platform, problem_key)") {
		t.Errorf("idx_submissions_user_platform_ac columns = %q, want (user_id, platform, problem_key) (00005 )", definition)
	}
	if !strings.Contains(definition, "WHERE") || !strings.Contains(definition, "verdict") || !strings.Contains(definition, "'AC'") {
		t.Errorf("idx_submissions_user_platform_ac must be partial WHERE verdict='AC', got %q (00005 )", definition)
	}
}

// TestRosterTablesReplaced covers 《数据长什么样》: the batch/entry pair is gone, students and
// roster_imports took their place, and memberships no longer carries source_batch_id.
func TestRosterTablesReplaced(t *testing.T) {
	conn := connect(t, migratedDSN(t))
	for _, table := range []string{"roster_batches", "roster_entries"} {
		if n := scalarInt(t, conn, "SELECT count(*) FROM pg_tables WHERE schemaname='org' AND tablename=$1", table); n != 0 {
			t.Errorf("org.%s still exists; it was replaced by org.students + org.roster_imports", table)
		}
	}
	for _, table := range []string{"students", "roster_imports"} {
		if n := scalarInt(t, conn, "SELECT count(*) FROM pg_tables WHERE schemaname='org' AND tablename=$1", table); n != 1 {
			t.Errorf("org.%s is missing", table)
		}
	}
	if n := scalarInt(t, conn, "SELECT count(*) FROM information_schema.columns WHERE table_schema='org' AND table_name='memberships' AND column_name='source_batch_id'"); n != 0 {
		t.Errorf("org.memberships.source_batch_id still exists")
	}
}

// TestUserEmailRemoved covers ADR-023: iam.users has no email column and no email
// index anymore (the value must not be retained anywhere).
func TestUserEmailRemoved(t *testing.T) {
	conn := connect(t, migratedDSN(t))
	columns := scalarInt(t, conn, "SELECT count(*) FROM information_schema.columns WHERE table_schema='iam' AND table_name='users' AND column_name='email'")
	if columns != 0 {
		t.Errorf("iam.users.email still exists; 邮箱列应已删除")
	}
	indexes := scalarInt(t, conn, "SELECT count(*) FROM pg_indexes WHERE schemaname='iam' AND indexname='uq_users_email_lower'")
	if indexes != 0 {
		t.Errorf("uq_users_email_lower still exists; 邮箱唯一索引应已删除")
	}
}

// TestPluginAuthorizationPlatformCheckIsSubset covers plugin_authorizations restricted
// to the plugin platforms (LUOGU, QOJ, ATCODER) — the server-scrape platforms keep
// their own CHECKs and must not have widened this one.
func TestPluginAuthorizationPlatformCheckIsSubset(t *testing.T) {
	conn := connect(t, migratedDSN(t))
	var definition string
	err := conn.QueryRow(t.Context(), `
		SELECT pg_get_constraintdef(c.oid)
		FROM pg_constraint c
		JOIN pg_class t ON t.oid = c.conrelid
		JOIN pg_namespace n ON n.oid = t.relnamespace
		WHERE n.nspname = 'oj' AND t.relname = 'plugin_authorizations'
		  AND c.contype = 'c' AND pg_get_constraintdef(c.oid) ILIKE '%platform%'`).Scan(&definition)
	if err != nil {
		t.Fatalf("read plugin_authorizations platform CHECK: %v", err)
	}
	if !strings.Contains(definition, "LUOGU") || !strings.Contains(definition, "QOJ") || !strings.Contains(definition, "ATCODER") {
		t.Fatalf("platform CHECK must allow LUOGU, QOJ and ATCODER, got %q", definition)
	}
	for _, wider := range []string{"CODEFORCES", "NOWCODER", "LEETCODE"} {
		if strings.Contains(definition, wider) {
			t.Fatalf("platform CHECK must stay a plugin-platform subset, but allows %s: %q", wider, definition)
		}
	}
}

// TestTaskChecksCompositeForeignKey covers 07:250: task_checks must be tied to its task
// via the composite FK (task_id, item_id) → task_items(task_id, id) ON DELETE CASCADE.
func TestTaskChecksCompositeForeignKey(t *testing.T) {
	conn := connect(t, migratedDSN(t))
	var definition string
	err := conn.QueryRow(t.Context(), `
		SELECT pg_get_constraintdef(c.oid)
		FROM pg_constraint c
		JOIN pg_class t ON t.oid = c.conrelid
		JOIN pg_namespace n ON n.oid = t.relnamespace
		WHERE n.nspname = 'task' AND t.relname = 'task_checks' AND c.contype = 'f'`).Scan(&definition)
	if err != nil {
		t.Fatalf("read task_checks FK: %v", err)
	}
	if !strings.Contains(definition, "FOREIGN KEY (task_id, item_id)") {
		t.Fatalf("task_checks FK must be the composite (task_id, item_id), got %q (07:250)", definition)
	}
	if !strings.Contains(definition, "REFERENCES task.task_items(task_id, id)") {
		t.Fatalf("task_checks FK must reference task.task_items(task_id, id), got %q (07:250)", definition)
	}
	if !strings.Contains(definition, "ON DELETE CASCADE") {
		t.Fatalf("task_checks FK must cascade, got %q (07:250)", definition)
	}
	// The referenced unique key must exist, otherwise the FK cannot be created at all.
	unique := scalarInt(t, conn, `
		SELECT count(*) FROM pg_constraint c
		JOIN pg_class t ON t.oid = c.conrelid
		JOIN pg_namespace n ON n.oid = t.relnamespace
		WHERE n.nspname = 'task' AND t.relname = 'task_items' AND c.contype = 'u'`)
	if unique == 0 {
		t.Fatalf("task_items has no UNIQUE constraint for the composite FK target (07:250)")
	}
}

// TestUUIDColumnsHaveNoDatabaseDefault covers ADR-008:12: UUIDv7 is app-generated, the
// database must not install extensions or default-generate ids.
func TestUUIDColumnsHaveNoDatabaseDefault(t *testing.T) {
	conn := connect(t, migratedDSN(t))
	withDefault := scalarInt(t, conn, `
		SELECT count(*)
		FROM pg_attrdef d
		JOIN pg_attribute a ON a.attrelid = d.adrelid AND a.attnum = d.adnum
		JOIN pg_type ty ON ty.oid = a.atttypid
		JOIN pg_class t ON t.oid = a.attrelid
		JOIN pg_namespace n ON n.oid = t.relnamespace
		WHERE ty.typname = 'uuid' AND n.nspname = ANY($1)`, businessSchemas)
	if withDefault != 0 {
		t.Fatalf("%d uuid columns carry a DEFAULT; ids must be generated by the app (ADR-008:12)", withDefault)
	}
	extensions := scalarInt(t, conn, "SELECT count(*) FROM pg_extension WHERE extname <> 'plpgsql'")
	if extensions != 0 {
		t.Fatalf("non-default extensions = %d, want 0 (ADR-008:12 不装扩展)", extensions)
	}
}
