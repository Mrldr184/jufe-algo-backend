package arch_test

// W1-B22 + W1-B28 — executable architecture gates (《测试怎么做》 G1~G6).
//
// Split into three kinds of test:
//   · TestG1..TestG6      — the real gate on this repository (must pass).
//   · TestViolation*      — sample violations fed to the SAME checker
//                           (must fail). This is what makes the gate credible:
//                           a gate nobody has ever seen fail is not a gate.
//   · TestGateCoverage    — guards against a silently-empty checker.
//
// Everything is AST/config based; there is no SQL string scanning (03:284).
// Rules shared with test/hygiene live in test/archsupport (single implementation).

import (
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"jufe-algo/test/archsupport"
	"jufe-algo/test/testutil"
)

func moduleRoot(t *testing.T) string { return testutil.ModuleRoot(t) }

func productionFiles(t *testing.T) []archsupport.File {
	t.Helper()
	files, err := archsupport.ProductionFiles(moduleRoot(t))
	if err != nil {
		t.Fatalf("walk production files: %v", err)
	}
	return files
}

func requireNoFindings(t *testing.T, gate string, findings []archsupport.Finding) {
	t.Helper()
	for _, finding := range findings {
		t.Errorf("[%s] %s", gate, finding.String())
	}
}

func requireFindings(t *testing.T, gate string, findings []archsupport.Finding, wantSubstring string) {
	t.Helper()
	if len(findings) == 0 {
		t.Fatalf("[%s] violation sample produced NO finding — the gate is broken or too permissive", gate)
	}
	for _, finding := range findings {
		if strings.Contains(finding.String(), wantSubstring) {
			return
		}
	}
	t.Fatalf("[%s] expected a finding containing %q, got %v", gate, wantSubstring, findings)
}

// ───────────────────────── G1: sqlc schema ownership (main gate) ─────────────────────────

func loadSQLC(t *testing.T) []archsupport.SQLCEntry {
	t.Helper()
	src, err := os.ReadFile(filepath.Join(moduleRoot(t), "sqlc.yaml"))
	if err != nil {
		t.Fatalf("read sqlc.yaml: %v", err)
	}
	entries, err := archsupport.ParseSQLC(src)
	if err != nil {
		t.Fatalf("parse sqlc.yaml: %v", err)
	}
	return entries
}

// TestG1SQLCSchemaOwnership is the G1 gate on the real config (03:284): every entry may
// only compile its own schema plus the ADR-019 whitelist, and none may point at
// migrations/ (I-65).
func TestG1SQLCSchemaOwnership(t *testing.T) {
	entries := loadSQLC(t)
	root := moduleRoot(t)
	findings := archsupport.CheckSQLC(entries, func(rel string) bool {
		_, err := os.Stat(filepath.Join(root, filepath.FromSlash(rel)))
		return err == nil
	})
	requireNoFindings(t, "G1", findings)

	// The gate must actually be looking at all 11 domains, otherwise a missing entry
	// would silently pass.
	if len(entries) != len(archsupport.OwnSchema) {
		t.Fatalf("sqlc.yaml has %d entries, want %d domains (%v)", len(entries), len(archsupport.OwnSchema), keysOf(archsupport.OwnSchema))
	}
	seen := map[string]bool{}
	for _, entry := range entries {
		seen[entry.Name] = true
	}
	for _, domain := range keysOf(archsupport.OwnSchema) {
		if !seen[domain] {
			t.Errorf("sqlc.yaml is missing the %q entry; that domain would generate no repository", domain)
		}
	}
	// Only OJD may appear with foreign schemas.
	for _, entry := range entries {
		foreign := 0
		for _, schema := range entry.Schemas {
			name := strings.TrimSuffix(strings.TrimPrefix(schema, "db/schema/"), ".sql")
			if name != archsupport.OwnSchema[entry.Name] {
				foreign++
			}
		}
		if foreign > 0 && len(archsupport.ReadAllowlist[entry.Name]) == 0 {
			t.Errorf("entry %q compiles %d foreign schema(s) but has no ADR-019 whitelist", entry.Name, foreign)
		}
	}
}

