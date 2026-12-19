package arch_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"regexp"
	"strings"
	"testing"

	"jufe-algo/test/archsupport"
)

var periodReportForeignSQL = regexp.MustCompile("(?i)\\b(from|join|into|update)\\s+(iam|org|team|task|oj|ojdata|culture|content|export|ops)\\.")

// periodReportRawSQLFindings inspects production app/http string literals (not
// comments) for schema-qualified raw SQL and flags db.Querier use in adm/app.
// It complements G1's sqlc-config gate: raw SQL in Go strings bypasses sqlc.
func periodReportRawSQLFindings(files []archsupport.File) []string {
	var findings []string
	for _, file := range files {
		rel := file.RelPath
		if !strings.HasPrefix(rel, "internal/") || strings.HasPrefix(rel, "internal/platform/") {
			continue
		}
		if !strings.Contains(rel, "/app/") && !strings.Contains(rel, "/internal/http/") {
			continue
		}
		parsed, err := parser.ParseFile(token.NewFileSet(), rel, file.Src, 0)
		if err != nil {
			findings = append(findings, rel+":parse")
			continue
		}
		hasSQL := false
		admQuerier := false
		ast.Inspect(parsed, func(node ast.Node) bool {
			switch n := node.(type) {
			case *ast.BasicLit:
				if n.Kind == token.STRING && periodReportForeignSQL.MatchString(n.Value) {
					hasSQL = true
				}
			case *ast.SelectorExpr:
				if strings.HasPrefix(rel, "internal/adm/app/") && n.Sel.Name == "Querier" {
					admQuerier = true
				}
			}
			return true
		})
		if hasSQL {
			findings = append(findings, rel)
		}
		if admQuerier {
			findings = append(findings, rel+":Querier")
		}
	}
	return findings
}

func TestG8PeriodReportOwnsSQLInOwnerDomains(t *testing.T) {
	findings := periodReportRawSQLFindings(productionFiles(t))
	if len(findings) != 0 {
		t.Fatalf("schema-qualified raw SQL or Querier found in domain app/http: %v", findings)
	}
}

func TestG8PeriodReportCheckerRejectsSamples(t *testing.T) {
	samples := []archsupport.File{
		{RelPath: "internal/adm/app/report_leak.go", Src: []byte("package app\nconst q = `SELECT * FROM iam.users JOIN ojdata.submissions ON true`")},
		{RelPath: "internal/iam/app/report_leak.go", Src: []byte("package app\nconst q = `SELECT * FROM org.students`")},
		{RelPath: "internal/adm/app/report_querier.go", Src: []byte("package app\nfunc x() { _ = database.Querier(ctx) }")},
	}
	if got := periodReportRawSQLFindings(samples); len(got) != 3 {
		t.Fatalf("sample findings=%v, want all 3 samples rejected", got)
	}
	benign := []archsupport.File{
		{RelPath: "internal/iam/app/report.go", Src: []byte("package app\n// no SQL: the owner app exposes a read port\nconst note = \"the owner domain exposes a read port\"")},
	}
	if got := periodReportRawSQLFindings(benign); len(got) != 0 {
		t.Fatalf("benign sample flagged: %v", got)
	}
}
