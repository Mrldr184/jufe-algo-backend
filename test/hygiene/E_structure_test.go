package hygiene_test

// Group E — structure & hygiene budgets (《测试怎么做》).
//
// The rules themselves live in test/archsupport so that test/arch (W1-B22/B28) can
// reuse the exact same implementation instead of copying it (task-28: 复用不要复制).
// This package keeps the structure/hygiene assertions and their human-readable diagnostics.

import (
	"go/token"
	"strings"
	"testing"

	"jufe-algo/test/archsupport"
	"jufe-algo/test/testutil"
)

// productionFiles returns the hand-written production files for the module.
func productionFiles(t *testing.T) []archsupport.File {
	t.Helper()
	files, err := archsupport.ProductionFiles(testutil.ModuleRoot(t))
	if err != nil {
		t.Fatalf("walk production files: %v", err)
	}
	return files
}

// report renders findings for a single call site style.
func report(t *testing.T, findings []archsupport.Finding) {
	t.Helper()
	for _, finding := range findings {
		t.Error(finding.String())
	}
}

// TestProductionFilesStayUnder400Lines covers 《测试怎么做》:22「单文件 ≤400 行」.
func TestProductionFilesStayUnder400Lines(t *testing.T) {
	const limit = 400
	files := productionFiles(t)
	t.Logf("inspected %d hand-written production files (generated allowlist: %d prefixes)", len(files), len(archsupport.GeneratedPrefixes))
	report(t, archsupport.LongFiles(files, limit))
}

// TestProductionFunctionsStayUnder60Lines covers 《测试怎么做》:18「单函数 ≤60 行」.
func TestProductionFunctionsStayUnder60Lines(t *testing.T) {
	const limit = 60
	fset := token.NewFileSet()
	findings, err := archsupport.LongFuncs(fset, productionFiles(t), limit)
	if err != nil {
		t.Fatalf("measure functions: %v", err)
	}
	report(t, findings)
}

// TestProductionDoesNotCallTimeNow covers 《代码怎么组织》 #9 / 《本地跑起来》 #8.
// Detection is AST-based so comments such as httpapi/middleware.go:68 never fire.
func TestProductionDoesNotCallTimeNow(t *testing.T) {
	for _, entry := range archsupport.TimeNowAllow {
		t.Logf("exempt %s from the time.Now rule: %s", entry.Prefix, entry.Why)
	}
	fset := token.NewFileSet()
	findings, err := archsupport.TimeNowCalls(fset, productionFiles(t))
	if err != nil {
		t.Fatalf("scan time.Now: %v", err)
	}
	report(t, findings)
	if len(findings) == 0 {
		t.Logf("no time.Now() call sites found outside %s (AST scan; comments ignored)", "internal/platform/clock/")
	}
}

// TestProductionHasNoInitFuncs covers 《测试怎么做》:25「包级可变状态 0，禁止 init」.
func TestProductionHasNoInitFuncs(t *testing.T) {
	fset := token.NewFileSet()
	findings, err := archsupport.InitFuncs(fset, productionFiles(t))
	if err != nil {
		t.Fatalf("scan init funcs: %v", err)
	}
	report(t, findings)
}

// TestProductionPackagesDoNotImportTestkit covers 《测试怎么做》:95「生产包不得 import testkit」.
// No testkit package exists yet (《测试怎么做》:93 plans it for W1), so this is vacuously
// satisfied today and becomes a real fence the moment one lands.
func TestProductionPackagesDoNotImportTestkit(t *testing.T) {
	fset := token.NewFileSet()
	files := productionFiles(t)
	checked := 0
	for _, file := range files {
		imports, err := archsupport.Imports(fset, file)
		if err != nil {
			t.Fatalf("%v", err)
		}
		checked++
		for _, path := range imports {
			if strings.Contains(path, "testkit") {
				t.Errorf("%s imports %q; production code must not import testkit (《测试怎么做》)", file.RelPath, path)
			}
		}
	}
	if checked == 0 {
		t.Fatalf("no production imports were inspected — the check is not running")
	}
}
