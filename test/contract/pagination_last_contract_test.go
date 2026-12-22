package contract_test

// L4: 所有游标页对象的 last 语义——前向 keyset 无法确定末页时必须能返回 null，
// prev/next/last 均为非空 URL 字符串或 null，且 last 仍为必填成员（JSON 中显式出现）。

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

func TestAllCursorPagesAllowNullLast(t *testing.T) {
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
			if member == "self" || member == "first" {
				if prop.Type == nil || !slices.Contains(prop.Type.Slice(), "string") || slices.Contains(prop.Type.Slice(), "null") {
					t.Fatalf("%s.%s must be a non-null string, got %v", name, member, prop.Type.Slice())
				}
				continue
			}
			if prop.Type == nil || !slices.Contains(prop.Type.Slice(), "string") || !slices.Contains(prop.Type.Slice(), "null") {
				t.Fatalf("%s.%s must be string|null, got %v", name, member, prop.Type.Slice())
			}
		}
		if !pageRequires(schema, "last") {
			t.Fatalf("%s.last must stay required (nullable, not omitted)", name)
		}
		if strings.Contains(name, "Rankings") {
			if desc := pageProperty(schema, "last").Description; !strings.Contains(desc, "真实末页") {
				t.Fatalf("RankingsPage.last description = %q, want real last-page semantics", desc)
			}
		}
	}
	if checked < 15 {
		t.Fatalf("only %d page schemas inspected; expected every cursor page to be covered", checked)
	}
}
