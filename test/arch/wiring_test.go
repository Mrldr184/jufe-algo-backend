package arch_test

// W3 — 装配完整性门禁（TestHandlerWiringComplete）。
//
// 背景：域实现了某个 operation，但组合根（cmd/server）没把该 handler 嵌进来时，
// 请求会被 cmd/server/*_unimplemented.go 里的 503 桩兜住 —— 接口"看起来缺失"，
// 实际是实现已在、装配漏了。检查器在 test/archsupport/wiring.go：
//
//	StrictServerInterface 方法集 − 域 handler 方法集 == 未实现桩方法集
//
// 本文件负责三件事：
//   1. 真实树必须干净（missing=0 extra=0）；
//   2. **嵌入提升**形态必须被认（域在 module.go 里包一层 struct{ *http.Handler }，
//      方法靠 Go 的嵌入提升暴露；跨包��同域））；
//   3. 反例能力：嵌入后仍缺方法 → 必须 FAIL；有实现却留桩 → 必须 FAIL 且点名方法。
//
// 基准（2026-12-08，commit 15eeb32）：private 40/27/13、public 11/6/5。
// 数字只 log 不断言：W3 收口会持续把桩清零，断言会把正常进展变成红。

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"jufe-algo/test/archsupport"
)

// realWiringConfig 指向本仓库的真实文件（所有可能提供 strict handler 的域）。
func realWiringConfig(t *testing.T) archsupport.WiringConfig {
	t.Helper()
	root := moduleRoot(t)
	domains := []string{"adm", "content", "culture", "export", "iam", "ojdata", "oji", "org", "task", "team"}
	dirs := make([]string, 0, len(domains))
	for _, domain := range domains {
		dirs = append(dirs, filepath.Join(root, "internal", domain))
	}
	return archsupport.WiringConfig{
		InterfaceFiles: map[string]string{
			"public":  filepath.Join(root, "api", "gen", "go", "public", "server.gen.go"),
			"private": filepath.Join(root, "api", "gen", "go", "private", "server.gen.go"),
		},
		HandlerDirs: dirs,
		RootDirs:    []string{filepath.Join(root, "cmd", "server")},
		// Stub files shrink with the migration: the private adapter is gone as of
		// W3d slice A (plugin authorizations are real handlers now), so only the
		// public sync-session slice remains.
		StubFiles: []string{
			filepath.Join(root, "cmd", "server", "public_unimplemented.go"),
		},
	}
}

// TestHandlerWiringComplete 断言真实树的装配与未实现桩完全对齐（PR 档，无 DB）。
func TestHandlerWiringComplete(t *testing.T) {
	report, err := archsupport.CheckHandlerWiring(realWiringConfig(t))
	if err != nil {
		t.Fatalf("check handler wiring: %v", err)
	}
	t.Logf("interface=%d wired=%d stubs=%d (missing=%d extra=%d)",
		len(report.InterfaceMethods), len(report.HandlerMethods), len(report.StubMethods),
		len(report.MissingStubs), len(report.ExtraStubs))

	for _, method := range report.MissingStubs {
		t.Errorf("装配缺失：接口方法 %s 既没有域 handler，也没有 503 桩（请求会 404/405）", method)
	}
	for _, method := range report.ExtraStubs {
		t.Errorf("假缺口：%s 已有域 handler，却仍保留 503 桩 —— 桩会盖住真实实现，请从 *_unimplemented.go 删除该桩", method)
	}
	if len(report.InterfaceMethods) == 0 {
		t.Fatalf("interface method set is empty; the checker is broken, not the tree")
	}
}

