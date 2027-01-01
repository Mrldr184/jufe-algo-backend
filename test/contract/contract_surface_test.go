package contract_test

// L4 cross-cutting contract invariants: cursor `last` semantics, the ADMIN health
// surface, deprecated private-message transition, and destructive/roster surfaces.

import (
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"

	"jufe-algo/test/contractkit"
)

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

// TestCursorPageLastContract keeps every cursor Page non-null: last is a required
// uri-reference string (empty string when forward-only keyset cannot locate the
// last page; never null), prev/next stay string|null.
func TestCursorPageLastContract(t *testing.T) {
	doc := privateSpec(t)
	checked := 0
	for name, ref := range doc.Components.Schemas {
		if !strings.HasSuffix(name, "Page") || ref == nil || ref.Value == nil {
			continue
		}
		schema := ref.Value
		items := pageProperty(schema, "items")
		if items == nil || !slices.Contains(items.Type.Slice(), "array") {
			continue // not a list page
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
					t.Fatalf("%s.last must be a non-null string, got %v", name, prop.Type.Slice())
				}
				if prop.Format != "uri-reference" || prop.OneOf != nil || prop.AnyOf != nil || prop.Nullable {
					t.Fatalf("%s.last must be a plain uri-reference string", name)
				}
				if !strings.Contains(prop.Description, "空字符串") {
					t.Fatalf("%s.last description = %q, want empty-string unknown semantics", name, prop.Description)
				}
				if strings.Contains(name, "Rankings") && !strings.Contains(prop.Description, "真实末页") {
					t.Fatalf("%s.last description = %q, want real last-page semantics", name, prop.Description)
				}
			}
		}
		if !pageRequires(schema, "last") {
			t.Fatalf("%s.last must stay required", name)
		}
	}
	if checked < 15 {
		t.Fatalf("only %d page schemas inspected; expected every cursor page", checked)
	}
}

