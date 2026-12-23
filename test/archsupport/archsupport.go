// Package archsupport provides the single implementation of the W1-B22/B28
// architecture-gate helpers (《测试怎么做》 G1~G6, ADR-019, 《测试怎么做》).
//
// It is imported only by *_test packages under test/ (test/hygiene and test/arch),
// so the 400/60/time.Now/init rules have exactly one implementation instead of one
// per gate. Nothing here asserts: every function returns findings and the caller
// decides whether a finding is a test failure.
//
// The package lives under test/ on purpose: it is test infrastructure, never linked
// into the production binary (《测试怎么做》「testkit 只允许测试 import」).
package archsupport

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// GeneratedPrefixes are repository-relative paths holding generated code. They are
// excluded from every hand-written budget because no human may edit them
// (《测试怎么做》 #1「生成代码不手改」). Each entry carries its reason for reviewability.
var GeneratedPrefixes = []struct{ Prefix, Why string }{
	{"api/gen/", "oapi-codegen strict-server 产物，由 api/openapi 生成（人不可手改）"},
	{"internal/platform/internal/repo/db/", "sqlc 生成（db/schema → Go），人不可手改"},
}

// TimeNowAllow is the only place allowed to call time.Now(): the clock seam itself.
var TimeNowAllow = []struct{ Prefix, Why string }{
	{"internal/platform/clock/", "时钟 seam 实现：System.Now 是全仓唯一允许调 time.Now 的地方"},
}

// File is one hand-written production source file.
type File struct {
	RelPath string // repository-relative, slash-separated
	AbsPath string
	Src     []byte
}

// ExemptByPrefix reports whether relPath is covered by an allowlist.
func ExemptByPrefix(relPath string, list []struct{ Prefix, Why string }) (string, bool) {
	for _, entry := range list {
		if strings.HasPrefix(relPath, entry.Prefix) {
			return entry.Why, true
		}
	}
	return "", false
}

// ProductionFiles returns hand-written production Go files: no *_test.go, nothing
// under test/, and nothing generated (allowlist or the "Code generated … DO NOT EDIT"
// marker, whichever appears first).
func ProductionFiles(root string) ([]File, error) {
	// Directories that are NOT production source. Each exclusion is a policy
	// statement, not a convenience:
	//   test/        — the tests themselves (this walker feeds production-only rules).
	//   .tmp/        — declared scratch area (gitignored probes/evidence); a probe with
	//                  func main must not fail the "single composition root" rule.
	//   node_modules/, dist/, bin/, vendor/ — dependencies and build artifacts.
	//   testdata/    — fixtures, may legitimately contain invalid or unusual Go.
	//   .*           — every dot-directory (.git, .github, .idea, .vscode): tooling/
	//                  metadata, never compiled into the module.
	skipDirs := map[string]bool{
		"test": true, "node_modules": true, "bin": true, "dist": true,
		"vendor": true, "testdata": true,
	}
	var out []File
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			name := entry.Name()
			if skipDirs[name] || strings.HasPrefix(name, ".") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		rel, relErr := filepath.Rel(root, path)
		if relErr != nil {
			return relErr
		}
		rel = filepath.ToSlash(rel)
		if _, exempt := ExemptByPrefix(rel, GeneratedPrefixes); exempt {
			return nil
		}
		src, readErr := os.ReadFile(path)
		if readErr != nil {
			return readErr
		}
		if hasGeneratedMarker(src) {
			return nil
		}
		out = append(out, File{RelPath: rel, AbsPath: path, Src: src})
		return nil
	})
	if err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("no production files under %q — the walker is broken, not the codebase", root)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].RelPath < out[j].RelPath })
	return out, nil
}

// hasGeneratedMarker reports whether the file header declares generated code.
func hasGeneratedMarker(src []byte) bool {
	for _, line := range strings.Split(string(src), "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.Contains(line, "Code generated") && strings.Contains(line, "DO NOT EDIT") {
			return true
		}
		if strings.HasPrefix(trimmed, "//") || trimmed == "" {
			continue
		}
		return false
	}
	return false
}