// TestHandlerWiringPromotion 覆盖**嵌入提升**形态（W3 修复的门禁缺陷）：
// 域在 module.go 里用 struct{ *inner.Handler } 暴露 handler，方法定义在内层类型上。
func TestHandlerWiringPromotion(t *testing.T) {
	t.Run("embedded-only wrapper counts as implemented", func(t *testing.T) {
		dir := writeEmbeddedTree(t, embeddedTree{
			ifaceMethods: []string{"GetAlpha", "GetBeta"},
			innerMethods: []string{"GetAlpha", "GetBeta"},
		})
		report, err := archsupport.CheckHandlerWiring(dir.config())
		if err != nil {
			t.Fatalf("check: %v", err)
		}
		if !report.OK() {
			t.Fatalf("嵌入提升必须被识别为已装配，missing=%v extra=%v", report.MissingStubs, report.ExtraStubs)
		}
		if len(report.HandlerMethods) != 2 {
			t.Fatalf("wired methods = %v, want [GetAlpha GetBeta]", report.HandlerMethods)
		}
	})

	t.Run("embedded type missing a method is still reported", func(t *testing.T) {
		dir := writeEmbeddedTree(t, embeddedTree{
			ifaceMethods: []string{"GetAlpha", "GetBeta"},
			innerMethods: []string{"GetAlpha"}, // 内层缺 GetBeta
		})
		report, err := archsupport.CheckHandlerWiring(dir.config())
		if err != nil {
			t.Fatalf("check: %v", err)
		}
		if report.OK() {
			t.Fatalf("嵌入类型缺方法时必须报缺失，否则门禁退化成永远通过")
		}
		if len(report.MissingStubs) != 1 || report.MissingStubs[0] != "GetBeta" {
			t.Fatalf("MissingStubs = %v, want [GetBeta]", report.MissingStubs)
		}
	})

	t.Run("same-package alias embedding resolves", func(t *testing.T) {
		// cmd/server cannot embed *content.PrivateHandler directly: IAM already owns
		// the embedded field name PrivateHandler, so CNT is renamed through a local
		// alias. Go treats the alias as the same type; the checker must too, or the
		// gate reports every CNT operation as unwired while the binary compiles.
		report, err := archsupport.CheckHandlerWiring(writeAliasedEmbedTree(t, []string{"GetAlpha", "GetBeta"}))
		if err != nil {
			t.Fatalf("check: %v", err)
		}
		if !report.OK() {
			t.Fatalf("同包别名嵌入必须算已装配，missing=%v extra=%v", report.MissingStubs, report.ExtraStubs)
		}
		if len(report.HandlerMethods) != 2 {
			t.Fatalf("wired methods = %v, want [GetAlpha GetBeta]", report.HandlerMethods)
		}
	})

	t.Run("alias to a missing type is still a gap", func(t *testing.T) {
		report, err := archsupport.CheckHandlerWiring(writeAliasedEmbedTree(t, []string{"GetAlpha", "GetMissing"}))
		if err != nil {
			t.Fatalf("check: %v", err)
		}
		if report.OK() {
			t.Fatal("别名解析不能把不存在的类型当成实现")
		}
		if len(report.MissingStubs) != 1 || report.MissingStubs[0] != "GetMissing" {
			t.Fatalf("MissingStubs = %v, want [GetMissing]", report.MissingStubs)
		}
	})

	t.Run("value and pointer embedding both resolve", func(t *testing.T) {
		for _, mode := range []string{"pointer", "value"} {
			dir := writeEmbeddedTree(t, embeddedTree{
				ifaceMethods: []string{"GetAlpha"},
				innerMethods: []string{"GetAlpha"},
				valueEmbed:   mode == "value",
			})
			report, err := archsupport.CheckHandlerWiring(dir.config())
			if err != nil {
				t.Fatalf("%s embed: %v", mode, err)
			}
			if !report.OK() {
				t.Fatalf("%s 嵌入未识别：missing=%v", mode, report.MissingStubs)
			}
		}
	})
}