// TestG1ViolationMigrationsBypass is violation sample ① (I-65): pointing an entry at
// migrations/ must be rejected, because that directory contains every schema and would
// let e.g. iam compile org.memberships (verified with a throw-away probe tree).
func TestG1ViolationMigrationsBypass(t *testing.T) {
	entries := loadSQLC(t)
	for i := range entries {
		if entries[i].Name == "iam" {
			entries[i].Schemas = append([]string{"migrations/00001_init.sql"}, entries[i].Schemas...)
		}
	}
	findings := archsupport.CheckSQLC(entries, nil)
	requireFindings(t, "G1-violation-migrations", findings, "migrations")
}

// TestG1ViolationForeignSchema is the second half of sample ①: adding another domain's
// schema to a non-whitelisted entry must be rejected.
func TestG1ViolationForeignSchema(t *testing.T) {
	entries := loadSQLC(t)
	for i := range entries {
		if entries[i].Name == "iam" {
			entries[i].Schemas = append(entries[i].Schemas, "db/schema/org.sql")
		}
	}
	findings := archsupport.CheckSQLC(entries, nil)
	requireFindings(t, "G1-violation-foreign", findings, "foreign schema")
}

// TestG1ViolationGlobAndMissingOwnSchema covers two more ways to weaken the gate.
func TestG1ViolationGlobAndMissingOwnSchema(t *testing.T) {
	findings := archsupport.CheckSQLC([]archsupport.SQLCEntry{
		{Name: "iam", Schemas: []string{"db/schema/*.sql"}},
		{Name: "org", Schemas: []string{"db/schema/org.sql", "db/schema/iam.sql"}},
		{Name: "no-such-domain", Schemas: []string{"db/schema/x.sql"}},
	}, nil)
	requireFindings(t, "G1-violation-glob", findings, "glob")
	if len(findings) < 3 {
		t.Fatalf("expected at least 3 findings (glob, foreign schema, unknown entry), got %v", findings)
	}
}

// ───────────────────────── G2: import direction ─────────────────────────

// TestG2ImportDirection is the G2 gate (03:285) on the real tree.
func TestG2ImportDirection(t *testing.T) {
	fset := token.NewFileSet()
	findings, err := archsupport.CheckImportDirection(fset, productionFiles(t))
	if err != nil {
		t.Fatalf("scan imports: %v", err)
	}
	requireNoFindings(t, "G2", findings)
}

// TestG2ViolationCrossDomainImport is violation sample ②: an iam package importing
// org's internal repo must be rejected. The violation is built in a temp module copy so
// the repository is never modified.
func TestG2ViolationCrossDomainImport(t *testing.T) {
	root := t.TempDir()
	writeModuleFile(t, root, "go.mod", "module jufe-algo\n\ngo 1.26.0\n")
	writeModuleFile(t, root, "internal/iam/internal/repo/db/db.go", "package db\n")
	writeModuleFile(t, root, "internal/iam/service.go", "package iam\n\nimport (\n\t_ \"jufe-algo/internal/org/internal/repo/db\"\n)\n")

	files, err := archsupport.ProductionFiles(root)
	if err != nil {
		t.Fatalf("walk temp module: %v", err)
	}
	fset := token.NewFileSet()
	findings, err := archsupport.CheckImportDirection(fset, files)
	if err != nil {
		t.Fatalf("scan temp imports: %v", err)
	}
	requireFindings(t, "G2-violation", findings, "org/internal/repo/db")

	// The same checker must stay quiet for the allowed direction: a domain importing
	// another domain's app contract, and platform.
	clean := t.TempDir()
	writeModuleFile(t, clean, "go.mod", "module jufe-algo\n\ngo 1.26.0\n")
	writeModuleFile(t, clean, "internal/org/app/reader.go", "package app\n")
	writeModuleFile(t, clean, "internal/platform/clock/clock.go", "package clock\n")
	writeModuleFile(t, clean, "internal/iam/service.go", "package iam\n\nimport (\n\t_ \"jufe-algo/internal/org/app\"\n\t_ \"jufe-algo/internal/platform/clock\"\n)\n")
	cleanFiles, err := archsupport.ProductionFiles(clean)
	if err != nil {
		t.Fatalf("walk clean module: %v", err)
	}
	cleanFindings, err := archsupport.CheckImportDirection(fset, cleanFiles)
	if err != nil {
		t.Fatalf("scan clean imports: %v", err)
	}
	if len(cleanFindings) != 0 {
		t.Fatalf("allowed imports were reported as violations: %v", cleanFindings)
	}
}

