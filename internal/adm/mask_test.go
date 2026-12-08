package adm

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestMaskDetailSensitiveKeys(t *testing.T) {
	keys := []string{
		"password", "Password", "PASSWORD_HASH", "passwd", "oldPasswd",
		"token", "accessToken", "csrf", "csrf_token",
		"email", "userEmail", "student_id", "studentId", "STUDENT_ID",
		"content_md", "contentMd", "body", "requestBody", "detail", "Nested_Detail",
	}
	for _, key := range keys {
		t.Run(key, func(t *testing.T) {
			masked := MaskDetail(map[string]any{key: "secret-value"})
			if masked[key] != MaskedValue {
				t.Fatalf("key %q = %#v, want %q", key, masked[key], MaskedValue)
			}
		})
	}
}

func TestMaskDetailKeepsNonSensitiveValues(t *testing.T) {
	input := map[string]any{
		"key":       "register.invite_code.teacher",
		"fields":    []any{"salt", "hash"},
		"count":     float64(3),
		"active":    true,
		"target_id": "0192f0c4-7a3b-7c4d-8e9f-0123456789ab",
	}
	masked := MaskDetail(input)
	if !reflect.DeepEqual(masked, input) {
		t.Fatalf("non-sensitive detail changed: got %#v, want %#v", masked, input)
	}
}

func TestMaskDetailNestedAndArrays(t *testing.T) {
	input := map[string]any{
		"meta": map[string]any{
			"password": "p@ss",
			"label":    "ok",
			"nested":   map[string]any{"student_id": "2202506881"},
		},
		"items": []any{
			map[string]any{"token": "abc", "name": "row"},
			"plain",
		},
	}
	masked := MaskDetail(input)
	meta := masked["meta"].(map[string]any)
	if meta["password"] != MaskedValue {
		t.Fatalf("nested password = %#v, want %q", meta["password"], MaskedValue)
	}
	if meta["label"] != "ok" {
		t.Fatalf("nested label = %#v, want ok", meta["label"])
	}
	nested := meta["nested"].(map[string]any)
	if nested["student_id"] != MaskedValue {
		t.Fatalf("deep student_id = %#v, want %q", nested["student_id"], MaskedValue)
	}
	items := masked["items"].([]any)
	first := items[0].(map[string]any)
	if first["token"] != MaskedValue || first["name"] != "row" {
		t.Fatalf("array object not masked correctly: %#v", first)
	}
	if items[1] != "plain" {
		t.Fatalf("array scalar = %#v, want plain", items[1])
	}
}

func TestMaskDetailPIIValues(t *testing.T) {
	tests := []struct {
		name  string
		value string
		want  string
	}{
		{name: "10 digit student number", value: "2202506881", want: MaskedValue},
		{name: "email", value: "student@example.com", want: MaskedValue},
		{name: "mixed case email", value: "Student.Name+tag@Example.COM", want: MaskedValue},
		{name: "7 digit student number is not a full student id", value: "2202506", want: "2202506"},
		{name: "9 digits", value: "220250688", want: "220250688"},
		{name: "11 digits", value: "22025068811", want: "22025068811"},
		{name: "email lookalike", value: "not-an-email@", want: "not-an-email@"},
		{name: "ordinary text", value: "register.invite_code.teacher", want: "register.invite_code.teacher"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			masked := MaskDetail(map[string]any{"value": tt.value})
			if masked["value"] != tt.want {
				t.Fatalf("value = %#v, want %#v", masked["value"], tt.want)
			}
		})
	}
}

func TestMaskDetailDepthBudget(t *testing.T) {
	// Root is level 1; containers up to level 4 are traversed, deeper values are
	// replaced wholesale so an entity graph cannot blow up the audit write.
	input := map[string]any{
		"a": map[string]any{
			"b": map[string]any{
				"c": map[string]any{
					"d": map[string]any{"password": "deep"},
				},
			},
		},
	}
	masked := MaskDetail(input)
	a := masked["a"].(map[string]any)
	b := a["b"].(map[string]any)
	c := b["c"].(map[string]any)
	if c["d"] != MaskedValue {
		t.Fatalf("level-5 container = %#v, want %q", c["d"], MaskedValue)
	}
}

func TestMaskDetailNodeBudget(t *testing.T) {
	items := make([]any, maxMaskNodes+10)
	for i := range items {
		items[i] = "plain"
	}
	masked := MaskDetail(map[string]any{"items": items})
	out := masked["items"].([]any)
	if len(out) != len(items) {
		t.Fatalf("array length changed: got %d, want %d", len(out), len(items))
	}
	if out[0] != "plain" {
		t.Fatalf("first element = %#v, want plain", out[0])
	}
	if out[len(out)-1] != MaskedValue {
		t.Fatalf("last element = %#v, want %q after the node budget", out[len(out)-1], MaskedValue)
	}
}

func TestMaskDetailDoesNotMutateInput(t *testing.T) {
	input := map[string]any{"password": "p@ss", "nested": map[string]any{"token": "t"}}
	_ = MaskDetail(input)
	if input["password"] != "p@ss" {
		t.Fatalf("input map was mutated: %#v", input)
	}
	if input["nested"].(map[string]any)["token"] != "t" {
		t.Fatalf("nested input map was mutated: %#v", input["nested"])
	}
}

func TestMaskDetailNil(t *testing.T) {
	if got := MaskDetail(nil); got == nil || len(got) != 0 {
		t.Fatalf("MaskDetail(nil) = %#v, want empty map", got)
	}
}

func TestMaskedDetail(t *testing.T) {
	tests := []struct {
		name    string
		raw     string
		want    string
		wantErr bool
	}{
		{name: "empty becomes empty object", raw: "", want: "{}"},
		{name: "null becomes empty object", raw: "null", want: "{}"},
		{name: "object is masked", raw: `{"password":"p@ss","count":2}`, want: `{"count":2,"password":"[REDACTED]"}`},
		{name: "array is rejected", raw: "[1,2]", wantErr: true},
		{name: "string is rejected", raw: "\"x\"", wantErr: true},
		{name: "invalid json is rejected", raw: "{", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := maskedDetail(json.RawMessage(tt.raw))
			if tt.wantErr {
				if err == nil {
					t.Fatalf("maskedDetail(%q) = %s, want error", tt.raw, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("maskedDetail(%q) error: %v", tt.raw, err)
			}
			var gotValue, wantValue any
			if err := json.Unmarshal(got, &gotValue); err != nil {
				t.Fatalf("decode got: %v", err)
			}
			if err := json.Unmarshal([]byte(tt.want), &wantValue); err != nil {
				t.Fatalf("decode want: %v", err)
			}
			if !reflect.DeepEqual(gotValue, wantValue) {
				t.Fatalf("maskedDetail(%q) = %s, want %s", tt.raw, got, tt.want)
			}
		})
	}
}

func TestMaskedDetailPreservesLargeNumbers(t *testing.T) {
	got, err := maskedDetail(json.RawMessage(`{"big":9007199254740993}`))
	if err != nil {
		t.Fatalf("maskedDetail = %v", err)
	}
	if !strings.Contains(string(got), "9007199254740993") {
		t.Fatalf("large integer lost precision: %s", got)
	}
}

func TestMaskDetailLargeStringValue(t *testing.T) {
	// A long non-sensitive string is preserved (only the structure budget is capped).
	long := strings.Repeat("a", 4096)
	if got := MaskDetail(map[string]any{"note": long})["note"]; got != long {
		t.Fatalf("long string changed: len=%d", len(got.(string)))
	}
}
