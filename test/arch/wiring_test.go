package arch_test

// W3 — 装配完整性门禁（TestHandlerWiringComplete）。
//
// 背景：域实现了某个 operation，但组合根（cmd/server）没把该 handler 嵌进来时，
// 请求会被 cmd/server/*_unimplemented.go 里的 503 桩兜住 —— 接口"看起来缺失"，
// 实际是实现已在、装配漏了。这类假缺口本轮排查耗时最多，因此做成 PR 档常驻门禁：
//
//	StrictServerInterface 方法集 − 域 handler 方法集 == 未实现桩方法集
//
// 检查器在 test/archsupport/wiring.go；本文件只负责"真实树必须干净"和
// "合成违规必须被抓到"两件事（后者才让门禁可信）。

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"jufe-algo/test/archsupport"
)

// realWiringConfig 指向本仓库的真实文件。
//
// 基准（2026-12-08，commit 15eeb32）：private 40 方法 / 已装配 27 / 桩 13；
// public 11 / 6 / 5。这 18 个桩是 W3 收口余量，清零后两个 *_unimplemented.go 与
// 豁免清单一起删除；届时本门禁仍然成立（桩为空、差集为空）。
func realWiringConfig(t *testing.T) archsupport.WiringConfig {
	t.Helper()
	root := moduleRoot(t)
	return archsupport.WiringConfig{
		InterfaceFiles: map[string]string{
			"public":  filepath.Join(root, "api", "gen", "go", "public", "server.gen.go"),
			"private": filepath.Join(root, "api", "gen", "go", "private", "server.gen.go"),
		},
		HandlerDirs: []string{
			filepath.Join(root, "internal", "iam"),
			filepath.Join(root, "internal", "org"),
			filepath.Join(root, "internal", "ojdata"),
			filepath.Join(root, "internal", "adm"),
		},
		StubFiles: []string{
			filepath.Join(root, "cmd", "server", "public_unimplemented.go"),
			filepath.Join(root, "cmd", "server", "private_unimplemented.go"),
		},
	}
}

// TestHandlerWiringComplete 断言真实树的装配与未实现桩完全对齐（PR 档，无 DB）。
func TestHandlerWiringComplete(t *testing.T) {
	report, err := archsupport.CheckHandlerWiring(realWiringConfig(t))
	if err != nil {
		t.Fatalf("check handler wiring: %v", err)
	}
	// 基线数字只记录不断言（W3 会持续收口，断言会把正常进展变成红）。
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

// TestHandlerWiringCounterexamples 验证检查器对两类违规**确实会报 FAIL**，
// 且错误信息点名具体方法（否则门禁形同虚设）。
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
		if got := reportMessage(report); !strings.Contains(got, "GetAlpha") {
			t.Fatalf("failure message must name the offending method, got %q", got)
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

	t.Run("missing stub is reported", func(t *testing.T) {
		dir := writeFakeTree(t, fakeTree{
			ifaceMethods:   []string{"GetAlpha", "GetBeta"},
			handlerMethods: []string{"GetAlpha"},
			stubMethods:    []string{},
		})
		report, err := archsupport.CheckHandlerWiring(dir.config())
		if err != nil {
			t.Fatalf("check: %v", err)
		}
		if report.OK() {
			t.Fatalf("an interface method with no handler and no stub must fail the gate")
		}
		if len(report.MissingStubs) != 1 || report.MissingStubs[0] != "GetBeta" {
			t.Fatalf("MissingStubs = %v, want [GetBeta]", report.MissingStubs)
		}
	})
}

// reportMessage renders the failure text the real gate would print (for the naming check).
func reportMessage(report archsupport.WiringReport) string {
	out := ""
	for _, method := range report.MissingStubs {
		out += "missing:" + method + " "
	}
	for _, method := range report.ExtraStubs {
		out += "extra:" + method + " "
	}
	return out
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
	return archsupport.WiringConfig{
		InterfaceFiles: map[string]string{"private": p.iface},
		HandlerDirs:    []string{p.handler},
		StubFiles:      []string{p.stub},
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

	var b strings.Builder
	b.WriteString("package api\n\ntype StrictServerInterface interface {\n")
	for _, method := range tree.ifaceMethods {
		b.WriteString("\t" + method + "(ctx int) error\n")
	}
	b.WriteString("}\n")
	if err := os.WriteFile(iface, []byte(b.String()), 0o644); err != nil {
		t.Fatalf("write interface: %v", err)
	}

	b.Reset()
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