// TestHandlerWiringCounterexamples 保留既有反例能力（不能因放宽而退化）。
func TestHandlerWiringCounterexamples(t *testing.T) {
	t.Run("handler implemented but stub kept", func(t *testing.T) {
		dir := writeFakeTree(t, fakeTree{
			ifaceMethods:   []string{"GetAlpha", "GetBeta"},
			handlerMethods: []string{"GetAlpha"},
			stubMethods:    []string{"GetAlpha", "GetBeta"},
		})
		report, err := archsupport.CheckHandlerWiring(dir.config())
		if err != nil {
			t.Fatalf("check: %v", err)
		}
		if report.OK() {
			t.Fatalf("a stub shadowing a real handler must fail the gate")
		}
		if len(report.ExtraStubs) != 1 || report.ExtraStubs[0] != "GetAlpha" {
			t.Fatalf("ExtraStubs = %v, want [GetAlpha]", report.ExtraStubs)
		}
	})

	t.Run("interface method without handler or stub", func(t *testing.T) {
		dir := writeFakeTree(t, fakeTree{
			ifaceMethods:   []string{"GetAlpha", "GetBeta"},
			handlerMethods: []string{"GetAlpha"},
			stubMethods:    []string{"GetBeta"},
		})
		report, err := archsupport.CheckHandlerWiring(dir.config())
		if err != nil {
			t.Fatalf("check: %v", err)
		}
		if !report.OK() {
			t.Fatalf("consistent tree must pass (missing=%v extra=%v)", report.MissingStubs, report.ExtraStubs)
		}
	})
}

// --- synthetic tree helpers -------------------------------------------------

type fakeTree struct {
	ifaceMethods   []string
	handlerMethods []string
	stubMethods    []string
}

type fakePaths struct {
	root    string
	iface   string
	handler string
	stub    string
}

func (p fakePaths) config() archsupport.WiringConfig {
	handlerDir := p.handler
	if handlerDir == "" {
		handlerDir = p.root // embedded fixtures: the whole fixture root is the handler tree
	}
	var stubs []string
	if p.stub != "" {
		stubs = []string{p.stub}
	}
	return archsupport.WiringConfig{
		InterfaceFiles: map[string]string{"private": p.iface},
		HandlerDirs:    []string{handlerDir},
		StubFiles:      stubs,
	}
}

// embeddedTree describes an outer wrapper that only embeds a cross-package handler.
type embeddedTree struct {
	ifaceMethods []string
	innerMethods []string
	valueEmbed   bool
}

func (t embeddedTree) config(root, iface string) archsupport.WiringConfig {
	return archsupport.WiringConfig{
		InterfaceFiles: map[string]string{"private": iface},
		HandlerDirs: []string{
			filepath.Join(root, "wrapper"),
			filepath.Join(root, "inner"),
		},
		StubFiles: nil,
	}
}

// writeFakeTree materialises a minimal Go tree that the AST checker can parse.
func writeFakeTree(t *testing.T, tree fakeTree) fakePaths {
	t.Helper()
	root := t.TempDir()
	iface := filepath.Join(root, "server.gen.go")
	handlerDir := filepath.Join(root, "internal", "demo")
	stub := filepath.Join(root, "unimplemented.go")
	if err := os.MkdirAll(handlerDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}

	if err := os.WriteFile(iface, []byte(interfaceSource(tree.ifaceMethods)), 0o644); err != nil {
		t.Fatalf("write interface: %v", err)
	}

	var b strings.Builder
	b.WriteString("package demo\n\ntype Handler struct{}\n")
	for _, method := range tree.handlerMethods {
		b.WriteString("\nfunc (h *Handler) " + method + "(ctx int) error { return nil }\n")
	}
	if err := os.WriteFile(filepath.Join(handlerDir, "handler.go"), []byte(b.String()), 0o644); err != nil {
		t.Fatalf("write handler: %v", err)
	}

	b.Reset()
	b.WriteString("package main\n\ntype stubs struct{}\n")
	for _, method := range tree.stubMethods {
		b.WriteString("\nfunc (s *stubs) " + method + "(ctx int) error { return nil }\n")
	}
	if err := os.WriteFile(stub, []byte(b.String()), 0o644); err != nil {
		t.Fatalf("write stubs: %v", err)
	}
	return fakePaths{root: root, iface: iface, handler: handlerDir, stub: stub}
}

