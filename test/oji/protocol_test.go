package oji_test

// W3 独立测试（第二段）· 插件协议版本闸门谓词（《数据从哪里来》；闸门本体在
// internal/oji/internal/http，HTTP 级 426/400 由该包的 TestPluginProtocolGate 锁定）。
//
// 本用例只从模块公开面锁定闸门使用的纯谓词：缺失头由 gate 直接 426，低于最低版本由
// ProtocolOK 判 426。PR 档可跑：无 DSN。

import (
	"testing"

	"jufe-algo/internal/oji"
)

func TestW3CProtocolVersionGatePredicate(t *testing.T) {
	for version, want := range map[int]bool{-1: false, 0: false, 1: true, 2: true, 99: true} {
		if got := oji.ProtocolOK(version); got != want {
			t.Fatalf("oji.ProtocolOK(%d) = %v，want %v（最低协议 1）", version, got, want)
		}
	}
	// public.yaml PluginProtocolVersion.minimum = 1：0/负数必须被 426 拒绝。
}
