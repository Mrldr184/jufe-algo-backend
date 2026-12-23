package w5_test

// 运维域（ADM/OPS）独立测试：从 《部署与运维》、《数据长什么样》 与 private.yaml 的
// operation-logs/system-configs 段推导。覆盖 ADMIN 权限、操作日志过滤/游标/
// detail 原样返回、配置 upsert 与结构校验、LIST 不回显 value、审计不记 value，
// 以及审计 Writer 的最终脱敏兜底（ADR-009）。

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"jufe-algo/internal/platform/audit"
)

// insertOperationLog seeds one ops.operation_logs row directly (fixture).
func insertOperationLog(t *testing.T, s *w5Stack, actorID *uuid.UUID, actorName, action, targetType, targetID string,
	detail map[string]any, createdAt time.Time) uuid.UUID {
	t.Helper()
	id := uuid.New()
	raw, err := json.Marshal(detail)
	if err != nil {
		t.Fatalf("marshal log detail: %v", err)
	}
	if _, err := s.Pool.Exec(context.Background(),
		"INSERT INTO ops.operation_logs (id, actor_id, actor_name, action, target_type, target_id, detail, created_at) "+
			"VALUES ($1, $2, $3, $4, $5, $6, $7, $8)",
		id, actorID, actorName, action, targetType, targetID, raw, createdAt); err != nil {
		t.Fatalf("seed operation log: %v", err)
	}
	return id
}