// TestG2ViolationPlatformImportsDomain pins the inner direction: the kernel must not
// depend on a domain.
func TestG2ViolationPlatformImportsDomain(t *testing.T) {
	root := t.TempDir()
	writeModuleFile(t, root, "go.mod", "module jufe-algo\n\ngo 1.26.0\n")
	writeModuleFile(t, root, "internal/iam/app/api.go", "package app\n")
	writeModuleFile(t, root, "internal/platform/db/db.go", "package db\n\nimport (\n\t_ \"jufe-algo/internal/iam/app\"\n)\n")

	files, err := archsupport.ProductionFiles(root)
	if err != nil {
		t.Fatalf("walk temp module: %v", err)
	}
	fset := token.NewFileSet()
	findings, err := archsupport.CheckImportDirection(fset, files)
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	requireFindings(t, "G2-violation-platform", findings, "platform kernel imports domain")
}

// TestG2ViolationNonSharedPackageStillReported guards the allowlist from getting loose:
// a package that is NOT in SharedPurePackages must still be reported when a domain
// imports it. Without this case a careless "allow everything under internal/" edit
// would silently turn the gate off.
func TestG2ViolationNonSharedPackageStillReported(t *testing.T) {
	root := t.TempDir()
	writeModuleFile(t, root, "go.mod", "module jufe-algo\n\ngo 1.26.0\n")
	writeModuleFile(t, root, "internal/foo/foo.go", "package foo\n")
	writeModuleFile(t, root, "internal/iam/service.go",
		"package iam\n\nimport (\n\t_ \"jufe-algo/internal/foo\"\n)\n")

	files, err := archsupport.ProductionFiles(root)
	if err != nil {
		t.Fatalf("walk temp module: %v", err)
	}
	fset := token.NewFileSet()
	findings, err := archsupport.CheckImportDirection(fset, files)
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	requireFindings(t, "G2-violation-non-shared", findings, "internal/foo")
	// The message must point at the fix (app contract), not merely complain.
	if !strings.Contains(findings[0].String(), "app instead") {
		t.Fatalf("finding must suggest the <domain>/app escape hatch, got %q", findings[0].String())
	}
	// And the allowlist must not have been widened by accident.
	if archsupport.SharedPurePackages["foo"] {
		t.Fatalf("internal/foo must not be a shared pure package")
	}
}

// TestG2SharedPurePackagesAllowed pins the exception: internal/studentid (the W2 学号
// 归一包) and internal/ojkit may be imported by every domain, because they are zero-I/O
// rule packages outside the domain/schema model.
func TestG2SharedPurePackagesAllowed(t *testing.T) {
	for _, shared := range []string{"studentid", "ojkit"} {
		if !archsupport.SharedPurePackages[shared] {
			t.Fatalf("%q must be registered in SharedPurePackages", shared)
		}
	}

	root := t.TempDir()
	writeModuleFile(t, root, "go.mod", "module jufe-algo\n\ngo 1.26.0\n")
	// Both current consumers of studentid: IAM (app + domain) and ORG (domain).
	writeModuleFile(t, root, "internal/iam/app/registration.go",
		"package app\n\nimport (\n\t_ \"jufe-algo/internal/studentid\"\n)\n")
	writeModuleFile(t, root, "internal/iam/internal/domain/user_rules.go",
		"package domain\n\nimport (\n\t_ \"jufe-algo/internal/studentid\"\n)\n")
	writeModuleFile(t, root, "internal/org/internal/domain/claim.go",
		"package domain\n\nimport (\n\t_ \"jufe-algo/internal/studentid\"\n\t_ \"jufe-algo/internal/ojkit\"\n)\n")

	files, err := archsupport.ProductionFiles(root)
	if err != nil {
		t.Fatalf("walk temp module: %v", err)
	}
	fset := token.NewFileSet()
	findings, err := archsupport.CheckImportDirection(fset, files)
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	if len(findings) != 0 {
		t.Fatalf("shared pure packages must be importable by any domain, got findings: %v", findings)
	}

	// The exception is package-scoped, not a prefix: importing a *domain-like* sibling
	// that happens to start with the same letters must still be rejected.
	strictRoot := t.TempDir()
	writeModuleFile(t, strictRoot, "go.mod", "module jufe-algo\n\ngo 1.26.0\n")
	writeModuleFile(t, strictRoot, "internal/studentid2/x.go", "package studentid2\n")
	writeModuleFile(t, strictRoot, "internal/iam/service.go",
		"package iam\n\nimport (\n\t_ \"jufe-algo/internal/studentid2\"\n)\n")
	strictFiles, err := archsupport.ProductionFiles(strictRoot)
	if err != nil {
		t.Fatalf("walk strict module: %v", err)
	}
	strictFindings, err := archsupport.CheckImportDirection(fset, strictFiles)
	if err != nil {
		t.Fatalf("scan strict: %v", err)
	}
	requireFindings(t, "G2-violation-lookalike", strictFindings, "internal/studentid2")
}