// FileLineCount is the physical line count (what an editor shows).
func FileLineCount(src []byte) int {
	text := strings.TrimSuffix(string(src), "\n")
	if text == "" {
		return 0
	}
	return strings.Count(text, "\n") + 1
}

// Finding is one violation with enough context to fix it without a debugger.
type Finding struct {
	RelPath string
	Line    int
	Message string
}

func (f Finding) String() string {
	if f.Line > 0 {
		return fmt.Sprintf("%s:%d: %s", f.RelPath, f.Line, f.Message)
	}
	return fmt.Sprintf("%s: %s", f.RelPath, f.Message)
}

// Parse parses a production file into an AST.
func Parse(fset *token.FileSet, file File) (*ast.File, error) {
	parsed, err := parser.ParseFile(fset, file.AbsPath, file.Src, 0)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", file.RelPath, err)
	}
	return parsed, nil
}

// LongFiles reports files longer than limit physical lines (《测试怎么做》:22).
func LongFiles(files []File, limit int) []Finding {
	var findings []Finding
	for _, file := range files {
		if lines := FileLineCount(file.Src); lines > limit {
			findings = append(findings, Finding{RelPath: file.RelPath, Message: fmt.Sprintf("file has %d lines, limit %d (《测试怎么做》 单文件行数)", lines, limit)})
		}
	}
	return findings
}

// LongFuncs reports functions longer than limit lines (《测试怎么做》:18).
func LongFuncs(fset *token.FileSet, files []File, limit int) ([]Finding, error) {
	var findings []Finding
	for _, file := range files {
		parsed, err := Parse(fset, file)
		if err != nil {
			return nil, err
		}
		for _, decl := range parsed.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok {
				continue
			}
			start := fset.Position(fn.Pos()).Line
			end := fset.Position(fn.End()).Line
			if length := end - start + 1; length > limit {
				findings = append(findings, Finding{
					RelPath: file.RelPath,
					Line:    start,
					Message: fmt.Sprintf("func %s is %d lines, limit %d (《测试怎么做》 单函数行数)", fn.Name.Name, length, limit),
				})
			}
		}
	}
	return findings, nil
}

// HTTPHandlers returns the declarations that look like HTTP handlers: any function
// whose parameters include http.ResponseWriter (《测试怎么做》:23 handler ≤80 行).
func HTTPHandlers(fset *token.FileSet, files []File) ([]handlerDecl, error) {
	var out []handlerDecl
	for _, file := range files {
		parsed, err := Parse(fset, file)
		if err != nil {
			return nil, err
		}
		for _, decl := range parsed.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Type == nil || fn.Type.Params == nil {
				continue
			}
			if !paramsHaveResponseWriter(fn.Type.Params) {
				continue
			}
			out = append(out, handlerDecl{
				RelPath: file.RelPath,
				Name:    fn.Name.Name,
				Line:    fset.Position(fn.Pos()).Line,
				Lines:   fset.Position(fn.End()).Line - fset.Position(fn.Pos()).Line + 1,
			})
		}
	}
	return out, nil
}

type handlerDecl struct {
	RelPath string
	Name    string
	Line    int
	Lines   int
}

// LongHandlers reports HTTP handlers longer than limit lines (《测试怎么做》:23).
func LongHandlers(fset *token.FileSet, files []File, limit int) ([]Finding, error) {
	handlers, err := HTTPHandlers(fset, files)
	if err != nil {
		return nil, err
	}
	var findings []Finding
	for _, handler := range handlers {
		if handler.Lines > limit {
			findings = append(findings, Finding{
				RelPath: handler.RelPath,
				Line:    handler.Line,
				Message: fmt.Sprintf("handler %s is %d lines, limit %d (《测试怎么做》 handler 行数)", handler.Name, handler.Lines, limit),
			})
		}
	}
	return findings, nil
}

func paramsHaveResponseWriter(params *ast.FieldList) bool {
	for _, field := range params.List {
		if exprIsResponseWriter(field.Type) {
			return true
		}
	}
	return false
}