// TestADMOperationLogs covers private.yaml getOperationLogs: ADMIN only, stable
// filters, cursor/range validation, descending order and verbatim detail.
func TestADMOperationLogs(t *testing.T) {
	s := newW5Stack(t)
	admin := s.seedUser(t, "ADMIN", "审计管理员", "adm_log_admin", nil)
	adminID := admin.String()
	student := s.seedUser(t, "STUDENT", "普通学生", "adm_log_student", nil).String()
	assistant := s.seedUser(t, "ASSISTANT", "普通助教", "adm_log_assistant", nil).String()
	otherActor := uuid.New()

	// 非 ADMIN 一律 403（不泄露日志内容/存在性）。
	requireProblem(t, s.get(t, "/api/operation-logs", student), http.StatusForbidden, "PERMISSION_DENIED")
	requireProblem(t, s.get(t, "/api/operation-logs", assistant), http.StatusForbidden, "PERMISSION_DENIED")

	// 非法游标 → 400 INVALID_ARGUMENT。
	requireProblem(t, s.get(t, "/api/operation-logs?cursor=not-a-cursor", adminID),
		http.StatusBadRequest, "INVALID_ARGUMENT")

	now := time.Now().UTC()
	oldest := insertOperationLog(t, s, &admin, "审计管理员", "test.action.one", "user", "u-1",
		map[string]any{"password": "raw-secret", "note": "ok"}, now.Add(-2*time.Hour))
	middle := insertOperationLog(t, s, &otherActor, "其他操作者", "test.action.two", "class", "c-1",
		map[string]any{"a": float64(1)}, now.Add(-time.Hour))
	newest := insertOperationLog(t, s, &admin, "审计管理员", "test.action.one", "user", "u-2",
		map[string]any{"x": "y"}, now.Add(-30*time.Minute))

	// 按 action 精确过滤，排序 created_at DESC。
	byAction := s.get(t, "/api/operation-logs?action=test.action.one", adminID)
	requireStatus(t, byAction, http.StatusOK)
	page := decodeMap(t, byAction)
	items, _ := page["items"].([]any)
	if len(items) != 2 {
		t.Fatalf("action filter items = %d, want 2: %s", len(items), byAction.Body)
	}
	first := items[0].(map[string]any)
	second := items[1].(map[string]any)
	if first["id"] != newest.String() || second["id"] != oldest.String() {
		t.Fatalf("action filter order = %v then %v, want created_at DESC", first["id"], second["id"])
	}
	if page["next"] != nil {
		t.Fatalf("full page should not advertise next: %v", page["next"])
	}

	// target_type / target_id / actor_id 过滤。
	byType := decodeMap(t, s.get(t, "/api/operation-logs?target_type=class", adminID))
	if typeItems, _ := byType["items"].([]any); len(typeItems) != 1 || typeItems[0].(map[string]any)["id"] != middle.String() {
		t.Fatalf("target_type filter = %s", byType)
	}
	byTarget := decodeMap(t, s.get(t, "/api/operation-logs?target_id=u-1", adminID))
	if targetItems, _ := byTarget["items"].([]any); len(targetItems) != 1 {
		t.Fatalf("target_id filter = %s", byTarget)
	}
	byActor := decodeMap(t, s.get(t, "/api/operation-logs?actor_id="+otherActor.String(), adminID))
	if actorItems, _ := byActor["items"].([]any); len(actorItems) != 1 || actorItems[0].(map[string]any)["id"] != middle.String() {
		t.Fatalf("actor_id filter = %s", byActor)
	}

	// from/to 是左闭右开；from >= to → 400。
	from := now.Add(-90 * time.Minute).Format(time.RFC3339)
	to := now.Format(time.RFC3339)
	inRange := decodeMap(t, s.get(t, "/api/operation-logs?from="+url.QueryEscape(from)+"&to="+url.QueryEscape(to), adminID))
	if rangeItems, _ := inRange["items"].([]any); len(rangeItems) != 2 {
		t.Fatalf("from/to filter items = %d, want 2 (middle+newest): %s", len(rangeItems), inRange)
	}
	requireProblem(t, s.get(t, "/api/operation-logs?from="+url.QueryEscape(to)+"&to="+url.QueryEscape(from), adminID),
		http.StatusBadRequest, "INVALID_ARGUMENT")

	// 所有条目都在范围外 → 空数组而非 null。
	outOfRange := decodeMap(t, s.get(t, "/api/operation-logs?from="+url.QueryEscape(now.Add(time.Hour).Format(time.RFC3339)), adminID))
	if rangeItems, ok := outOfRange["items"].([]any); !ok || len(rangeItems) != 0 {
		t.Fatalf("out-of-range items = %v, want []", outOfRange["items"])
	}

	// detail 原样返回、不二次加工（此处直接落库的敏感键也原样读出）。
	rawDetail := s.get(t, "/api/operation-logs?target_id=u-1", adminID)
	rawPage := decodeMap(t, rawDetail)
	rawItems, _ := rawPage["items"].([]any)
	detail, _ := rawItems[0].(map[string]any)["detail"].(map[string]any)
	if detail["password"] != "raw-secret" || detail["note"] != "ok" {
		t.Fatalf("detail = %v, want verbatim stored JSON", detail)
	}

	// user 目标补 target_name；actor 姓名/用户名筛选与旧 actor_id 兼容并取交集。
	insertOperationLog(t, s, &admin, "审计管理员", "iam.profile.update", "user", student,
		map[string]any{}, now.Add(-3*time.Hour))
	byUserTarget := decodeMap(t, s.get(t, "/api/operation-logs?target_id="+student, adminID))
	targetItems, _ := byUserTarget["items"].([]any)
	if len(targetItems) != 1 {
		t.Fatalf("user target items = %v, want 1", byUserTarget["items"])
	}
	targetRow := targetItems[0].(map[string]any)
	if targetRow["target_name"] != "普通学生" || targetRow["actor_name"] != "审计管理员" {
		t.Fatalf("user target row = %v, want target_name 普通学生 and actor_name snapshot", targetRow)
	}
	byActorName := decodeMap(t, s.get(t, "/api/operation-logs?actor="+url.QueryEscape("审计管理员"), adminID))
	nameItems, _ := byActorName["items"].([]any)
	if len(nameItems) == 0 {
		t.Fatalf("actor name filter returned no rows: %v", byActorName)
	}
	for _, raw := range nameItems {
		if raw.(map[string]any)["actor_id"] != adminID {
			t.Fatalf("actor name filter leaked row: %v", raw)
		}
	}
	byActorUsername := decodeMap(t, s.get(t, "/api/operation-logs?actor=adm_log_admin", adminID))
	if usernameItems, _ := byActorUsername["items"].([]any); len(usernameItems) != len(nameItems) {
		t.Fatalf("actor username filter items = %d, want %d", len(usernameItems), len(nameItems))
	}
	intersect := decodeMap(t, s.get(t, "/api/operation-logs?actor=adm_log_admin&actor_id="+otherActor.String(), adminID))
	if intersectItems, _ := intersect["items"].([]any); len(intersectItems) != 0 {
		t.Fatalf("actor keyword + actor_id intersection = %v, want empty", intersect["items"])
	}
	requireProblem(t, s.get(t, "/api/operation-logs?actor="+strings.Repeat("a", 65), adminID),
		http.StatusBadRequest, "INVALID_ARGUMENT")
}

