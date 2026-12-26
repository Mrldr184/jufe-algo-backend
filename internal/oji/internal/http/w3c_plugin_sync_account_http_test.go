package http_test

// account 显式 null 与缺省等价（旧插件兼容）；非字符串被严格解码拒绝，且不进入用例。

import (
	"net/http"
	"testing"

	"jufe-algo/internal/platform/problem"
)

func TestW3CCreateSessionAccountNullAndTypeValidation(t *testing.T) {
	fake := &fakeSyncUseCase{createGrant: sessionGrant(true, w3cSessionID, w3cDeviceToken)}
	server := newHTTPHarness(t, fake)

	nullBody := w3cCreateBody()
	nullBody["account"] = nil
	result := request(t, server, http.MethodPost, "/api/plugin/sync-sessions", nullBody, w3cSyncHeaders("device-token-plain"))
	if result.Status != http.StatusCreated {
		t.Fatalf("account null status = %d, want 201; body=%s", result.Status, result.Body)
	}
	if len(fake.createCalls) != 1 || fake.createCalls[0].Account != "" {
		t.Fatalf("Create account(nil) = %+v, want empty", fake.createCalls)
	}
	assertJSONContract(t, result, opCreateSession)

	badBody := w3cCreateBody()
	badBody["account"] = 123
	bad := request(t, server, http.MethodPost, "/api/plugin/sync-sessions", badBody, w3cSyncHeaders("device-token-plain"))
	assertProblem(t, bad, opCreateSession, http.StatusBadRequest, string(problem.InvalidArgument))
	if len(fake.createCalls) != 1 {
		t.Fatalf("non-string account reached use case: calls=%d", len(fake.createCalls))
	}
}