// writeEmbeddedTree writes a cross-package embedding fixture:
//
//	wrapper/wrapper.go:  package wrapper; type Handler struct{ *inner.BindingHandler }
//	inner/inner.go:      package inner;   type BindingHandler struct{} + methods
func writeEmbeddedTree(t *testing.T, tree embeddedTree) fakePaths {
	t.Helper()
	root := t.TempDir()
	iface := filepath.Join(root, "server.gen.go")
	wrapperDir := filepath.Join(root, "wrapper")
	innerDir := filepath.Join(root, "inner")
	for _, dir := range []string{wrapperDir, innerDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", dir, err)
		}
	}
	if err := os.WriteFile(iface, []byte(interfaceSource(tree.ifaceMethods)), 0o644); err != nil {
		t.Fatalf("write interface: %v", err)
	}

	var inner strings.Builder
	inner.WriteString("package inner\n\ntype BindingHandler struct{}\n")
	for _, method := range tree.innerMethods {
		inner.WriteString("\nfunc (h *BindingHandler) " + method + "(ctx int) error { return nil }\n")
	}
	if err := os.WriteFile(filepath.Join(innerDir, "inner.go"), []byte(inner.String()), 0o644); err != nil {
		t.Fatalf("write inner: %v", err)
	}

	embed := "*inner.BindingHandler"
	if tree.valueEmbed {
		embed = "inner.BindingHandler"
	}
	wrapper := "package wrapper\n\nimport \"example/inner\"\n\n" +
		"type Handler struct{ " + embed + " }\n"
	if err := os.WriteFile(filepath.Join(wrapperDir, "wrapper.go"), []byte(wrapper), 0o644); err != nil {
		t.Fatalf("write wrapper: %v", err)
	}
	return fakePaths{root: root, iface: iface}
}

// interfaceSource renders a StrictServerInterface with the given methods.
func interfaceSource(methods []string) string {
	var b strings.Builder
	b.WriteString("package api\n\ntype StrictServerInterface interface {\n")
	for _, method := range methods {
		b.WriteString("\t" + method + "(ctx int) error\n")
	}
	b.WriteString("}\n")
	return b.String()
}

// writeAliasedEmbedTree builds a root that embeds the domain handler through a
// SAME-PACKAGE alias (the CNT field-name collision workaround in cmd/server).
func writeAliasedEmbedTree(t *testing.T, ifaceMethods []string) archsupport.WiringConfig {
	t.Helper()
	root := t.TempDir()
	iface := filepath.Join(root, "server.gen.go")
	domainDir := filepath.Join(root, "internal", "demo")
	rootDir := filepath.Join(root, "cmd", "server")
	for _, dir := range []string{domainDir, rootDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", dir, err)
		}
	}
	if err := os.WriteFile(iface, []byte(interfaceSource(ifaceMethods)), 0o644); err != nil {
		t.Fatalf("write interface: %v", err)
	}
	domain := "package demo\n\ntype Handler struct{}\n\n" +
		"func (h *Handler) GetAlpha(ctx int) error { return nil }\n" +
		"func (h *Handler) GetBeta(ctx int) error { return nil }\n"
	if err := os.WriteFile(filepath.Join(domainDir, "handler.go"), []byte(domain), 0o644); err != nil {
		t.Fatalf("write domain: %v", err)
	}
	wrapper := "package main\n\nimport \"example/demo\"\n\n" +
		"type contentHandler = demo.Handler\n\n" +
		"type tree struct{ *contentHandler }\n"
	if err := os.WriteFile(filepath.Join(rootDir, "tree.go"), []byte(wrapper), 0o644); err != nil {
		t.Fatalf("write root: %v", err)
	}
	return archsupport.WiringConfig{
		InterfaceFiles: map[string]string{"private": iface},
		HandlerDirs:    []string{domainDir},
		RootDirs:       []string{rootDir},
	}
}

