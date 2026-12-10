package app_test

// JWC (academic affairs office) roster import through the real PostgreSQL stack:
// the workbook parser feeds the same student/class/membership/import-log chain
// as the platform template. Fixtures are synthetic (no real student data).

import (
	"context"
	"testing"

	"github.com/xuri/excelize/v2"

	"jufe-algo/internal/org/app"
	"jufe-algo/test/testutil"
)

// jwcImportWorkbook builds a minimal "班级名册" export with the real header
// names, three data rows and two classes.
func jwcImportWorkbook(t *testing.T) []byte {
	t.Helper()
	rows := [][]string{
		{"学号/工号", "姓名", "院系", "专业", "班级", "加入时间", "入学年份", "学校代码", "学校"},
		{"0256853", "学生甲", "虚拟现实（VR）现代产业学院", "虚拟现实技术", "虚拟现实技术261", "2026-09-01", "2026", "10421", "江西财经大学"},
		{"2202506854", "学生乙", "虚拟现实（VR）现代产业学院", "虚拟现实技术", "虚拟现实技术261", "2026-09-01", "2026", "10421", "江西财经大学"},
		{"2202506855", "学生丙", "虚拟现实（VR）现代产业学院", "软件工程(VR与AI技术)", "软件工程(VR与AI技术)261", "2026-09-01", "2026", "10421", "江西财经大学"},
	}
	workbook := excelize.NewFile()
	defer func() { _ = workbook.Close() }()
	sheet := workbook.GetSheetName(0)
	for rowIndex, row := range rows {
		for colIndex, value := range row {
			axis, err := excelize.CoordinatesToCellName(colIndex+1, rowIndex+1)
			if err != nil {
				t.Fatalf("cell name: %v", err)
			}
			if err := workbook.SetCellValue(sheet, axis, value); err != nil {
				t.Fatalf("set cell %s: %v", axis, err)
			}
		}
	}
	buffer, err := workbook.WriteToBuffer()
	if err != nil {
		t.Fatalf("write workbook: %v", err)
	}
	return buffer.Bytes()
}

// TestP0ImportJWCWorkbookChain covers the source=JWC success chain: students and
// classes are written, the stored placement fields come from the JWC columns,
// the import log counts the rows, and a repeat import changes nothing.
func TestP0ImportJWCWorkbookChain(t *testing.T) {
	st := testutil.NewOrgStack(t)
	ctx := context.Background()
	const fileName = "2026VR1班学生名单_161006966.xlsx"
	payload := jwcImportWorkbook(t)

	result, err := st.Org.Roster.Import(ctx, adminActor(), app.ImportInput{
		Kind: "ADMIN", Source: "JWC", FileName: fileName, Data: payload,
	})
	if err != nil {
		t.Fatalf("JWC import: %v", err)
	}
	if result.Import.TotalRows != 3 || result.Import.InsertedRows != 3 ||
		result.Import.UpdatedRows != 0 || result.Import.UnchangedRows != 0 {
		t.Fatalf("JWC import log = %+v, want total 3 / inserted 3", result.Import)
	}
	if got := countRows(t, st, "SELECT count(*) FROM org.students"); got != 3 {
		t.Fatalf("students = %d, want 3", got)
	}
	if got := countRows(t, st, "SELECT count(*) FROM org.classes WHERE type='ADMIN' AND status='ACTIVE'"); got != 2 {
		t.Fatalf("admin classes = %d, want 2", got)
	}
	if got := countRows(t, st, "SELECT count(*) FROM org.students WHERE admin_class_id IS NOT NULL"); got != 3 {
		t.Fatalf("students without an admin class = %d, want 0", 3-got)
	}
	if got := countRows(t, st,
		"SELECT count(*) FROM org.students WHERE student_id='2202506853' AND name='学生甲' AND college='虚拟现实（VR）现代产业学院' AND major='虚拟现实技术'"); got != 1 {
		t.Fatalf("stored JWC student row = %d, want 1", got)
	}
	if got := countRows(t, st, "SELECT count(*) FROM org.roster_imports WHERE status='SUCCEEDED' AND file_name=$1", fileName); got != 1 {
		t.Fatalf("SUCCEEDED import log = %d, want 1", got)
	}

	again, err := st.Org.Roster.Import(ctx, adminActor(), app.ImportInput{
		Kind: "ADMIN", Source: "JWC", FileName: fileName, Data: payload,
	})
	if err != nil {
		t.Fatalf("repeat JWC import: %v", err)
	}
	if again.Import.TotalRows != 3 || again.Import.InsertedRows != 0 || again.Import.UnchangedRows != 3 {
		t.Fatalf("repeat JWC import log = %+v, want 3 unchanged", again.Import)
	}
	if got := countRows(t, st, "SELECT count(*) FROM org.students"); got != 3 {
		t.Fatalf("students after repeat = %d, want 3", got)
	}
}