// ───────────────────────── G3: transaction parameters ─────────────────────────

// TestG3AppInterfacesHaveNoTxParams is the G3 gate (03:286). At W1 the app layer is
// still landing, so the gate records how many interface methods it inspected: a
// vacuous pass must be visible in the log, never silently green.
func TestG3AppInterfacesHaveNoTxParams(t *testing.T) {
	fset := token.NewFileSet()
	findings, inspected, err := archsupport.CheckTxParams(fset, productionFiles(t))
	if err != nil {
		t.Fatalf("scan app interfaces: %v", err)
	}
	requireNoFindings(t, "G3", findings)
	t.Logf("G3 inspected %d app interface method(s) across %d production files", inspected, len(productionFiles(t)))
}

// TestG3ViolationTxParam is violation sample for G3: an app interface exposing pgx.Tx
// (and gorm.DB) must be rejected.
func TestG3ViolationTxParam(t *testing.T) {
	root := t.TempDir()
	writeModuleFile(t, root, "go.mod", "module jufe-algo\n\ngo 1.26.0\n")
	writeModuleFile(t, root, "internal/iam/app/writer.go",
		"package app\n\nimport \"github.com/jackc/pgx/v5\"\n\ntype Writer interface {\n\tWrite(tx pgx.Tx) error\n\tLoad(db *gorm.DB) error\n}\n")
	files, err := archsupport.ProductionFiles(root)
	if err != nil {
		t.Fatalf("walk temp module: %v", err)
	}
	fset := token.NewFileSet()
	findings, inspected, err := archsupport.CheckTxParams(fset, files)
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	if inspected == 0 {
		t.Fatalf("the G3 checker inspected no interface method — it cannot detect anything")
	}
	requireFindings(t, "G3-violation", findings, "pgx.Tx")
	requireFindings(t, "G3-violation", findings, "gorm.DB")
}

// ───────────────────────── G4: routing ─────────────────────────

// TestG4Routing is the G4 gate (03:287) on the real specs and generated code.
func TestG4Routing(t *testing.T) {
	findings, err := archsupport.CheckRouting(moduleRoot(t))
	if err != nil {
		t.Fatalf("check routing: %v", err)
	}
	requireNoFindings(t, "G4", findings)
}

// TestG4ViolationDuplicatePathAndOperationID is violation sample ④: moving a path from
// public into private (double registration) and duplicating an operationId must be
// rejected. The mutation happens on temp copies of the specs plus a stub generated file.
func TestG4ViolationDuplicatePathAndOperationID(t *testing.T) {
	root := t.TempDir()
	stub := "package publicapi\n\ntype StrictServerInterface interface {}\n"
	writeModuleFile(t, root, "api/openapi/public.yaml",
		"openapi: 3.1.2\npaths:\n  /api/auth/session:\n    get:\n      operationId: getAuthSession\n")
	writeModuleFile(t, root, "api/openapi/private.yaml",
		"openapi: 3.1.2\npaths:\n  /api/auth/session:\n    get:\n      operationId: getAuthSession\n")
	writeModuleFile(t, root, "api/gen/go/public/server.gen.go", stub)
	writeModuleFile(t, root, "api/gen/go/private/server.gen.go", stub)

	findings, err := archsupport.CheckRouting(root)
	if err != nil {
		t.Fatalf("check routing: %v", err)
	}
	requireFindings(t, "G4-violation-path", findings, "declared in both")
	requireFindings(t, "G4-violation-operationId", findings, "operationId")
}