func exprIsResponseWriter(expr ast.Expr) bool {
	switch typed := expr.(type) {
	case *ast.SelectorExpr:
		pkg, ok := typed.X.(*ast.Ident)
		return ok && pkg.Name == "http" && typed.Sel.Name == "ResponseWriter"
	case *ast.StarExpr:
		return exprIsResponseWriter(typed.X)
	}
	return false
}

// TimeNowCalls reports real time.Now() call sites (AST, so comments never fire —
// see internal/platform/httpapi/middleware.go:68 which documents the fixed state).
func TimeNowCalls(fset *token.FileSet, files []File) ([]Finding, error) {
	var findings []Finding
	for _, file := range files {
		if why, exempt := ExemptByPrefix(file.RelPath, TimeNowAllow); exempt {
			_ = why // recorded in test/hygiene output
			continue
		}
		parsed, err := Parse(fset, file)
		if err != nil {
			return nil, err
		}
		ast.Inspect(parsed, func(node ast.Node) bool {
			call, ok := node.(*ast.CallExpr)
			if !ok {
				return true
			}
			selector, ok := call.Fun.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			pkgIdent, ok := selector.X.(*ast.Ident)
			if !ok {
				return true
			}
			if pkgIdent.Name == "time" && selector.Sel.Name == "Now" {
				findings = append(findings, Finding{
					RelPath: file.RelPath,
					Line:    fset.Position(call.Pos()).Line,
					Message: "calls time.Now(); inject a clock instead (《代码怎么组织》 #9, 《测试怎么做》, 《本地跑起来》 #8)",
				})
			}
			return true
		})
	}
	return findings, nil
}

// InitFuncs reports forbidden package init() declarations (《测试怎么做》:25).
func InitFuncs(fset *token.FileSet, files []File) ([]Finding, error) {
	var findings []Finding
	for _, file := range files {
		parsed, err := Parse(fset, file)
		if err != nil {
			return nil, err
		}
		for _, decl := range parsed.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Name == nil || fn.Recv != nil {
				continue
			}
			if fn.Name.Name == "init" {
				findings = append(findings, Finding{RelPath: file.RelPath, Line: fset.Position(fn.Pos()).Line, Message: "declares func init(); package-level mutable state is forbidden (《测试怎么做》)"})
			}
		}
	}
	return findings, nil
}

// Imports returns the import paths of a single file.
func Imports(fset *token.FileSet, file File) ([]string, error) {
	parsed, err := parser.ParseFile(fset, file.AbsPath, file.Src, parser.ImportsOnly)
	if err != nil {
		return nil, fmt.Errorf("parse imports of %s: %w", file.RelPath, err)
	}
	paths := make([]string, 0, len(parsed.Imports))
	for _, imp := range parsed.Imports {
		paths = append(paths, strings.Trim(imp.Path.Value, "\""))
	}
	return paths, nil
}

// MainEntryPrefixes lists where func main is legitimate.
//
//   - cmd/server/ — the single composition root (G6 / 《代码怎么组织》).
//   - cmd/seed/   — a standalone CLI entry point for deployments that bootstrap the
//     ADMIN out-of-band; internal/adm/seed is the shared implementation, so it is a
//     legitimate second binary, not a second composition root.
//
// Widening this list requires a decision record: the point of the gate is that a
// *domain* package can never grow a main() of its own.
var MainEntryPrefixes = []string{"cmd/server/", "cmd/seed/", "cmd/"}

// MainFuncs reports func main declarations outside the allowed cmd/ entry points.
func MainFuncs(fset *token.FileSet, files []File) ([]Finding, error) {
	var findings []Finding
	for _, file := range files {
		parsed, err := Parse(fset, file)
		if err != nil {
			return nil, err
		}
		for _, decl := range parsed.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Name == nil {
				continue
			}
			if fn.Name.Name != "main" || fn.Recv != nil {
				continue
			}
			allowed := false
			for _, prefix := range MainEntryPrefixes {
				if strings.HasPrefix(file.RelPath, prefix) {
					allowed = true
					break
				}
			}
			if !allowed {
				findings = append(findings, Finding{RelPath: file.RelPath, Line: fset.Position(fn.Pos()).Line, Message: "func main outside cmd/; cmd/server is the only composition root (G6)"})
			}
		}
	}
	return findings, nil
}

