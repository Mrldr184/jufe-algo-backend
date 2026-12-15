package contract_test

// 独立验证（t23）· 私信接口 deprecated 过渡（契约纪律：先标 deprecated，下个版本删除）。
//
// 期望来源：private.yaml 的 5 个 operation（getConversations / postConversation /
// patchConversation / getConversationMessages / postConversationMessage）必须
// deprecated:true；同时路径、method 与 2xx 响应一律保留——删 path 会构成破坏性变更，
// 本轮只是过渡标记，不是下线删除。所有登录用户的行为保持不变（见 test/w5 的既有
// 私信用例，本文件不删任何既有用例）。
//
// 只读契约，不 import 产品代码。

import (
	"net/http"
	"testing"

	"jufe-algo/test/contractkit"
)

// privmsgOperation pins one conversation operation and the 2xx statuses it keeps.
type privmsgOperation struct {
	operationID string
	method      string
	path        string
	success     []int
}

// privmsgOperations is the exact private-message surface (《权限与可见性》).
func privmsgOperations() []privmsgOperation {
	return []privmsgOperation{
		{operationID: "getConversations", method: http.MethodGet, path: "/api/conversations", success: []int{http.StatusOK}},
		{operationID: "postConversation", method: http.MethodPost, path: "/api/conversations", success: []int{http.StatusOK, http.StatusCreated}},
		{operationID: "patchConversation", method: http.MethodPatch, path: "/api/conversations/{id}", success: []int{http.StatusOK}},
		{operationID: "getConversationMessages", method: http.MethodGet, path: "/api/conversations/{id}/messages", success: []int{http.StatusOK}},
		{operationID: "postConversationMessage", method: http.MethodPost, path: "/api/conversations/{id}/messages", success: []int{http.StatusCreated}},
	}
}

// TestPrivmsgOperationsAreDeprecatedButStillDeclared pins the transition contract.
func TestPrivmsgOperationsAreDeprecatedButStillDeclared(t *testing.T) {
	doc := privateSpec(t)
	for _, surface := range privmsgOperations() {
		op := qaOperation(t, doc, surface.operationID, surface.method, surface.path)
		if !op.Deprecated {
			t.Errorf("%s must be deprecated:true during the transition (下个版本才删除)", surface.operationID)
		}
		// 2xx 一律保留：不能为了标 deprecated 顺手删掉响应/改成错误。
		for _, status := range surface.success {
			response := op.Responses.Status(status)
			if response == nil || response.Value == nil {
				t.Errorf("%s must keep the %d response (behavior unchanged)", surface.operationID, status)
				continue
			}
			if len(response.Value.Content) == 0 {
				t.Errorf("%s %d must keep its JSON body (behavior unchanged)", surface.operationID, status)
			} else if _, ok := response.Value.Content["application/json"]; !ok {
				t.Errorf("%s %d body must stay application/json", surface.operationID, status)
			}
		}
	}
}

// TestPrivmsgOperationsReachableFromRoot pins that the deprecated-but-kept paths are
// still part of the merged document the router is generated from.
func TestPrivmsgOperationsReachableFromRoot(t *testing.T) {
	merged := spec(t)
	for _, surface := range privmsgOperations() {
		ref, err := contractkit.FindOperation(merged, surface.operationID)
		if err != nil {
			t.Errorf("root contract does not expose %s: %v", surface.operationID, err)
			continue
		}
		if ref.Method != surface.method || ref.Path != surface.path {
			t.Errorf("%s = %s %s, want %s %s",
				surface.operationID, ref.Method, ref.Path, surface.method, surface.path)
		}
		if !ref.Operation.Deprecated {
			t.Errorf("%s in the merged document must stay deprecated:true", surface.operationID)
		}
	}
}
