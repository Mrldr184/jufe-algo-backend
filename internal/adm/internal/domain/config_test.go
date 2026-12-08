package domain

import (
	"strings"
	"testing"
)

func TestValidateConfigKey(t *testing.T) {
	valid := []string{
		"register.invite_code.teacher",
		"a",
		"cache.v1",
		"a_b.c_d.e_f",
	}
	for _, key := range valid {
		if err := ValidateConfigKey(key); err != nil {
			t.Errorf("ValidateConfigKey(%q) = %v, want nil", key, err)
		}
	}
	invalid := []string{"", "Register.x", "a..b", "a.", ".a", "a-b", "a b", "1a.b", strings.Repeat("a", MaxConfigKeyLength+1)}
	for _, key := range invalid {
		err := ValidateConfigKey(key)
		if err == nil {
			t.Errorf("ValidateConfigKey(%q) = nil, want error", key)
			continue
		}
		ruleErr, ok := err.(*Error)
		if !ok {
			t.Errorf("ValidateConfigKey(%q) error type = %T, want *Error", key, err)
			continue
		}
		if ruleErr.Code != CodeInvalidArgument {
			t.Errorf("ValidateConfigKey(%q) code = %s, want INVALID_ARGUMENT", key, ruleErr.Code)
		}
	}
}

func TestValidateConfigValueGeneric(t *testing.T) {
	tests := []struct {
		name    string
		value   map[string]any
		size    int
		wantErr bool
		code    Code
	}{
		{name: "empty object is allowed", value: map[string]any{}, size: 2},
		{name: "nested object allowed", value: map[string]any{"a": map[string]any{"b": 1}}, size: 20},
		{name: "nil is a 400", value: nil, size: 0, wantErr: true, code: CodeInvalidArgument},
		{name: "oversized is a 422", value: map[string]any{"a": 1}, size: MaxConfigValueBytes + 1, wantErr: true, code: CodeUnprocessable},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateConfigValue(ConfigValueGeneric, tt.value, tt.size)
			assertRuleError(t, err, tt.wantErr, tt.code)
		})
	}
}

func TestValidateTeacherInviteStructure(t *testing.T) {
	const validHash = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	valid := map[string]any{"salt": "aabbccdd", "hash": validHash}
	if err := ValidateConfigValue(ConfigValueTeacherInvite, valid, 100); err != nil {
		t.Fatalf("valid invite config rejected: %v", err)
	}
	tests := []struct {
		name  string
		value map[string]any
	}{
		{name: "missing hash", value: map[string]any{"salt": "aabb"}},
		{name: "extra field", value: map[string]any{"salt": "aabb", "hash": validHash, "updated_at": "x"}},
		{name: "salt not string", value: map[string]any{"salt": 12, "hash": validHash}},
		{name: "hash not string", value: map[string]any{"salt": "aabb", "hash": 12}},
		{name: "salt empty", value: map[string]any{"salt": "", "hash": validHash}},
		{name: "salt odd length", value: map[string]any{"salt": "abc", "hash": validHash}},
		{name: "salt not hex", value: map[string]any{"salt": "zzzz", "hash": validHash}},
		{name: "hash too short", value: map[string]any{"salt": "aabb", "hash": validHash[:62]}},
		{name: "hash too long", value: map[string]any{"salt": "aabb", "hash": validHash + "00"}},
		{name: "hash not hex", value: map[string]any{"salt": "aabb", "hash": strings.Repeat("z", 64)}},
		{name: "empty object", value: map[string]any{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateConfigValue(ConfigValueTeacherInvite, tt.value, 100)
			assertRuleError(t, err, true, CodeUnprocessable)
		})
	}
}

func TestValidateTeacherInviteAcceptsUppercaseHex(t *testing.T) {
	const upper = "0123456789ABCDEF0123456789ABCDEF0123456789ABCDEF0123456789ABCDEF"
	value := map[string]any{"salt": "AABB", "hash": upper}
	if err := ValidateConfigValue(ConfigValueTeacherInvite, value, 100); err != nil {
		t.Fatalf("uppercase hex invite config rejected: %v", err)
	}
}

// assertRuleError checks the optional error and its closed-vocabulary code.
func assertRuleError(t *testing.T, err error, wantErr bool, code Code) {
	t.Helper()
	if !wantErr {
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		return
	}
	if err == nil {
		t.Fatal("expected a rule error, got nil")
	}
	ruleErr, ok := err.(*Error)
	if !ok {
		t.Fatalf("error type = %T, want *Error", err)
	}
	if ruleErr.Code != code {
		t.Fatalf("code = %s, want %s", ruleErr.Code, code)
	}
}