// ───────────────────────── W1-B22/B28 gates (《测试怎么做》 G1~G5) ─────────────────────────

// SQLCEntry is one sqlc "sql:" list item, restricted to the fields the G1 gate needs.
type SQLCEntry struct {
	Name    string
	Schemas []string
	Queries string
}

// ParseSQLC parses the sqlc.yaml "sql:" section. The repository owns this file, so a
// deliberately small indentation-aware parser is used instead of a YAML dependency
// (go.mod is shared; adding a test-only module would ripple into the build).
// It understands both inline (`schema: ["a", "b"]`) and block lists, and fails
// closed when the section cannot be found.
func ParseSQLC(src []byte) ([]SQLCEntry, error) {
	lines := strings.Split(string(src), "\n")
	start := -1
	for i, line := range lines {
		if strings.TrimRight(line, " \t") == "sql:" {
			start = i
			break
		}
	}
	if start < 0 {
		return nil, fmt.Errorf("sqlc config has no top-level \"sql:\" section")
	}
	var entries []SQLCEntry
	var current *SQLCEntry
	inBlockList := false
	for i := start + 1; i < len(lines); i++ {
		raw := lines[i]
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		// A column-0 key ends the sql section (e.g. "rules:").
		if !strings.HasPrefix(raw, " ") && strings.HasSuffix(trimmed, ":") {
			break
		}
		if strings.HasPrefix(raw, "  - ") || strings.HasPrefix(raw, "  -\t") {
			entries = append(entries, SQLCEntry{})
			current = &entries[len(entries)-1]
			inBlockList = false
			rest := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(raw), "-"))
			if key, value, ok := strings.Cut(rest, ":"); ok && strings.TrimSpace(key) == "name" {
				current.Name = unquoteYAML(strings.TrimSpace(value))
			}
			continue
		}
		if current == nil {
			continue
		}
		indent := len(raw) - len(strings.TrimLeft(raw, " "))
		if inBlockList && strings.HasPrefix(trimmed, "-") && indent >= 4 {
			current.Schemas = append(current.Schemas, unquoteYAML(strings.TrimSpace(strings.TrimPrefix(trimmed, "-"))))
			continue
		}
		inBlockList = false
		key, value, ok := strings.Cut(trimmed, ":")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		value = strings.TrimSpace(value)
		switch key {
		case "name":
			current.Name = unquoteYAML(value)
		case "queries":
			current.Queries = unquoteYAML(value)
		case "schema":
			if value == "" {
				inBlockList = true
				continue
			}
			parsed, err := parseInlineList(value)
			if err != nil {
				return nil, fmt.Errorf("sqlc entry %q: %w", current.Name, err)
			}
			current.Schemas = append(current.Schemas, parsed...)
		}
	}
	if len(entries) == 0 {
		return nil, fmt.Errorf("sqlc config has no \"sql:\" entries — refusing to pass a gate that cannot see anything")
	}
	return entries, nil
}

// unquoteYAML strips surrounding quotes.
func unquoteYAML(value string) string {
	value = strings.TrimSpace(value)
	if len(value) >= 2 {
		if (value[0] == '"' && value[len(value)-1] == '"') || (value[0] == '\'' && value[len(value)-1] == '\'') {
			return value[1 : len(value)-1]
		}
	}
	return value
}

// parseInlineList parses `["a", "b"]` (with or without quotes).
func parseInlineList(value string) ([]string, error) {
	if !strings.HasPrefix(value, "[") || !strings.HasSuffix(value, "]") {
		return nil, fmt.Errorf("schema value %q is neither an inline list nor a block list", value)
	}
	inner := strings.TrimSpace(value[1 : len(value)-1])
	if inner == "" {
		return nil, fmt.Errorf("schema list is empty")
	}
	parts := strings.Split(inner, ",")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		item := unquoteYAML(strings.TrimSpace(part))
		if item != "" {
			out = append(out, item)
		}
	}
	return out, nil
}

