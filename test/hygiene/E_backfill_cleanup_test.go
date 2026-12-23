package hygiene_test

// 已过期的洛谷限时语言回填是临时机制，生产代码与部署模板不得再残留其开关、
// 仓库方法或目录能力；测试文件为验证忽略旧环境变量而保留名称，故不在扫描范围。

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"jufe-algo/test/archsupport"
	"jufe-algo/test/testutil"
)

func assertNoRetiredBackfillMarkers(t *testing.T, rel string, src []byte, markers []string) {
	t.Helper()
	for _, marker := range markers {
		if bytes.Contains(src, []byte(marker)) {
			t.Errorf("%s still references retired backfill marker %q", rel, marker)
		}
	}
}

func TestRetiredLanguageBackfillRemovedFromProductionAndDeploy(t *testing.T) {
	root := testutil.ModuleRoot(t)
	markers := []string{"LanguageBackfill", "UpdatePluginSubmissionLanguage", "PLUGIN_LANGUAGE_BACKFILL_UNTIL"}
	files, err := archsupport.ProductionFiles(root)
	if err != nil {
		t.Fatalf("production files: %v", err)
	}
	for _, file := range files {
		assertNoRetiredBackfillMarkers(t, file.RelPath, file.Src, markers)
	}
	checked := 0
	err = filepath.WalkDir(filepath.Join(root, "deploy"), func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			return nil
		}
		rel, relErr := filepath.Rel(root, path)
		if relErr != nil {
			return relErr
		}
		src, readErr := os.ReadFile(path)
		if readErr != nil {
			return readErr
		}
		checked++
		assertNoRetiredBackfillMarkers(t, filepath.ToSlash(rel), src, markers)
		return nil
	})
	if err != nil {
		t.Fatalf("walk deploy: %v", err)
	}
	if checked == 0 {
		t.Fatal("no deploy files inspected — the check is not running")
	}
}
