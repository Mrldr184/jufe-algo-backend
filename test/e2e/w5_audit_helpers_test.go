//go:build integration

package e2e_test

// W5-07 audit-row assertion helpers shared by the TASK/TEAM/IAM e2e tests.

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// ---------------------------------------------------------------------------
// 审计行断言
// ---------------------------------------------------------------------------

// w5AuditRow is one ops.operation_logs row (all columns are nullable except name).
type w5AuditRow struct {
	ActorID   *string
	ActorName string
	ActorRole *string
	RequestID *string
	Detail    string
}

// w5AuditRows reads every row of one action+target in insertion order.
func w5AuditRows(t *testing.T, conn *pgx.Conn, action, targetID string) []w5AuditRow {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	rows, err := conn.Query(ctx, `
		SELECT actor_id::text, actor_name, actor_role, request_id, detail::text
		FROM ops.operation_logs WHERE action = $1 AND target_id = $2
		ORDER BY created_at, id`, action, targetID)
	if err != nil {
		t.Fatalf("query audit %s/%s: %v", action, targetID, err)
	}
	defer rows.Close()
	var out []w5AuditRow
	for rows.Next() {
		var row w5AuditRow
		if err := rows.Scan(&row.ActorID, &row.ActorName, &row.ActorRole, &row.RequestID, &row.Detail); err != nil {
			t.Fatalf("scan audit %s/%s: %v", action, targetID, err)
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate audit %s/%s: %v", action, targetID, err)
	}
	return out
}

// w5RequireAudit asserts exactly one truthful row and returns its detail text.
func w5RequireAudit(t *testing.T, conn *pgx.Conn, action, targetID, actorID, actorName, actorRole, requestID string, wantDetailKeys ...string) string {
	t.Helper()
	rows := w5AuditRows(t, conn, action, targetID)
	if len(rows) != 1 {
		t.Fatalf("%s target=%s audit rows = %d, want exactly 1", action, targetID, len(rows))
	}
	row := rows[0]
	if row.ActorID == nil || *row.ActorID != actorID {
		t.Fatalf("%s actor_id = %v, want %q", action, row.ActorID, actorID)
	}
	if row.ActorName != actorName {
		t.Fatalf("%s actor_name = %q, want %q", action, row.ActorName, actorName)
	}
	if row.ActorRole == nil || *row.ActorRole != actorRole {
		t.Fatalf("%s actor_role = %v, want %s", action, row.ActorRole, actorRole)
	}
	if row.RequestID == nil || *row.RequestID != requestID {
		t.Fatalf("%s request_id = %v, want %q", action, row.RequestID, requestID)
	}
	var detail map[string]json.RawMessage
	if err := json.Unmarshal([]byte(row.Detail), &detail); err != nil {
		t.Fatalf("%s detail is not a JSON object: %v (%s)", action, err, row.Detail)
	}
	if len(detail) != len(wantDetailKeys) {
		t.Fatalf("%s detail = %s, want exactly keys %v", action, row.Detail, wantDetailKeys)
	}
	for _, key := range wantDetailKeys {
		if _, present := detail[key]; !present {
			t.Fatalf("%s detail missing %q: %s", action, key, row.Detail)
		}
	}
	// Exact PII values must be absent too (keys alone cannot catch a name used as
	// an enum value). The W4 fixture names are the only human names in the stack.
	for _, pii := range []string{"W4 教师", "W4 管理员", "W4 组长", "W4 申请人", "W4 学生甲", "W4 学生乙"} {
		if strings.Contains(row.Detail, pii) {
			t.Fatalf("%s detail contains the exact user name %q: %s", action, pii, row.Detail)
		}
	}
	if strings.Contains(row.Detail, "@") {
		t.Fatalf("%s detail contains '@' (email leak): %s", action, row.Detail)
	}
	return row.Detail
}

// requestWithTrace sends one request with an explicit X-Request-ID so the audit
// row's request_id can be asserted exactly (the real RequestID middleware adopts
// a safe inbound id).
func (c *w4Client) requestWithTrace(t *testing.T, method, path string, body any, csrf, traceID string) (int, http.Header, []byte) {
	t.Helper()
	if traceID == "" {
		t.Fatalf("%s %s: empty trace id", method, path)
	}
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("[%s] marshal %s %s: %v", c.label, method, path, err)
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, c.baseURL+path, reader)
	if err != nil {
		t.Fatalf("[%s] build %s %s: %v", c.label, method, path, err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if csrf != "" {
		req.Header.Set("X-CSRF-Token", csrf)
	}
	req.Header.Set("X-Request-ID", traceID)
	resp, err := c.client.Do(req)
	if err != nil {
		t.Fatalf("[%s] %s %s: %v", c.label, method, path, err)
	}
	defer resp.Body.Close()
	payload, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("[%s] read %s %s: %v", c.label, method, path, err)
	}
	return resp.StatusCode, resp.Header, payload
}

// containsJSONString reports whether one detail value (string or string array)
// equals want. Used to assert enum fields without object-shape coupling.
func containsJSONString(t *testing.T, raw, key, want string) bool {
	t.Helper()
	var obj map[string]any
	if err := json.Unmarshal([]byte(raw), &obj); err != nil {
		t.Fatalf("decode detail %q: %v (%s)", key, err, raw)
	}
	switch value := obj[key].(type) {
	case string:
		return value == want
	case []any:
		for _, item := range value {
			if text, ok := item.(string); ok && text == want {
				return true
			}
		}
	}
	return false
}