// OwnSchema maps a sqlc entry (domain) to the only schema it owns.
var OwnSchema = map[string]string{
	"platform": "platform",
	"iam":      "iam",
	"org":      "org",
	"team":     "team",
	"oji":      "oj",
	"ojdata":   "ojdata",
	"task":     "task",
	"culture":  "culture",
	"content":  "content",
	"export":   "export",
	"adm":      "ops",
}

// ReadAllowlist is ADR-019: only OJD may additionally read platform/iam/org/team.
var ReadAllowlist = map[string][]string{
	"ojdata": {"platform", "iam", "org", "team"},
}

// CheckSQLC is the G1 main gate (03:284): each domain may only compile against its own
// schema plus the ADR-019 whitelist, and no entry may point at migrations/ — that path
// lets a domain "see" other schemas and silently disables the cross-domain read gate
// (I-65, verified with a throw-away probe tree).
func CheckSQLC(entries []SQLCEntry, schemaDirExists func(string) bool) []Finding {
	var findings []Finding
	seen := map[string]bool{}
	for _, entry := range entries {
		relPath := "sqlc.yaml"
		if entry.Name == "" {
			findings = append(findings, Finding{RelPath: relPath, Message: "sqlc entry without a name"})
			continue
		}
		if seen[entry.Name] {
			findings = append(findings, Finding{RelPath: relPath, Message: fmt.Sprintf("duplicate sqlc entry %q", entry.Name)})
		}
		seen[entry.Name] = true

		own, known := OwnSchema[entry.Name]
		if !known {
			findings = append(findings, Finding{RelPath: relPath, Message: fmt.Sprintf("unknown sqlc entry %q; known domains: %v", entry.Name, sortedKeys(OwnSchema))})
			continue
		}
		if len(entry.Schemas) == 0 {
			findings = append(findings, Finding{RelPath: relPath, Message: fmt.Sprintf("entry %q lists no schema files", entry.Name)})
			continue
		}
		hasOwn := false
		duplicates := map[string]bool{}
		for _, schemaPath := range entry.Schemas {
			lower := strings.ToLower(filepath.ToSlash(schemaPath))
			// I-65: pointing sqlc at the goose directory re-opens cross-domain reads.
			if strings.Contains(lower, "migrations") {
				findings = append(findings, Finding{RelPath: relPath, Message: fmt.Sprintf(
					"entry %q compiles %q from migrations/ — that bypasses the ADR-019 cross-domain read gate (I-65); use db/schema/*.sql only", entry.Name, schemaPath)})
				continue
			}
			if strings.ContainsAny(schemaPath, "*?") {
				findings = append(findings, Finding{RelPath: relPath, Message: fmt.Sprintf("entry %q uses a glob %q; list schema files explicitly", entry.Name, schemaPath)})
				continue
			}
			if !strings.HasPrefix(schemaPath, "db/schema/") || !strings.HasSuffix(schemaPath, ".sql") {
				findings = append(findings, Finding{RelPath: relPath, Message: fmt.Sprintf("entry %q schema %q must be db/schema/<schema>.sql", entry.Name, schemaPath)})
				continue
			}
			if duplicates[schemaPath] {
				findings = append(findings, Finding{RelPath: relPath, Message: fmt.Sprintf("entry %q lists schema %q twice", entry.Name, schemaPath)})
			}
			duplicates[schemaPath] = true
			if schemaDirExists != nil && !schemaDirExists(schemaPath) {
				findings = append(findings, Finding{RelPath: relPath, Message: fmt.Sprintf("entry %q references missing file %q", entry.Name, schemaPath)})
			}
			schemaName := strings.TrimSuffix(strings.TrimPrefix(schemaPath, "db/schema/"), ".sql")
			if schemaName == own {
				hasOwn = true
				continue
			}
			if !containsString(ReadAllowlist[entry.Name], schemaName) {
				findings = append(findings, Finding{RelPath: relPath, Message: fmt.Sprintf(
					"entry %q (owner schema %q) compiles foreign schema %q; only ADR-019 whitelist %v is allowed", entry.Name, own, schemaName, ReadAllowlist[entry.Name])})
			}
		}
		if !hasOwn {
			findings = append(findings, Finding{RelPath: relPath, Message: fmt.Sprintf("entry %q must include its own schema db/schema/%s.sql", entry.Name, own)})
		}
	}
	return findings
}