// TestG4ViolationMissingStrictInterface pins the codegen half: if the strict server was
// not generated, the gate must say so instead of silently passing.
func TestG4ViolationMissingStrictInterface(t *testing.T) {
	root := t.TempDir()
	writeModuleFile(t, root, "api/openapi/public.yaml", "openapi: 3.1.2\npaths:\n  /healthz:\n    get:\n      operationId: getHealth\n")
	writeModuleFile(t, root, "api/openapi/private.yaml", "openapi: 3.1.2\npaths:\n  /api/me:\n    get:\n      operationId: getMe\n")
	writeModuleFile(t, root, "api/gen/go/public/server.gen.go", "package publicapi\n")
	writeModuleFile(t, root, "api/gen/go/private/server.gen.go", "package privateapi\n")

	findings, err := archsupport.CheckRouting(root)
	if err != nil {
		t.Fatalf("check routing: %v", err)
	}
	requireFindings(t, "G4-violation-strict", findings, "StrictServerInterface")
}

// ───────────────────────── G5: file ownership ─────────────────────────

// TestG5FileOwnership is the G5 gate (03:288): UPLOAD_DIR belongs to CUL and
// EXPORT_DIR to EXP; only the platform kernel and the owning domain may name them.
func TestG5FileOwnership(t *testing.T) {
	findings := archsupport.CheckFileOwnership(productionFiles(t))
	requireNoFindings(t, "G5", findings)
}

// TestG5CompositionRootForwardsConfigFields pins the one allowlisted exception: the
// composition root must hand the configured directory to the owning domain, so it may
// name the config FIELD; the env constant itself stays with platform/config + owner.
func TestG5CompositionRootForwardsConfigFields(t *testing.T) {
	findings := archsupport.CheckFileOwnership([]archsupport.File{
		{RelPath: "cmd/server/domains.go", Src: []byte("package main\n\nvar _ = cfg.UploadDir\nvar _ = cfg.ExportDir\n")},
		{RelPath: "cmd/server/env.go", Src: []byte("package main\n\nconst bad = \"UPLOAD_DIR\"\n")},
	})
	requireFindings(t, "G5-composition-root", findings, "UPLOAD_DIR")
	if len(findings) != 1 {
		t.Fatalf("expected exactly the env-constant reference, got %v", findings)
	}
}

// TestG5ViolationForeignUploadDir proves the rule bites: a non-CUL package naming
// UPLOAD_DIR must be rejected.
func TestG5ViolationForeignUploadDir(t *testing.T) {
	findings := archsupport.CheckFileOwnership([]archsupport.File{
		{RelPath: "internal/iam/service.go", Src: []byte("package iam\nconst dir = \"UPLOAD_DIR\"\n")},
		{RelPath: "internal/culture/assets.go", Src: []byte("package culture\nconst dir = \"UPLOAD_DIR\"\n")},
		{RelPath: "internal/iam/export.go", Src: []byte("package iam\nconst dir = \"EXPORT_DIR\"\n")},
	})
	requireFindings(t, "G5-violation", findings, "UPLOAD_DIR")
	requireFindings(t, "G5-violation", findings, "EXPORT_DIR")
	if len(findings) != 2 {
		t.Fatalf("expected exactly the two foreign references, got %v", findings)
	}
}

// ───────────────────────── G6: code health (reuses test/hygiene rules) ─────────────────────────

// TestG6HandlerLineBudget covers the one budget test/hygiene does not own:
// 《测试怎么做》:23 handler ≤80 行. The 400/60/time.Now/init rules are covered there and are
// intentionally NOT re-implemented here.
func TestG6HandlerLineBudget(t *testing.T) {
	fset := token.NewFileSet()
	findings, err := archsupport.LongHandlers(fset, productionFiles(t), 80)
	if err != nil {
		t.Fatalf("measure handlers: %v", err)
	}
	requireNoFindings(t, "G6", findings)
}

// TestG6SingleCompositionRoot pins 03:289: func main only lives in cmd/.
func TestG6SingleCompositionRoot(t *testing.T) {
	fset := token.NewFileSet()
	findings, err := archsupport.MainFuncs(fset, productionFiles(t))
	if err != nil {
		t.Fatalf("scan main funcs: %v", err)
	}
	requireNoFindings(t, "G6", findings)
}