// TestADMSystemConfigs covers private.yaml system-configs: LIST omits value, GET
// unknown key is 404, PATCH is an upsert with per-key structure validation, one
// audit row per write without the value, and non-admin is 403 before key lookup.
func TestADMSystemConfigs(t *testing.T) {
	s := newW5Stack(t)
	admin := s.seedUser(t, "ADMIN", "配置管理员", "adm_cfg_admin", nil)
	adminID := admin.String()
	student := s.seedUser(t, "STUDENT", "配置学生", "adm_cfg_student", nil).String()

	// 非 ADMIN：先判权限，未知键也返回 403（不泄露存在性）。
	requireProblem(t, s.get(t, "/api/system-configs/never.set.key", student), http.StatusForbidden, "PERMISSION_DENIED")
	requireProblem(t, s.doJSON(t, http.MethodPatch, "/api/system-configs/never.set.key", student,
		map[string]any{"value": map[string]any{"x": "y"}}), http.StatusForbidden, "PERMISSION_DENIED")
	requireProblem(t, s.get(t, "/api/system-configs", student), http.StatusForbidden, "PERMISSION_DENIED")

	// 未知键 GET → 404；PATCH 未知键 → upsert 200。
	requireProblem(t, s.get(t, "/api/system-configs/feature.demo.flag", adminID), http.StatusNotFound, "NOT_FOUND")
	patch := s.doJSON(t, http.MethodPatch, "/api/system-configs/feature.demo.flag", adminID,
		map[string]any{"value": map[string]any{"enabled": true, "ratio": 0.5}})
	requireStatus(t, patch, http.StatusOK)
	patchBody := decodeMap(t, patch)
	if patchBody["key"] != "feature.demo.flag" || patchBody["value"].(map[string]any)["enabled"] != true {
		t.Fatalf("upsert result = %v", patchBody)
	}
	read := decodeMap(t, s.get(t, "/api/system-configs/feature.demo.flag", adminID))
	if read["value"].(map[string]any)["enabled"] != true {
		t.Fatalf("stored value = %v, want enabled=true", read["value"])
	}
	if read["updated_by"] != adminID || read["updated_by_name"] != "配置管理员" ||
		read["updated_by_username"] != "adm_cfg_admin" {
		t.Fatalf("config updater identity = %v/%v/%v, want admin id/配置管理员/adm_cfg_admin",
			read["updated_by"], read["updated_by_name"], read["updated_by_username"])
	}

	// 整值替换（不是合并）：第二次 PATCH 后 ratio 消失。
	requireStatus(t, s.doJSON(t, http.MethodPatch, "/api/system-configs/feature.demo.flag", adminID,
		map[string]any{"value": map[string]any{"enabled": false}}), http.StatusOK)
	replaced := decodeMap(t, s.get(t, "/api/system-configs/feature.demo.flag", adminID))
	replacedValue := replaced["value"].(map[string]any)
	if replacedValue["enabled"] != false {
		t.Fatalf("replaced value = %v, want enabled=false", replacedValue)
	}
	if _, present := replacedValue["ratio"]; present {
		t.Fatalf("PATCH must replace the whole value, ratio survived: %v", replacedValue)
	}

	// LIST 是键摘要：JSON 级断言不含 value，且按 key 升序。
	requireStatus(t, s.doJSON(t, http.MethodPatch, "/api/system-configs/z.last.key", adminID,
		map[string]any{"value": map[string]any{}}), http.StatusOK)
	list := decodeJSON[[]map[string]any](t, s.get(t, "/api/system-configs", adminID))
	keys := make([]string, 0, len(list))
	for _, row := range list {
		if _, present := row["value"]; present {
			t.Fatalf("system-configs LIST leaked value: %v", row)
		}
		if _, present := row["key"]; !present {
			t.Fatalf("system-configs LIST row missing key: %v", row)
		}
		if row["key"] == "feature.demo.flag" && (row["updated_by_name"] != "配置管理员" ||
			row["updated_by_username"] != "adm_cfg_admin") {
			t.Fatalf("system-configs LIST row identity = %v, want 配置管理员/adm_cfg_admin", row)
		}
		keys = append(keys, row["key"].(string))
	}
	if len(keys) < 2 || keys[0] != "feature.demo.flag" || !sort.StringsAreSorted(keys) {
		t.Fatalf("config keys = %v, want key-ascending", keys)
	}

	// 教师邀请码结构校验：恰好 {salt,hash} 十六进制。
	invalidInvites := []map[string]any{
		{"salt": "abcd", "hash": "not-hex"},
		{"salt": "zz", "hash": strings.Repeat("a", 64)},
		{"salt": "abcd", "hash": strings.Repeat("a", 63)},
		{"salt": "abcd", "hash": strings.Repeat("a", 64), "extra": true},
	}
	for index, value := range invalidInvites {
		requireProblem(t, s.doJSON(t, http.MethodPatch, "/api/system-configs/register.invite_code.teacher", adminID,
			map[string]any{"value": value}), http.StatusUnprocessableEntity, "UNPROCESSABLE")
		_ = index
	}
	validInvite := map[string]any{"salt": "00112233", "hash": strings.Repeat("a", 64)}
	requireStatus(t, s.doJSON(t, http.MethodPatch, "/api/system-configs/register.invite_code.teacher", adminID,
		map[string]any{"value": validInvite}), http.StatusOK)

	// value 必须是 JSON 对象（标量 → 400）。
	requireProblem(t, s.doJSON(t, http.MethodPatch, "/api/system-configs/feature.demo.flag", adminID,
		map[string]any{"value": "not-an-object"}), http.StatusBadRequest, "INVALID_ARGUMENT")

	// 每次成功写入恰好 1 条审计：target_type=system_config、detail 只记 key/fields。
	if count := s.countRows(t, "SELECT count(*) FROM ops.operation_logs WHERE action = 'admin.system_config.update' AND target_id = 'feature.demo.flag'"); count != 2 {
		t.Fatalf("config audit rows = %d, want 2 (two successful writes)", count)
	}
	// 归因必须是真实操作者（A1 判据）：actor_id/name/role 精确匹配、request_id 非空。
	for _, row := range s.operationLogs(t, "admin.system_config.update", "feature.demo.flag") {
		requireAuditActor(t, row, "admin.system_config.update", adminID, "配置管理员", "ADMIN", "key", "fields")
	}
	var detailText string
	if err := s.Pool.QueryRow(context.Background(),
		"SELECT detail::text FROM ops.operation_logs WHERE action = 'admin.system_config.update' AND target_id = $1 ORDER BY created_at ASC LIMIT 1",
		"feature.demo.flag").Scan(&detailText); err != nil {
		t.Fatalf("read config audit detail: %v", err)
	}
	var detail map[string]any
	if err := json.Unmarshal([]byte(detailText), &detail); err != nil {
		t.Fatalf("decode config audit detail: %v", err)
	}
	if detail["key"] != "feature.demo.flag" {
		t.Fatalf("config audit detail = %v, want key", detail)
	}
	if _, leaked := detail["value"]; leaked {
		t.Fatalf("config audit detail must not record value: %v", detail)
	}
	fields, _ := detail["fields"].([]any)
	found := false
	for _, field := range fields {
		if field == "enabled" {
			found = true
		}
	}
	if !found {
		t.Fatalf("config audit fields = %v, want the patched field names only", detail["fields"])
	}

	// GET 单个配置返回 value（按 key 单独读取是允许的）。
	single := decodeMap(t, s.get(t, "/api/system-configs/register.invite_code.teacher", adminID))
	if single["value"].(map[string]any)["salt"] != "00112233" {
		t.Fatalf("single config value = %v", single["value"])
	}
}