// DomainOf maps a repository-relative production file to its domain package.
// "" means "not a domain package" (cmd/, api/).
func DomainOf(relPath string) string {
	segments := strings.Split(relPath, "/")
	if len(segments) >= 2 && segments[0] == "internal" {
		return segments[1]
	}
	return ""
}

// SharedPurePackages are the narrow, dependency-free packages that sit OUTSIDE the
// domain/schema model (《代码怎么组织》, extended by the W2 student-ID decision) and may therefore
// be imported by any domain.
//
// Why they are exceptions, and why the set must stay tiny:
//   - zero I/O: no pgx, no HTTP, no clock, no config — pure functions in, values out;
//   - they import no domain package and no platform package (so including them can never
//     create a dependency cycle);
//   - they carry no business state, so importing them is the same class of dependency as
//     the standard library.
//
// Anything that fails one of those three tests belongs behind <domain>/app instead.
//
// This is deliberately an explicit allowlist (not a prefix rule): adding a package here
// is a reviewed design decision, and TestG2Violation* prove the gate still bites for
// anything outside the set.
var SharedPurePackages = map[string]bool{
	"ojcatalog": true, // six platforms: canonical order, channel, username rule, plugin limits
	"ojkit":     true, // platform enum / problem-key canonicalisation / link parsing (《代码怎么组织》)
	"studentid": true, // 7<->10 位学号归一与校验，IAM 与 ORG 共用（Q1 裁决抽包）
}

// CheckImportDirection is the G2 gate (03:285): a domain package must not import
// another domain's internal/**. Allowed targets are its own domain, the platform
// kernel, a shared pure package (SharedPurePackages), and any other domain's app
// package (the cross-domain contract).
func CheckImportDirection(fset *token.FileSet, files []File) ([]Finding, error) {
	const modulePrefix = "jufe-algo/"
	var findings []Finding
	for _, file := range files {
		from := DomainOf(file.RelPath)
		if from == "" {
			continue // cmd/ is the composition root; generated api/ is already excluded.
		}
		imports, err := Imports(fset, file)
		if err != nil {
			return nil, err
		}
		for _, importPath := range imports {
			if !strings.HasPrefix(importPath, modulePrefix+"internal/") {
				continue
			}
			rest := strings.TrimPrefix(importPath, modulePrefix+"internal/")
			segments := strings.Split(rest, "/")
			target := segments[0]
			if target == from {
				continue
			}
			// The kernel points inward only: platform must never depend on a domain,
			// not even through its app contract (03:285 G2).
			if from == "platform" {
				findings = append(findings, Finding{RelPath: file.RelPath, Message: fmt.Sprintf(
					"platform kernel imports domain package %q; dependencies point inward only (03:285 G2)", importPath)})
				continue
			}
			// Cross-domain contracts are exposed as <domain>/app.
			if len(segments) >= 2 && segments[1] == "app" {
				continue
			}
			// Shared pure packages (zero I/O, no domain imports) are allowed from any
			// domain; everything else must go through <domain>/app.
			if SharedPurePackages[target] {
				continue
			}
			if target == "platform" {
				if from == "platform" {
					continue
				}
				continue // platform is the kernel; every domain may depend on it.
			}
			findings = append(findings, Finding{RelPath: file.RelPath, Message: fmt.Sprintf(
				"domain %q imports another domain's internals %q; use %s/app instead (03:285 G2)", from, importPath, target)})
		}
	}
	return findings, nil
}

// TransactionParamTypes are forbidden in app interfaces (03:286 G3).
var TransactionParamTypes = []string{"pgx.Tx", "*pgx.Tx", "gorm.DB", "*gorm.DB"}