// TestAdminSystemHealthContract pins GET /api/admin/system/health: read-only GET
// surface, closed 200/401/403 statuses (degradation is body-only, never 503), exact
// health shape/enums, optional flexible `sources` block, and root reachability.
func TestAdminSystemHealthContract(t *testing.T) {
	doc := privateSpec(t)
	op := opOf(t, doc, "getAdminSystemHealth", http.MethodGet, "/api/admin/system/health")

	if op.RequestBody != nil {
		t.Error("getAdminSystemHealth must stay read-only (no request body)")
	}
	if len(op.Parameters) != 0 {
		t.Errorf("getAdminSystemHealth parameters = %v, want none", op.Parameters)
	}
	if item := doc.Paths.Value("/api/admin/system/health"); item == nil || len(item.Parameters) != 0 {
		t.Error("getAdminSystemHealth path-level parameters must be empty")
	}
	if !slices.Contains(op.Tags, "ops") {
		t.Errorf("getAdminSystemHealth tags = %v, want ops", op.Tags)
	}
	requireStatuses(t, "getAdminSystemHealth", op, "200", "401", "403")
	requireProblemResponse(t, "getAdminSystemHealth", op, http.StatusUnauthorized, http.StatusForbidden)

	schema := responseSchema(t, "getAdminSystemHealth", op, http.StatusOK)
	requireClosed(t, schema, "AdminSystemHealth")
	requireRequiredExact(t, schema, "AdminSystemHealth", "status", "db", "migration", "river", "version")
	requireEnumExact(t, "AdminSystemHealth.status", schema.Properties["status"].Value, "ok", "degraded")
	requireEnumExact(t, "AdminSystemHealth.db", schema.Properties["db"].Value, "ok", "down")
	requireType(t, "AdminSystemHealth.version", schema.Properties["version"].Value, "string")

	migration := schema.Properties["migration"].Value
	requireClosed(t, migration, "AdminSystemHealth.migration")
	requireRequiredExact(t, migration, "AdminSystemHealth.migration", "version", "ok")
	migrationVersion := migration.Properties["version"].Value
	requireIntegerSchema(t, "migration.version", migrationVersion)
	if migrationVersion.Format != "int64" {
		t.Errorf("migration.version format = %q, want int64", migrationVersion.Format)
	}
	requireType(t, "migration.ok", migration.Properties["ok"].Value, "boolean")
	river := schema.Properties["river"].Value
	requireClosed(t, river, "AdminSystemHealth.river")
	requireRequiredExact(t, river, "AdminSystemHealth.river", "queued")
	requireIntegerSchema(t, "river.queued", river.Properties["queued"].Value)

	// sources is an optional backward-compatible addition; each item carries all six
	// freshness members (empty timestamps/errors stay nullable).
	requireOptional(t, schema, "AdminSystemHealth", "sources")
	sourcesRef := schema.Properties["sources"]
	if sourcesRef == nil || sourcesRef.Value == nil || sourcesRef.Value.Type == nil || !sourcesRef.Value.Type.Is("array") ||
		sourcesRef.Value.Items == nil || sourcesRef.Value.Items.Value == nil {
		t.Fatal("AdminSystemHealth.sources must be an array with item schema")
	}
	source := sourcesRef.Value.Items.Value
	requireClosed(t, source, "AdminSystemHealthSource")
	requireRequiredExact(t, source, "AdminSystemHealthSource",
		"platform", "status", "last_upstream_at", "checked_at", "consecutive_empty", "last_error")
	requireEnumExact(t, "AdminSystemHealthSource.status", source.Properties["status"].Value, "ok", "stale", "unknown")
	requireType(t, "AdminSystemHealthSource.platform", source.Properties["platform"].Value, "string")
	requireIntegerSchema(t, "AdminSystemHealthSource.consecutive_empty", source.Properties["consecutive_empty"].Value)
	for _, nullable := range []string{"last_upstream_at", "checked_at", "last_error"} {
		requireType(t, "AdminSystemHealthSource."+nullable, source.Properties[nullable].Value, "string", "null")
	}

	merged := spec(t)
	if ref, err := contractkit.FindOperation(merged, "getAdminSystemHealth"); err != nil {
		t.Fatalf("root contract does not expose getAdminSystemHealth: %v", err)
	} else if ref.Method != http.MethodGet || ref.Path != "/api/admin/system/health" || ref.Operation.Deprecated {
		t.Fatalf("getAdminSystemHealth = %s %s deprecated=%v", ref.Method, ref.Path, ref.Operation.Deprecated)
	}
	if merged.Paths.Value("/healthz") != nil || doc.Paths.Value("/healthz") != nil {
		t.Error("/healthz must stay outside the API contract (local-only probe)")
	}
}

// TestPrivmsgDeprecatedSurface keeps the five private-message operations declared,
// reachable from root and marked deprecated without dropping their 2xx JSON bodies.
func TestPrivmsgDeprecatedSurface(t *testing.T) {
	doc := privateSpec(t)
	merged := spec(t)
	for _, surface := range []struct {
		id           string
		method, path string
		success      []int
	}{
		{"getConversations", http.MethodGet, "/api/conversations", []int{http.StatusOK}},
		{"postConversation", http.MethodPost, "/api/conversations", []int{http.StatusOK, http.StatusCreated}},
		{"patchConversation", http.MethodPatch, "/api/conversations/{id}", []int{http.StatusOK}},
		{"getConversationMessages", http.MethodGet, "/api/conversations/{id}/messages", []int{http.StatusOK}},
		{"postConversationMessage", http.MethodPost, "/api/conversations/{id}/messages", []int{http.StatusCreated}},
	} {
		op := opOf(t, doc, surface.id, surface.method, surface.path)
		if !op.Deprecated {
			t.Errorf("%s must be deprecated:true during the transition", surface.id)
		}
		for _, status := range surface.success {
			response := op.Responses.Status(status)
			if response == nil || response.Value == nil || response.Value.Content == nil {
				t.Errorf("%s must keep the %d JSON response", surface.id, status)
				continue
			}
			if _, ok := response.Value.Content["application/json"]; !ok {
				t.Errorf("%s %d body must stay application/json", surface.id, status)
			}
		}
		ref, err := contractkit.FindOperation(merged, surface.id)
		if err != nil {
			t.Errorf("root contract does not expose %s: %v", surface.id, err)
			continue
		}
		if ref.Method != surface.method || ref.Path != surface.path || !ref.Operation.Deprecated {
			t.Errorf("%s in root = %s %s deprecated=%v, want %s %s deprecated",
				surface.id, ref.Method, ref.Path, ref.Operation.Deprecated, surface.method, surface.path)
		}
	}
}

