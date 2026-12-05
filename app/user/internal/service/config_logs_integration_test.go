//go:build integration

package service

// system_configs（v1：key 主键、无 id）与 operation_logs（detail JSONB）集成测试。
// 共享一次性容器，必须串行：go test -p 1 -tags=integration ...

import (
	"context"
	"encoding/json"
	"testing"

	"jufe-algo/app/user/internal/data/model"

	kerrors "github.com/go-kratos/kratos/v2/errors"
)

// TestSystemConfigsKeyPK 教师邀请码播种/读取/更新：key 即主键，同一 key 永远只有一行。
func TestSystemConfigsKeyPK(t *testing.T) {
	db := openIntegrationDB(t)
	svc := &AuthService{db: db}

	// 1) 启动播种：env 有值时插入一行。
	t.Setenv(teacherInviteCodeEnv, "INV-SEED")
	svc.initTeacherInviteCode()
	if got := svc.getTeacherInviteCode(); got != "INV-SEED" {
		t.Fatalf("播种后邀请码 = %q, want INV-SEED", got)
	}
	// 2) 管理员改值后，再次启动播种不得覆盖库内值。
	if err := svc.saveTeacherInviteCode("INV-ADMIN"); err != nil {
		t.Fatalf("更新邀请码失败: %v", err)
	}
	t.Setenv(teacherInviteCodeEnv, "INV-OTHER")
	svc.initTeacherInviteCode()
	if got := svc.getTeacherInviteCode(); got != "INV-ADMIN" {
		t.Fatalf("启动播种覆盖了管理员值: %q", got)
	}
	// 3) key 主键：同一 key 只有一行；表上不存在 id 列。
	var count int64
	if err := db.Model(&model.SystemConfig{}).Where("key = ?", teacherInviteCodeKey).Count(&count).Error; err != nil || count != 1 {
		t.Fatalf("system_configs 同 key 行数 = %d err=%v, want 1", count, err)
	}
	var idColumns int64
	if err := db.Raw("SELECT COUNT(*) FROM information_schema.columns WHERE table_schema='public' AND table_name='system_configs' AND column_name='id'").Scan(&idColumns).Error; err != nil || idColumns != 0 {
		t.Fatalf("system_configs 不应再有 id 列: count=%d err=%v", idColumns, err)
	}
	var cfg model.SystemConfig
	if err := db.Where("key = ?", teacherInviteCodeKey).First(&cfg).Error; err != nil {
		t.Fatalf("读取配置行失败: %v", err)
	}
	if cfg.Value != "INV-ADMIN" || cfg.UpdatedAt.IsZero() {
		t.Fatalf("配置行 = %+v", cfg)
	}
}

// TestOperationLogsDetailJSONB 操作日志 detail 必须是合法 JSON（DB 列为 JSONB），operator_role 在 0..3。
func TestOperationLogsDetailJSONB(t *testing.T) {
	db := openIntegrationDB(t)
	ctx := context.Background()
	svc := &AuthService{db: db, claimLimiter: newClaimRateLimiter(claimRegisterPerMinute, claimRegisterWindow)}
	// 触发一次认领失败审计（detail 走 json.Marshal）。
	if _, err := svc.ClaimRegister(ctx, claimBaseRequest("12345", "张三", "u1"), "127.0.0.1"); kerrors.Code(err) != 400 {
		t.Fatalf("非法学号 code = %d, want 400", kerrors.Code(err))
	}
	var row model.OperationLog
	if err := db.Where("action = ?", "auth.claim_register_failed").First(&row).Error; err != nil {
		t.Fatalf("查询失败审计日志失败: %v", err)
	}
	var detail map[string]any
	if err := json.Unmarshal([]byte(row.Detail), &detail); err != nil {
		t.Fatalf("detail 不是合法 JSON: %v (%q)", err, row.Detail)
	}
	if detail["reason"] != "invalid_student_no" {
		t.Fatalf("detail = %+v, want reason=invalid_student_no", detail)
	}
	if row.OperatorRole < 0 || row.OperatorRole > 3 {
		t.Fatalf("operator_role = %d, want 0..3", row.OperatorRole)
	}
	// 读取侧兼容：string 承接 JSONB 可正常反序列化。
	var jsonType string
	if err := db.Raw("SELECT jsonb_typeof(detail) FROM operation_logs WHERE id = ?", row.ID).Scan(&jsonType).Error; err != nil {
		t.Fatalf("读取 jsonb_typeof 失败: %v", err)
	}
	if jsonType != "object" {
		t.Fatalf("detail 的 JSONB 类型 = %q, want object", jsonType)
	}
	// 非法 JSON 写入必须被 DB 拒绝（证明 detail 确实是 JSONB，不是 TEXT）。
	if err := db.Exec("INSERT INTO operation_logs (service, action, detail) VALUES ('user', 'bad_detail', 'not-json')").Error; err == nil {
		t.Fatal("非法 JSON 应被 JSONB 列拒绝")
	}
	// 带前后空白的合法 JSON 仍可写入（读取侧 userOperationDetailJSON 会兜底）。
	if err := db.Exec("INSERT INTO operation_logs (service, action, detail) VALUES ('user', 'blank_detail', '  {\"a\":1}  ')").Error; err != nil {
		t.Fatalf("合法 JSON（带空白）应可写入: %v", err)
	}
}