// --- precise (root-scoped) mode -------------------------------------------------

// writeRootScopedTree builds: domain handler package + composition root + stub file.
// embedInRoot=false simulates a domain handler the root forgot to embed.
func writeRootScopedTree(t *testing.T, methods []string, embedInRoot bool) archsupport.WiringConfig {
	t.Helper()
	root := t.TempDir()
	iface := filepath.Join(root, "server.gen.go")
	domainDir := filepath.Join(root, "demo")
	rootDir := filepath.Join(root, "cmd", "server")
	stub := filepath.Join(rootDir, "unimplemented.go")
	for _, dir := range []string{domainDir, rootDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", dir, err)
		}
	}
	if err := os.WriteFile(iface, []byte(interfaceSource(methods)), 0o644); err != nil {
		t.Fatalf("write interface: %v", err)
	}
	var domain strings.Builder
	domain.WriteString("package demo\n\ntype Handler struct{}\n")
	for _, method := range methods {
		domain.WriteString("\nfunc (h *Handler) " + method + "(ctx int) error { return nil }\n")
	}
	if err := os.WriteFile(filepath.Join(domainDir, "handler.go"), []byte(domain.String()), 0o644); err != nil {
		t.Fatalf("write domain: %v", err)
	}
	var rootSrc strings.Builder
	rootSrc.WriteString("package main\n\nimport \"example/demo\"\n\n")
	if embedInRoot {
		rootSrc.WriteString("type tree struct{ *demo.Handler }\n")
	} else {
		rootSrc.WriteString("type tree struct{}\n")
	}
	if err := os.WriteFile(filepath.Join(rootDir, "tree.go"), []byte(rootSrc.String()), 0o644); err != nil {
		t.Fatalf("write root: %v", err)
	}
	var stubSrc strings.Builder
	stubSrc.WriteString("package main\n\ntype stubs struct{}\n")
	for _, method := range methods {
		stubSrc.WriteString("\nfunc (s *stubs) " + method + "(ctx int) error { return nil }\n")
	}
	if err := os.WriteFile(stub, []byte(stubSrc.String()), 0o644); err != nil {
		t.Fatalf("write stub: %v", err)
	}
	return archsupport.WiringConfig{
		InterfaceFiles: map[string]string{"private": iface},
		HandlerDirs:    []string{domainDir},
		StubFiles:      []string{stub},
		RootDirs:       []string{rootDir},
	}
}

// TestHandlerWiringRootScope 验证精确模式：只有被组合根**嵌入**的方法才算 wired。
func TestHandlerWiringRootScope(t *testing.T) {
	t.Run("embedded by root but stub kept is an alarm", func(t *testing.T) {
		report, err := archsupport.CheckHandlerWiring(writeRootScopedTree(t, []string{"GetAlpha"}, true))
		if err != nil {
			t.Fatalf("check: %v", err)
		}
		if len(report.ExtraStubs) != 1 || report.ExtraStubs[0] != "GetAlpha" {
			t.Fatalf("ExtraStubs = %v, want [GetAlpha]（已装配却留桩）", report.ExtraStubs)
		}
		if len(report.MissingStubs) != 0 {
			t.Fatalf("MissingStubs = %v, want none", report.MissingStubs)
		}
	})

	t.Run("implemented in domain but not embedded is not an alarm", func(t *testing.T) {
		report, err := archsupport.CheckHandlerWiring(writeRootScopedTree(t, []string{"GetAlpha"}, false))
		if err != nil {
			t.Fatalf("check: %v", err)
		}
		if len(report.ExtraStubs) != 0 {
			t.Fatalf("ExtraStubs = %v, want none（域实现了但组合根没嵌入，桩就是真实提供者）", report.ExtraStubs)
		}
		if len(report.MissingStubs) != 0 {
			t.Fatalf("MissingStubs = %v, want none（桩提供了）", report.MissingStubs)
		}
	})
}