// TestG6ViolationHandlerAndMain are the corresponding violation samples: an 81-line
// handler and a func main outside cmd/ must both be reported.
func TestG6ViolationHandlerAndMain(t *testing.T) {
	root := t.TempDir()
	var body strings.Builder
	body.WriteString("package httpapi\n\nimport \"net/http\"\n\nfunc handleBig(w http.ResponseWriter, r *http.Request) {\n")
	for i := 0; i < 81; i++ {
		body.WriteString("\t_ = r\n")
	}
	body.WriteString("}\n")
	writeModuleFile(t, root, "internal/platform/httpapi/big.go", body.String())
	writeModuleFile(t, root, "internal/iam/main.go", "package iam\n\nfunc main() {}\n")

	files, err := archsupport.ProductionFiles(root)
	if err != nil {
		t.Fatalf("walk temp module: %v", err)
	}
	fset := token.NewFileSet()
	handlerFindings, err := archsupport.LongHandlers(fset, files, 80)
	if err != nil {
		t.Fatalf("measure handlers: %v", err)
	}
	requireFindings(t, "G6-violation-handler", handlerFindings, "handleBig")
	mainFindings, err := archsupport.MainFuncs(fset, files)
	if err != nil {
		t.Fatalf("scan main: %v", err)
	}
	requireFindings(t, "G6-violation-main", mainFindings, "func main outside cmd/")
}

// TestG6ViolationComplexity61LineFunc is violation sample ③ (400/60 budget, reusing
// the shared implementation): a 61-line function and a 401-line file must be reported.
func TestG6ViolationComplexity61LineFunc(t *testing.T) {
	root := t.TempDir()
	var fn strings.Builder
	fn.WriteString("package iam\n\nfunc longOne() int {\n\ttotal := 0\n")
	for i := 0; i < 60; i++ {
		fn.WriteString("\ttotal++\n")
	}
	fn.WriteString("\treturn total\n}\n")
	writeModuleFile(t, root, "internal/iam/long.go", fn.String())

	var huge strings.Builder
	huge.WriteString("package iam\n\n")
	for i := 0; i < 400; i++ {
		huge.WriteString("// filler\n")
	}
	writeModuleFile(t, root, "internal/iam/huge.go", huge.String())

	files, err := archsupport.ProductionFiles(root)
	if err != nil {
		t.Fatalf("walk temp module: %v", err)
	}
	fset := token.NewFileSet()
	funcFindings, err := archsupport.LongFuncs(fset, files, 60)
	if err != nil {
		t.Fatalf("measure funcs: %v", err)
	}
	requireFindings(t, "G6-violation-func61", funcFindings, "longOne")
	fileFindings := archsupport.LongFiles(files, 400)
	requireFindings(t, "G6-violation-file401", fileFindings, "huge.go")
}

// ───────────────────────── gate coverage guard ─────────────────────────

// TestGateCoverage fails when a gate silently stops inspecting anything (e.g. the
// walker returns nothing, the spec parse finds no path, or the domain map is empty).
func TestGateCoverage(t *testing.T) {
	files := productionFiles(t)
	if len(files) == 0 {
		t.Fatal("production file walker returned nothing")
	}
	entries := loadSQLC(t)
	if len(entries) == 0 {
		t.Fatal("sqlc config parsed to zero entries")
	}
	fset := token.NewFileSet()
	importFindings, err := archsupport.CheckImportDirection(fset, files)
	if err != nil {
		t.Fatalf("import scan: %v", err)
	}
	if len(importFindings) != 0 {
		t.Fatalf("real tree must be clean, got %v", importFindings)
	}
	summary, err := archsupport.ParseSpec("public", mustRead(t, filepath.Join(moduleRoot(t), "api", "openapi", "public.yaml")))
	if err != nil {
		t.Fatalf("parse public spec: %v", err)
	}
	if len(summary.Paths) == 0 || len(summary.OperationIDs) == 0 {
		t.Fatalf("public spec parsed to no paths/operationIds: %+v", summary)
	}
	t.Logf("coverage: %d production files, %d sqlc entries, %d public paths, %d public operationIds",
		len(files), len(entries), len(summary.Paths), len(summary.OperationIDs))
}

// ───────────────────────── helpers ─────────────────────────

// writeModuleFile writes a file into a temp module tree, creating parents.
func writeModuleFile(t *testing.T, root, relPath, content string) {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(relPath))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(full), err)
	}
	if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
		t.Fatalf("write %s: %v", relPath, err)
	}
}

func mustRead(t *testing.T, path string) []byte {
	t.Helper()
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return body
}

func keysOf(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for key := range m {
		out = append(out, key)
	}
	return out
}
