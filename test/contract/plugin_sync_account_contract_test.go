package contract_test

// L4：插件同步会话创建请求的可选 account 字段。它必须可选（旧插件不带也合法）、
// 只有 string + maxLength 64，且不能打开 additionalProperties。

import (
	"testing"

	"github.com/getkin/kin-openapi/openapi3"
)

func publicSyncSpec(t *testing.T) *openapi3.T {
	t.Helper()
	return loadContractFile(t, "public.yaml")
}

func TestPluginSyncSessionCreateAccountContract(t *testing.T) {
	doc := publicSyncSpec(t)
	ref, ok := doc.Components.Schemas["PluginSyncSessionCreateRequest"]
	if !ok || ref.Value == nil {
		t.Fatal("PluginSyncSessionCreateRequest missing from the public contract")
	}
	req := ref.Value
	account, ok := req.Properties["account"]
	if !ok || account.Value == nil {
		t.Fatal("PluginSyncSessionCreateRequest.account missing")
	}
	if account.Value.Type == nil || !account.Value.Type.Is("string") {
		t.Fatal("account must be a string")
	}
	if account.Value.MaxLength == nil || *account.Value.MaxLength != 64 {
		t.Fatalf("account.maxLength = %v, want 64", account.Value.MaxLength)
	}
	for _, name := range req.Required {
		if name == "account" {
			t.Fatal("account must stay optional for old plugins")
		}
	}
	for _, name := range []string{"platform", "request_id", "per_page", "remote_count"} {
		found := false
		for _, required := range req.Required {
			if required == name {
				found = true
			}
		}
		if !found {
			t.Fatalf("required member %q disappeared", name)
		}
	}
	if req.AdditionalProperties.Has == nil || *req.AdditionalProperties.Has {
		t.Fatal("PluginSyncSessionCreateRequest must keep additionalProperties:false")
	}
}
