package app_test

// t19: the roster keyword is matched literally.
//
// The list query must bind the keyword as a parameter instead of concatenating it
// into LIKE: an ADMIN typing "%" would otherwise match every roster row. postRosterClear
// is destructive (DELETE_ROWS deletes the matched rows), which is why this must be
// pinned end-to-end against real PostgreSQL: the Go-side escaping and the SQL
// ESCAPE '\' only prove their worth together (《班级与名单》).
//
// Skipped when JUFE_TEST_POSTGRES_DSN is unset (PR tier has no database).

import (
	"context"
	"testing"

	"jufe-algo/internal/org/app"
	"jufe-algo/test/testutil"
)

// TestRosterKeywordIsLiteral covers "%" and "_" as literal characters on both the
// browse page and the destructive clear preview.
func TestRosterKeywordIsLiteral(t *testing.T) {
	st := testutil.NewOrgStack(t)
	// Student numbers must be canonical 10-digit ids (^220[0-9]{2}0[0-9]{4}$, 《用户与登录》):
	// any other 10-digit form is rejected by the parser, so a "2025..." fixture never imports.
	importRoster(t, st, rosterCSV(
		"2202500101,张三,信息,计科,QA-KW-2601",
		"2202500102,李四%,信息,计科,QA-KW-2601",
		"2202500103,王五_,信息,计科,QA-KW-2601",
	), "qa-kw-literal.csv")

	requireStudentIDs(t, st, app.RosterStudentFilter{Keyword: "%", Limit: 50}, []string{"2202500102"})
	requireStudentIDs(t, st, app.RosterStudentFilter{Keyword: "_", Limit: 50}, []string{"2202500103"})
	requireStudentIDs(t, st, app.RosterStudentFilter{Keyword: "张", Limit: 50}, []string{"2202500101"})
	// A backslash is the escape character itself: it must match nothing here and
	// must never surface as a SQL error.
	requireStudentIDs(t, st, app.RosterStudentFilter{Keyword: `\`, Limit: 50}, nil)
	requireStudentIDs(t, st, app.RosterStudentFilter{Limit: 50},
		[]string{"2202500101", "2202500102", "2202500103"})
}

// TestRosterClearKeywordIsLiteral covers the destructive path: the preview must
// narrow to the literal match, and a dry run must not touch any row.
func TestRosterClearKeywordIsLiteral(t *testing.T) {
	st := testutil.NewOrgStack(t)
	ctx := context.Background()
	importRoster(t, st, rosterCSV(
		"2202500111,张三,信息,计科,QA-KW-2602",
		"2202500112,李四%,信息,计科,QA-KW-2602",
		"2202500113,王五_,信息,计科,QA-KW-2602",
	), "qa-kw-clear.csv")

	// "%" inside the keyword must not widen the scope to the whole kind.
	percent, err := st.Org.RosterAdmin.Clear(ctx, adminActor(), app.ClearInput{
		Kind: "ADMIN", Keyword: "%", Mode: "DETACH", DryRun: true,
	})
	if err != nil {
		t.Fatalf("clear dry run (%%): %v", err)
	}
	if percent.MatchedRows != 1 || percent.DeletedRows != 1 || percent.DetachedRows != 0 {
		t.Fatalf("keyword %%%% matched %d rows (deleted %d / detached %d), want exactly the row named 李四%%",
			percent.MatchedRows, percent.DeletedRows, percent.DetachedRows)
	}
	underscore, err := st.Org.RosterAdmin.Clear(ctx, adminActor(), app.ClearInput{
		Kind: "ADMIN", Keyword: "_", Mode: "DETACH", DryRun: true,
	})
	if err != nil {
		t.Fatalf("clear dry run (_): %v", err)
	}
	if underscore.MatchedRows != 1 {
		t.Fatalf("keyword _ matched %d rows, want 1", underscore.MatchedRows)
	}
	// Dry runs write nothing (《班级与名单》): all three rows must still be browsable.
	requireStudentIDs(t, st, app.RosterStudentFilter{Limit: 50},
		[]string{"2202500111", "2202500112", "2202500113"})
}

// requireStudentIDs asserts the exact student ids (and their order) one filter returns.
func requireStudentIDs(t *testing.T, st *testutil.OrgStack, filter app.RosterStudentFilter, want []string) {
	t.Helper()
	rows, err := st.Org.RosterAdmin.ListStudents(context.Background(), filter)
	if err != nil {
		t.Fatalf("list students (keyword %q): %v", filter.Keyword, err)
	}
	if len(rows) != len(want) {
		t.Fatalf("keyword %q returned %d rows, want %d (%v)", filter.Keyword, len(rows), len(want), studentIDs(rows))
	}
	for i, studentID := range want {
		if rows[i].Student.StudentID != studentID {
			t.Fatalf("keyword %q row %d = %s, want %s", filter.Keyword, i, rows[i].Student.StudentID, studentID)
		}
	}
}

// studentIDs renders the returned ids for failure messages.
func studentIDs(rows []app.RosterStudentView) []string {
	out := make([]string, 0, len(rows))
	for _, row := range rows {
		out = append(out, row.Student.StudentID)
	}
	return out
}
