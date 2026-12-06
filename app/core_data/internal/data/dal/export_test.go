package dal

// 导出 DAL 的 SQL 构造单测（不连库）：条件顺序/占位符/参数与 03 §2.2 的查询口径一致。

import (
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestExportSubmitLogsSQL(t *testing.T) {
	from := time.Unix(100, 0)
	to := time.Unix(200, 0)
	query, args := ExportSubmitLogsSQL(ExportFilter{
		UserID:    42,
		From:      from,
		To:        to,
		Platforms: []string{"CodeForces", "LuoGu"},
		OnlyAc:    true,
	})
	for _, needle := range []string{
		"SELECT id, user_id, platform, problem_key, problem_name, verdict, time FROM submit_logs",
		"WHERE user_id = ?",
		"time >= ? AND time < ?",
		"platform IN (?,?)",
		"verdict = ?",
		"ORDER BY time ASC, id ASC",
	} {
		if !strings.Contains(query, needle) {
			t.Fatalf("SQL 缺少 %q: %s", needle, query)
		}
	}
	if len(args) != 6 {
		t.Fatalf("参数数 = %d, want 6: %v", len(args), args)
	}
	if args[0] != int64(42) || args[3] != "CodeForces" || args[4] != "LuoGu" || args[5] != "AC" {
		t.Fatalf("参数 = %v", args)
	}
}

func TestExportSubmitLogCountSQL(t *testing.T) {
	query, args := ExportSubmitLogCountSQL(ExportFilter{UserID: 7, From: time.Unix(0, 0), To: time.Unix(10, 0)})
	if !strings.HasPrefix(query, "SELECT COUNT(*) FROM submit_logs WHERE user_id = ?") {
		t.Fatalf("count SQL = %s", query)
	}
	if strings.Contains(query, "ORDER BY") || strings.Contains(query, "platform IN") || strings.Contains(query, "verdict =") {
		t.Fatalf("无平台/仅AC 时不应出现额外条件: %s", query)
	}
	if len(args) != 3 {
		t.Fatalf("参数数 = %d, want 3（userID/from/to）: %v", len(args), args)
	}
}

func TestExportSubmitLogCountByUserSQL(t *testing.T) {
	query, args := ExportSubmitLogCountByUserSQL([]int64{1, 2, 3}, ExportFilter{
		From:      time.Unix(10, 0),
		To:        time.Unix(20, 0),
		Platforms: []string{"QOJ"},
	})
	for _, needle := range []string{"SELECT user_id, COUNT(*) AS cnt FROM submit_logs", "user_id IN (?,?,?)", "platform IN (?)", "GROUP BY user_id"} {
		if !strings.Contains(query, needle) {
			t.Fatalf("SQL 缺少 %q: %s", needle, query)
		}
	}
	if len(args) != 6 { // 3 userId + from/to + 1 platform
		t.Fatalf("参数数 = %d, want 6: %v", len(args), args)
	}
	if args[0] != int64(1) || args[3] != time.Unix(10, 0) || args[5] != "QOJ" {
		t.Fatalf("参数 = %v", args)
	}
}

// TestExportUserRowCountGormColumn 回归 P0：COUNT(*) AS cnt 必须显式映射到 Count 字段，
// 否则 GORM 会按 snake_case 找 count 列、静默扫描成 0，异步导出 20 万行上限完全失效。
func TestExportUserRowCountGormColumn(t *testing.T) {
	field, ok := reflect.TypeOf(ExportUserRowCount{}).FieldByName("Count")
	if !ok {
		t.Fatal("ExportUserRowCount 缺少 Count 字段")
	}
	if tag := field.Tag.Get("gorm"); tag != "column:cnt" {
		t.Fatalf("Count 字段 gorm tag = %q, want %q（必须匹配 SQL 别名 cnt）", tag, "column:cnt")
	}
}
