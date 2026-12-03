package contracts

// 模块边界守卫（CI 门禁）
//
// 目标：app/user 模块不得直接读写 core_data 模块专属的数据库表。
// 为什么不用 grep：注释、文档字符串、以及 "tableName:contests" 这类写法会让
// 正则在误报与漏报之间反复横跳；而按行扫描也无法区分「注释里提到」和「代码里用了」。
//
// 实现方式：用 go/ast 解析每个 .go 文件，只检查「字符串字面量」（BasicLit / token.STRING）。
// - 注释天然不会被解析进 AST，所以注释里随便提表名不会误报；
// - SQL、GORM 的 Table("...")、struct tag 都是字符串字面量，所以漏报风险低；
// - 该测试随 `go test ./...` 一起跑，不引入新工具、不拖慢 CI。
//
// 已知边界：如果表名是通过变量拼接出来的（例如 prefix + "_logs"），本测试查不到。
// 这类写法请在 code review 中拦住；本守卫的目标是「挡住顺手写错」，不是对抗恶意绕过。

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

// forbiddenTables 是 core_data 模块的专属表名（不含两个模块共享的 operation_logs）。
var forbiddenTables = []string{
	"submit_logs",
	"user_solved_problems",
	"user_platform_stats",
	"user_platform_daily_stats",
	"contests",
	"contest_participations",
	"platforms",
	"spider_sync_statuses",
	"spider_refresh_jobs",
	"bulletins",
	"feature_snapshots",
}

// tablePatterns 预编译为「带词边界」的模式，避免 "contests" 误伤 "contest_id" 之类的常见字段名。
func tablePatterns() []*regexp.Regexp {
	patterns := make([]*regexp.Regexp, 0, len(forbiddenTables))
	for _, table := range forbiddenTables {
		patterns = append(patterns, regexp.MustCompile(`(^|[^a-z0-9_])`+regexp.QuoteMeta(table)+`([^a-z0-9_]|$)`))
	}
	return patterns
}

// repoRoot 通过测试文件自身位置反推仓库根目录：<root>/app/common/contracts/boundary_test.go
func repoRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("无法定位测试文件路径")
	}
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", "..", ".."))
}

func TestUserModuleDoesNotTouchCoreDataTables(t *testing.T) {
	userDir := filepath.Join(repoRoot(t), "app", "user")
	if _, err := os.Stat(userDir); err != nil {
		t.Skipf("app/user 目录不存在，跳过模块边界检查：%v", err)
	}

	patterns := tablePatterns()
	fset := token.NewFileSet()
	var violations []string

	walkErr := filepath.WalkDir(userDir, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		// 不解析注释（ParseComments 不开启）：注释里的表名不应触发告警。
		file, parseErr := parser.ParseFile(fset, path, nil, 0)
		if parseErr != nil {
			return parseErr
		}
		ast.Inspect(file, func(node ast.Node) bool {
			lit, ok := node.(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				return true
			}
			value, unquoteErr := strconv.Unquote(lit.Value)
			if unquoteErr != nil {
				return true
			}
			lower := strings.ToLower(value)
			for i, pattern := range patterns {
				if pattern.MatchString(lower) {
					position := fset.Position(lit.Pos())
					violations = append(violations, fmtPosition(position, forbiddenTables[i], value))
				}
			}
			return true
		})
		return nil
	})
	if walkErr != nil {
		t.Fatalf("扫描 app/user 失败：%v", walkErr)
	}

	if len(violations) > 0 {
		t.Fatalf("app/user 模块出现 core_data 专属表名（共 %d 处），请改为通过 contracts.CoreBridge 调用：\n%s",
			len(violations), strings.Join(violations, "\n"))
	}
}

func fmtPosition(position token.Position, table, value string) string {
	return "  " + position.String() + " → 表 " + table + "（字符串：" + value + "）"
}