// TestDestructiveAndRosterContracts pins closed status sets, no-409-on-delete,
// CSRF/confirm_title safety constraints, request schema limits and problem media types.
func TestDestructiveAndRosterContracts(t *testing.T) {
	doc := privateSpec(t)

	t.Run("deleteCultureArticle", func(t *testing.T) {
		op := opOf(t, doc, "deleteCultureArticle", http.MethodDelete, "/api/culture/articles/{id}")
		requireStatuses(t, "deleteCultureArticle", op, "204", "400", "401", "403", "404", "422")
		requireNoContent(t, "deleteCultureArticle", op, http.StatusNoContent)
		requireProblemResponse(t, "deleteCultureArticle", op, 400, 401, 403, 404, 422)
		confirm := parameterOf(t, doc, "deleteCultureArticle", "query", "confirm_title")
		if confirm.Required {
			t.Error("deleteCultureArticle.confirm_title must stay optional in contract (server enforces 422)")
		}
		requireStringLimits(t, "deleteCultureArticle", "confirm_title", confirm, 1, 200)
		requireCSRF(t, doc, "deleteCultureArticle")
		idParam := parameterOf(t, doc, "deleteCultureArticle", "path", "id")
		if idParam.Schema == nil || idParam.Schema.Value == nil || idParam.Schema.Value.Format != "uuid" {
			t.Error("deleteCultureArticle.id must stay a uuid path parameter")
		}
	})

	t.Run("postRosterStudent", func(t *testing.T) {
		op := opOf(t, doc, "postRosterStudent", http.MethodPost, "/api/roster-students")
		requireStatuses(t, "postRosterStudent", op, "201", "400", "401", "403", "409", "422")
		requireProblemResponse(t, "postRosterStudent", op, 400, 401, 403, 409, 422)
		requireCSRF(t, doc, "postRosterStudent")
		schema := requestSchema(t, "postRosterStudent", op)
		requireClosed(t, schema, "RosterStudentCreateRequest")
		requireRequiredExact(t, schema, "RosterStudentCreateRequest", "student_id", "name", "college", "major")
		requireProperties(t, schema, "RosterStudentCreateRequest",
			"student_id", "name", "college", "major", "admin_class_id", "elective_class_id")
		if got := schema.Properties["student_id"].Value.Pattern; got != `^[0-9]{10}$` {
			t.Errorf("student_id.pattern = %q, want 10-digit pattern", got)
		}
		requireStringLimitsSchema(t, "name", schema.Properties["name"].Value, 1, 64)
		for _, field := range []string{"college", "major"} {
			if s := schema.Properties[field].Value; s.MaxLength == nil || *s.MaxLength != 128 {
				t.Errorf("%s.maxLength = %v, want 128", field, s.MaxLength)
			}
		}
		for _, field := range []string{"admin_class_id", "elective_class_id"} {
			prop := schema.Properties[field].Value
			if prop.Format != "uuid" || !slices.Contains(prop.Type.Slice(), "null") {
				t.Errorf("%s must be nullable uuid, got format=%q types=%v", field, prop.Format, prop.Type.Slice())
			}
		}
		roster := schemaOf(t, doc, "RosterStudent")
		requireClosed(t, roster, "RosterStudent")
		requireRequiredExact(t, roster, "RosterStudent",
			"student_id", "name", "college", "major", "claimed", "created_at", "updated_at")
		requireProperties(t, roster, "RosterStudent", "admin_class", "elective_class", "account")
		requireType(t, "RosterStudent.claimed", roster.Properties["claimed"].Value, "boolean")
		for _, field := range []string{"admin_class", "elective_class"} {
			requireOneOfRefAndNull(t, doc, "RosterStudent."+field, roster.Properties[field].Value, "ClassRef")
		}
		requireOneOfRefAndNull(t, doc, "RosterStudent.account", roster.Properties["account"].Value, "RosterStudentAccount")
		requireResponseRef(t, doc, "postRosterStudent", http.StatusCreated, "RosterStudent")
	})

	t.Run("putRosterStudent", func(t *testing.T) {
		op := opOf(t, doc, "putRosterStudent", http.MethodPut, "/api/roster-students/{studentId}")
		requireStatuses(t, "putRosterStudent", op, "200", "400", "401", "403", "404", "422")
		requireProblemResponse(t, "putRosterStudent", op, 400, 401, 403, 404, 422)
		requireCSRF(t, doc, "putRosterStudent")
		studentID := parameterOf(t, doc, "putRosterStudent", "path", "studentId")
		if !studentID.Required || studentID.Schema == nil || studentID.Schema.Value == nil ||
			studentID.Schema.Value.Pattern != `^[0-9]{10}$` {
			t.Error("putRosterStudent.studentId must be a required 10-digit path parameter")
		}
		schema := requestSchema(t, "putRosterStudent", op)
		requireClosed(t, schema, "RosterStudentUpdateRequest")
		requireRequiredExact(t, schema, "RosterStudentUpdateRequest",
			"name", "college", "major", "admin_class_id", "elective_class_id")
		if _, ok := schema.Properties["student_id"]; ok {
			t.Error("RosterStudentUpdateRequest must not accept student_id")
		}
		requireResponseRef(t, doc, "putRosterStudent", http.StatusOK, "RosterStudent")
	})

	t.Run("deleteRosterStudent", func(t *testing.T) {
		op := opOf(t, doc, "deleteRosterStudent", http.MethodDelete, "/api/roster-students/{studentId}")
		requireStatuses(t, "deleteRosterStudent", op, "204", "400", "401", "403", "404")
		requireNoContent(t, "deleteRosterStudent", op, http.StatusNoContent)
		requireProblemResponse(t, "deleteRosterStudent", op, 400, 401, 403, 404)
		requireCSRF(t, doc, "deleteRosterStudent")
	})

	t.Run("getRosterStudents", func(t *testing.T) {
		op := opOf(t, doc, "getRosterStudents", http.MethodGet, "/api/roster-students")
		requireStatuses(t, "getRosterStudents", op, "200", "400", "401", "403", "404", "422")
		requireProblemResponse(t, "getRosterStudents", op, 400, 401, 403, 404, 422)
		kind := parameterOf(t, doc, "getRosterStudents", "query", "kind")
		if kind.Schema == nil || kind.Schema.Value == nil {
			t.Fatal("getRosterStudents.kind has no schema")
		}
		requireEnumContains(t, "getRosterStudents.kind", kind.Schema.Value, "ADMIN", "ELECTIVE")
		classID := parameterOf(t, doc, "getRosterStudents", "query", "class_id")
		if classID.Schema == nil || classID.Schema.Value == nil || classID.Schema.Value.Format != "uuid" {
			t.Error("getRosterStudents.class_id must be a uuid")
		}
		requireStringLimits(t, "getRosterStudents", "keyword", parameterOf(t, doc, "getRosterStudents", "query", "keyword"), 1, 32)
		parameterOf(t, doc, "getRosterStudents", "query", "limit")
		parameterOf(t, doc, "getRosterStudents", "query", "cursor")
		requireResponseRef(t, doc, "getRosterStudents", http.StatusOK, "RosterStudentsPage")
		requirePageItemsRef(t, doc, "RosterStudentsPage", "RosterStudent")
	})

	t.Run("postRosterClear", func(t *testing.T) {
		op := opOf(t, doc, "postRosterClear", http.MethodPost, "/api/roster-clear")
		requireStatuses(t, "postRosterClear", op, "200", "400", "401", "403", "404", "409", "422")
		requireProblemResponse(t, "postRosterClear", op, 400, 401, 403, 404, 409, 422)
		requireCSRF(t, doc, "postRosterClear")
		schema := requestSchema(t, "postRosterClear", op)
		requireClosed(t, schema, "RosterClearRequest")
		requireRequiredExact(t, schema, "RosterClearRequest", "kind", "mode")
		requireProperties(t, schema, "RosterClearRequest", "kind", "class_id", "keyword", "mode", "dry_run")
		requireEnumExact(t, "RosterClearRequest.kind", schema.Properties["kind"].Value, "ADMIN", "ELECTIVE")
		requireEnumExact(t, "RosterClearRequest.mode", schema.Properties["mode"].Value, "DETACH", "DELETE_ROWS")
		requireNullableStringLimits(t, "RosterClearRequest.keyword", schema.Properties["keyword"].Value, 1, 32)
		result := schemaOf(t, doc, "RosterClearResult")
		requireClosed(t, result, "RosterClearResult")
		requireRequiredExact(t, result, "RosterClearResult",
			"scope", "dry_run", "matched_rows", "detached_rows", "deleted_rows", "memberships_cleared", "claimed_rows")
		requireType(t, "RosterClearResult.dry_run", result.Properties["dry_run"].Value, "boolean")
		for _, field := range []string{"matched_rows", "detached_rows", "deleted_rows", "memberships_cleared", "claimed_rows"} {
			requireIntegerSchema(t, "RosterClearResult."+field, result.Properties[field].Value)
		}
		requirePropertyRef(t, doc, "RosterClearResult", result, "scope", "RosterClearScope")
		requireResponseRef(t, doc, "postRosterClear", http.StatusOK, "RosterClearResult")
		scope := schemaOf(t, doc, "RosterClearScope")
		requireClosed(t, scope, "RosterClearScope")
		requireRequiredExact(t, scope, "RosterClearScope", "kind")
		requireProperties(t, scope, "RosterClearScope", "kind", "class_id", "keyword")
		requireEnumExact(t, "RosterClearScope.kind", scope.Properties["kind"].Value, "ADMIN", "ELECTIVE")
		requireNullableType(t, "RosterClearScope.class_id", scope.Properties["class_id"].Value, "string")
		requireFormat(t, "RosterClearScope.class_id", scope.Properties["class_id"].Value, "uuid")
		requireNullableType(t, "RosterClearScope.keyword", scope.Properties["keyword"].Value, "string")
	})

	t.Run("deleteTask", func(t *testing.T) {
		op := opOf(t, doc, "deleteTask", http.MethodDelete, "/api/tasks/{id}")
		requireStatuses(t, "deleteTask", op, "204", "400", "401", "403", "404", "422")
		requireNoContent(t, "deleteTask", op, http.StatusNoContent)
		requireProblemResponse(t, "deleteTask", op, 400, 401, 403, 404, 422)
		confirm := parameterOf(t, doc, "deleteTask", "query", "confirm_title")
		if !confirm.Required {
			t.Error("deleteTask.confirm_title must be required")
		}
		requireStringLimits(t, "deleteTask", "confirm_title", confirm, 1, 200)
		requireCSRF(t, doc, "deleteTask")
	})

	t.Run("rootReachability", func(t *testing.T) {
		merged := spec(t)
		for _, tc := range []struct{ id, method, path string }{
			{"deleteCultureArticle", http.MethodDelete, "/api/culture/articles/{id}"},
			{"postRosterStudent", http.MethodPost, "/api/roster-students"},
			{"putRosterStudent", http.MethodPut, "/api/roster-students/{studentId}"},
			{"deleteRosterStudent", http.MethodDelete, "/api/roster-students/{studentId}"},
			{"getRosterStudents", http.MethodGet, "/api/roster-students"},
			{"postRosterClear", http.MethodPost, "/api/roster-clear"},
			{"deleteTask", http.MethodDelete, "/api/tasks/{id}"},
		} {
			opOf(t, merged, tc.id, tc.method, tc.path)
		}
	})
}