// TestADMAuditMasking covers ADR-009 / 《导出》: the audit writer is the last
// line of defence and must persist sensitive keys and PII values as [REDACTED].
func TestADMAuditMasking(t *testing.T) {
	s := newW5Stack(t)
	raw := json.RawMessage("{\"password\":\"p@ss\",\"token\":\"tok-123\",\"student_id\":\"2202500001\",\"remark\":\"2202500001\",\"note\":\"keep\"}")
	if err := s.Adm.Writer.Write(context.Background(), audit.Entry{
		ActorName: "脱敏测试", Action: "test.mask", TargetType: "test", TargetID: "mask-1", Detail: raw,
	}); err != nil {
		t.Fatalf("write audit: %v", err)
	}

	var stored string
	if err := s.Pool.QueryRow(context.Background(),
		"SELECT detail::text FROM ops.operation_logs WHERE action = 'test.mask'").Scan(&stored); err != nil {
		t.Fatalf("read masked detail: %v", err)
	}
	var detail map[string]any
	if err := json.Unmarshal([]byte(stored), &detail); err != nil {
		t.Fatalf("decode masked detail: %v", err)
	}
	for _, key := range []string{"password", "token", "student_id", "remark"} {
		if detail[key] != "[REDACTED]" {
			t.Fatalf("masked detail[%q] = %v, want [REDACTED]; full=%v", key, detail[key], detail)
		}
	}
	if detail["note"] != "keep" {
		t.Fatalf("non-sensitive note = %v, want keep", detail["note"])
	}
	if strings.Contains(stored, "p@ss") || strings.Contains(stored, "tok-123") ||
		strings.Contains(stored, "2202500001") {
		t.Fatalf("sensitive value leaked into ops.operation_logs: %s", stored)
	}
}