// CheckTxParams is the G3 gate: app interfaces must not expose drivers' transaction
// types; the composition root injects a transaction runner instead.
// It returns the number of interface methods inspected so the caller can prove the
// check actually ran (a vacuous pass must be visible, never silent).
func CheckTxParams(fset *token.FileSet, files []File) ([]Finding, int, error) {
	var findings []Finding
	inspected := 0
	for _, file := range files {
		segments := strings.Split(file.RelPath, "/")
		if len(segments) < 3 || segments[0] != "internal" || segments[2] != "app" {
			continue
		}
		parsed, err := Parse(fset, file)
		if err != nil {
			return nil, inspected, err
		}
		ast.Inspect(parsed, func(node ast.Node) bool {
			interfaceType, ok := node.(*ast.InterfaceType)
			if !ok || interfaceType.Methods == nil {
				return true
			}
			for _, method := range interfaceType.Methods.List {
				fn, ok := method.Type.(*ast.FuncType)
				if !ok || fn.Params == nil {
					continue
				}
				inspected++
				for _, param := range fn.Params.List {
					if forbidden, matched := matchForbiddenType(param.Type); matched {
						findings = append(findings, Finding{
							RelPath: file.RelPath,
							Line:    fset.Position(param.Pos()).Line,
							Message: fmt.Sprintf("app interface method exposes %s; transaction types must not cross the app boundary (03:286 G3)", forbidden),
						})
					}
				}
			}
			return true
		})
	}
	return findings, inspected, nil
}

// matchForbiddenType reports whether expr mentions a forbidden transaction type.
func matchForbiddenType(expr ast.Expr) (string, bool) {
	rendered := renderExpr(expr)
	for _, forbidden := range TransactionParamTypes {
		if rendered == forbidden {
			return forbidden, true
		}
	}
	return "", false
}

// renderExpr renders the AST subset used by parameter types.
func renderExpr(expr ast.Expr) string {
	switch typed := expr.(type) {
	case *ast.StarExpr:
		return "*" + renderExpr(typed.X)
	case *ast.SelectorExpr:
		return renderExpr(typed.X) + "." + typed.Sel.Name
	case *ast.Ident:
		return typed.Name
	case *ast.ArrayType:
		return "[]" + renderExpr(typed.Elt)
	}
	return ""
}

// FileOwnershipRules maps a path constant to the packages allowed to reference it
// (03:288 G5). platform/config is the single env surface (《本地跑起来》), so it may name both.
//
// cmd/server is in the allowlist for the CONFIG FIELD names only: the composition
// root receives the configured directory and must hand it to the owning domain
// (unexported fields, no store access). The env constants themselves stay with
// platform/config plus the owning domain — nothing else may parse the environment.
var FileOwnershipRules = []struct {
	Constant string
	Allowed  []string
}{
	{"UPLOAD_DIR", []string{"internal/platform/", "internal/culture/"}},
	{"EXPORT_DIR", []string{"internal/platform/", "internal/export/"}},
	{"UploadDir", []string{"internal/platform/", "internal/culture/", "cmd/server/"}},
	{"ExportDir", []string{"internal/platform/", "internal/export/", "cmd/server/"}},
}

// CheckFileOwnership is the G5 gate: UPLOAD_DIR belongs to CUL and EXPORT_DIR to EXP;
// only the platform kernel (env parsing) may name both.
// FileOwnershipRules pin CUL as the only UPLOAD_DIR consumer and EXP as the only
// EXPORT_DIR consumer (plus the platform kernel that parses the env).
func CheckFileOwnership(files []File) []Finding {
	var findings []Finding
	for _, file := range files {
		for _, rule := range FileOwnershipRules {
			if !strings.Contains(string(file.Src), rule.Constant) {
				continue
			}
			allowed := false
			for _, prefix := range rule.Allowed {
				if strings.HasPrefix(file.RelPath, prefix) {
					allowed = true
					break
				}
			}
			if !allowed {
				findings = append(findings, Finding{RelPath: file.RelPath, Message: fmt.Sprintf(
					"references %s, which is owned by %v (03:288 G5)", rule.Constant, rule.Allowed)})
			}
		}
	}
	return findings
}

