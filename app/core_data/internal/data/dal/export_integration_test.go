//go:build integration

package dal

// 导出行数预检 DAL 集成测试（默认不参与 CI）：真实 PostgreSQL 16（v1 基线）。
//
//	JUFE_TEST_POSTGRES_DSN="postgres://postgres:postgres@127.0.0.1:15433/algo_fix?sslmode=disable" \
//	  go test -p 1 -count=1 -tags=integration -run TestExportIntegration ./app/core_data/internal/data/dal
//
// 覆盖 Gate2 P0 回归：ExportSubmitLogCountByUserSQL 的 "COUNT(*) AS cnt" 必须正确扫描到
// ExportUserRowCount.Count（gorm column tag），seed 3 行同 user → Count=3、多用户 sum 正确；
// 同时覆盖时间窗口/平台/仅 AC 过滤与单用户 CountSubmitLogs 对账。

import (
	"context"
	"fmt"
	"testing"
	"time"

	"jufe-algo/app/core_data/internal/data"
	"jufe-algo/app/core_data/internal/data/model"

	"gorm.io/gorm"
)

// openExportIntegrationDB 复用同包一次性 PG 容器入口（DROP/CREATE schema + v1 迁移），整套必须 -p 1 串行。
func openExportIntegrationDB(t *testing.T) *gorm.DB {
	t.Helper()
	return openContestCalendarIntegrationDB(t)
}

func seedExportIntegrationSubmit(t *testing.T, db *gorm.DB, userID int64, platform, problemKey, verdict string, at time.Time) {
	t.Helper()
	row := &model.SubmitLog{
		UserID: userID, Platform: platform,
		SubmitID:    fmt.Sprintf("it-%d-%s-%d", userID, problemKey, at.UnixNano()),
		ProblemKey:  problemKey,
		ProblemName: problemKey,
		Language:    "GNU C++17",
		Verdict:     verdict,
		RawStatus:   verdict,
		Time:        at,
	}
	if err := db.Create(row).Error; err != nil {
		t.Fatalf("写入 submit_logs 失败: %v", err)
	}
}

func TestExportIntegrationCountSubmitLogsByUser(t *testing.T) {
	db := openExportIntegrationDB(t)
	if err := db.Exec("TRUNCATE submit_logs RESTART IDENTITY").Error; err != nil {
		t.Fatalf("清理 submit_logs 失败: %v", err)
	}
	base := time.Now().UTC().Truncate(time.Second).Add(-time.Hour)

	// user1：3 行（2 AC）；user2：2 行（1 AC）；user3：窗口外 1 行；user4：无记录。
	seedExportIntegrationSubmit(t, db, 1, "CodeForces", "1850A", "AC", base)
	seedExportIntegrationSubmit(t, db, 1, "CodeForces", "1850A", "WA", base.Add(time.Second))
	seedExportIntegrationSubmit(t, db, 1, "LuoGu", "P1001", "AC", base.Add(2*time.Second))
	seedExportIntegrationSubmit(t, db, 2, "CodeForces", "4A", "AC", base.Add(3*time.Second))
	seedExportIntegrationSubmit(t, db, 2, "CodeForces", "4A", "WA", base.Add(4*time.Second))
	seedExportIntegrationSubmit(t, db, 3, "CodeForces", "1850A", "AC", base.Add(-5*time.Minute))
	seedExportIntegrationSubmit(t, db, 3, "CodeForces", "1850A", "AC", base.Add(11*time.Minute))

	exportDal := NewExportDal(&data.Data{DB: db})
	filter := ExportFilter{From: base.Add(-time.Minute), To: base.Add(10 * time.Minute)}

	rows, err := exportDal.CountSubmitLogsByUser(context.Background(), []int64{1, 2, 3, 4}, filter)
	if err != nil {
		t.Fatalf("CountSubmitLogsByUser() error = %v", err)
	}
	counts := make(map[int64]int64, len(rows))
	var sum int64
	for _, row := range rows {
		counts[row.UserID] = row.Count
		sum += row.Count
	}
	if counts[1] != 3 {
		t.Fatalf("user1 Count = %d, want 3（P0：cnt 列必须映射到 Count）", counts[1])
	}
	if counts[2] != 2 {
		t.Fatalf("user2 Count = %d, want 2", counts[2])
	}
	if _, exists := counts[3]; exists {
		t.Fatalf("user3 窗口外行不应计入: %v", counts)
	}
	if _, exists := counts[4]; exists {
		t.Fatalf("user4 无记录不应出现在结果: %v", counts)
	}
	if sum != 5 {
		t.Fatalf("多用户 sum = %d, want 5", sum)
	}

	// 单用户 CountSubmitLogs 与 ByUser 同口径对账。
	single, err := exportDal.CountSubmitLogs(context.Background(), ExportFilter{UserID: 1, From: filter.From, To: filter.To})
	if err != nil || single != 3 {
		t.Fatalf("CountSubmitLogs(user1) = %d, %v, want 3", single, err)
	}

	// 平台 + 仅 AC 过滤后：user1 的 CF AC + 洛谷 AC = 2。
	acFilter := filter
	acFilter.Platforms = []string{"CodeForces", "LuoGu"}
	acFilter.OnlyAc = true
	acRows, err := exportDal.CountSubmitLogsByUser(context.Background(), []int64{1, 2}, acFilter)
	if err != nil {
		t.Fatalf("CountSubmitLogsByUser(仅AC) error = %v", err)
	}
	acCounts := make(map[int64]int64, len(acRows))
	for _, row := range acRows {
		acCounts[row.UserID] = row.Count
	}
	if acCounts[1] != 2 || acCounts[2] != 1 {
		t.Fatalf("仅AC 计数 = %v, want {1:2, 2:1}", acCounts)
	}
}
