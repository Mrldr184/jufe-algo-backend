package contract_test

// L4: 所有游标页对象的 last 语义——last 必须是必填字符串类型（不可为 null、非 nullable）：
// 能确定真实末页时返回真实末页 URL（如排行榜、班级成员）；仅前向 keyset 无法确定时
// 返回空字符串 ""（不能当 URL，不得拿 first/self/current 冒充）。prev/next 仍可为 null。

import (
	"slices"
	"strings"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"
)

// pageProperty resolves a property through allOf branches (Pages composed from
// components/page.yaml keep last there).
func pageProperty(schema *openapi3.Schema, name string) *openapi3.Schema {
	if schema == nil {
		return nil
	}
	if prop, ok := schema.Properties[name]; ok && prop != nil && prop.Value != nil {
		return prop.Value
	}
	for _, sub := range schema.AllOf {
		if sub != nil {
			if found := pageProperty(sub.Value, name); found != nil {
				return found
			}
		}
	}
	return nil
}

func pageRequires(schema *openapi3.Schema, name string) bool {
	if schema == nil {
		return false
	}
	if slices.Contains(schema.Required, name) {
		return true
	}
	for _, sub := range schema.AllOf {
		if sub != nil && pageRequires(sub.Value, name) {
			return true
		}
	}
	return false
}

func TestAllCursorPagesKeepNonNullStringLast(t *testing.T) {
	doc := privateSpec(t)
	checked := 0
	for name, ref := range doc.Components.Schemas {
		if !strings.HasSuffix(name, "Page") || ref == nil || ref.Value == nil {
			continue
		}
		schema := ref.Value
		items := pageProperty(schema, "items")
		if items == nil || !slices.Contains(items.Type.Slice(), "array") {
			continue // not a list page (no array items)
		}
		checked++
		for _, member := range []string{"self", "first", "prev", "next", "last"} {
			prop := pageProperty(schema, member)
			if prop == nil {
				t.Fatalf("%s.%s missing", name, member)
			}
			switch member {
			case "self", "first":
				if prop.Type == nil || !slices.Contains(prop.Type.Slice(), "string") || slices.Contains(prop.Type.Slice(), "null") {
					t.Fatalf("%s.%s must be a non-null string, got %v", name, member, prop.Type.Slice())
				}
			case "prev", "next":
				if prop.Type == nil || !slices.Contains(prop.Type.Slice(), "string") || !slices.Contains(prop.Type.Slice(), "null") {
					t.Fatalf("%s.%s must stay string|null, got %v", name, member, prop.Type.Slice())
				}
			case "last":
				if prop.Type == nil || len(prop.Type.Slice()) != 1 || prop.Type.Slice()[0] != "string" {
					t.Fatalf("%s.last must be a non-null string (never nullable/oneOf null), got %v", name, prop.Type.Slice())
				}
				if prop.Format != "uri-reference" {
					t.Fatalf("%s.last format = %q, want uri-reference", name, prop.Format)
				}
				if prop.OneOf != nil || prop.AnyOf != nil || prop.Nullable {
					t.Fatalf("%s.last must not use oneOf/anyOf/nullable", name)
				}
				desc := prop.Description
				if !strings.Contains(desc, "空字符串") {
					t.Fatalf("%s.last description = %q, want empty-string unknown semantics", name, desc)
				}
				if strings.Contains(name, "Rankings") {
					if !strings.Contains(desc, "真实末页") {
						t.Fatalf("RankingsPage.last description = %q, want real last-page semantics", desc)
					}
				}
			}
		}
		if !pageRequires(schema, "last") {
			t.Fatalf("%s.last must stay required (non-null string, never omitted)", name)
		}
	}
	if checked < 15 {
		t.Fatalf("only %d page schemas inspected; expected every cursor page to be covered", checked)
	}
}