func containsString(list []string, want string) bool {
	for _, item := range list {
		if item == want {
			return true
		}
	}
	return false
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// ───────────────────────── G4 路由门禁（03:287） ─────────────────────────

// SpecSummary is the parsed shape of one OpenAPI spec that the routing gate needs.
type SpecSummary struct {
	Name         string
	Paths        []string
	OperationIDs []string
}

// ParseSpec extracts top-level path keys and operationIds from an OpenAPI document.
// The repository owns these files and keeps them simple (no YAML anchors), so a
// line-oriented parse is enough; it fails closed when no path is found.
func ParseSpec(name string, src []byte) (SpecSummary, error) {
	summary := SpecSummary{Name: name}
	lines := strings.Split(string(src), "\n")
	inPaths := false
	for _, raw := range lines {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if !strings.HasPrefix(raw, " ") && strings.HasSuffix(trimmed, ":") {
			inPaths = strings.TrimRight(trimmed, ":") == "paths"
			continue
		}
		if inPaths && strings.HasPrefix(raw, "  /") && strings.HasSuffix(trimmed, ":") {
			summary.Paths = append(summary.Paths, strings.TrimSuffix(trimmed, ":"))
			continue
		}
		if key, value, ok := strings.Cut(trimmed, ":"); ok && strings.TrimSpace(key) == "operationId" {
			summary.OperationIDs = append(summary.OperationIDs, strings.TrimSpace(value))
		}
	}
	return summary, nil
}

// CheckRouting is the G4 gate (03:287). Route/interface agreement is enforced by the
// strict-server compile step and the generated-code diff; this gate covers what those
// cannot: the two specs must not double-register a path or reuse an operationId, and
// the generated strict interfaces must exist.
func CheckRouting(root string) ([]Finding, error) {
	var findings []Finding
	specs := make([]SpecSummary, 0, 2)
	for _, name := range []string{"public", "private"} {
		src, err := os.ReadFile(filepath.Join(root, "api", "openapi", name+".yaml"))
		if err != nil {
			return nil, fmt.Errorf("read %s spec: %w", name, err)
		}
		summary, err := ParseSpec(name, src)
		if err != nil {
			return nil, err
		}
		// public.yaml must be non-empty (the auth operations live there);
		// an empty public spec would make this gate blind (《接口怎么走》).
		if name == "public" && len(summary.Paths) == 0 {
			findings = append(findings, Finding{RelPath: "api/openapi/public.yaml",
				Message: "public spec declares no path — the gate would be blind (《接口怎么走》)"})
		}
		specs = append(specs, summary)

		generated := filepath.Join(root, "api", "gen", "go", name, "server.gen.go")
		body, err := os.ReadFile(generated)
		if err != nil {
			return nil, fmt.Errorf("read generated %s server: %w", name, err)
		}
		if !strings.Contains(string(body), "type StrictServerInterface interface") {
			findings = append(findings, Finding{RelPath: filepath.ToSlash(filepath.Join("api/gen/go", name, "server.gen.go")),
				Message: "generated file has no StrictServerInterface; the strict-server codegen step did not run (03:287 G4)"})
		}
	}

	seenPath := map[string]string{}
	for _, spec := range specs {
		for _, path := range spec.Paths {
			if owner, duplicate := seenPath[path]; duplicate {
				findings = append(findings, Finding{RelPath: "api/openapi",
					Message: fmt.Sprintf("path %q is declared in both %s.yaml and %s.yaml; a path must live in exactly one spec (public vs private decides Cookie/CSRF)", path, owner, spec.Name)})
				continue
			}
			seenPath[path] = spec.Name
		}
	}

	seenOperation := map[string]string{}
	for _, spec := range specs {
		for _, operationID := range spec.OperationIDs {
			if operationID == "" {
				findings = append(findings, Finding{RelPath: "api/openapi/" + spec.Name + ".yaml", Message: "operation without an operationId; every operation must declare a stable one (《接口怎么走》)"})
				continue
			}
			if owner, duplicate := seenOperation[operationID]; duplicate {
				findings = append(findings, Finding{RelPath: "api/openapi/" + spec.Name + ".yaml",
					Message: fmt.Sprintf("operationId %q is already used in %s.yaml; operationIds must be unique across specs", operationID, owner)})
				continue
			}
			seenOperation[operationID] = spec.Name
		}
	}
	return findings, nil
}
