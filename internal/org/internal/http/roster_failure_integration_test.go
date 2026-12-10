package http_test

// Roster upload failure-record boundaries (08 §2.4 #4), on a real PostgreSQL:
//
//   - unsupported extension (415) is a request-level rejection and leaves no log;
//   - a file field with zero bytes is an upload attempt: 400 plus one FAILED log
//     with zero counts;
//   - a multipart body without a file field is rejected before the use case and
//     leaves no log.
//
// Without JUFE_TEST_POSTGRES_DSN the stack helper skips (PR tier has no DB).

import (
	"bytes"
	"context"
	"mime/multipart"
	"testing"

	privateapi "jufe-algo/api/gen/go/private"
	"jufe-algo/internal/platform/problem"
	"jufe-algo/test/testutil"
)

// rosterUploadBoundary builds one multipart body. withFile=false omits the
// "file" part entirely (a request shape the browser never sends, but an HTTP
// client can).
func rosterUploadBoundary(t *testing.T, kind string, withFile bool, fileName string, data []byte) *multipart.Reader {
	t.Helper()
	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)
	if err := writer.WriteField("kind", kind); err != nil {
		t.Fatalf("write kind field: %v", err)
	}
	if withFile {
		part, err := writer.CreateFormFile("file", fileName)
		if err != nil {
			t.Fatalf("create file part: %v", err)
		}
		if _, err := part.Write(data); err != nil {
			t.Fatalf("write file part: %v", err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("close multipart: %v", err)
	}
	return multipart.NewReader(&buf, writer.Boundary())
}

func TestPostRosterImportFailureLogBoundaries(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name         string
		withFile     bool
		fileName     string
		data         []byte
		wantStatus   int
		wantCode     string
		wantLogCount int
	}{
		{
			name: "unsupported extension leaves no log", withFile: true,
			fileName: "roster.txt", data: []byte("x"),
			wantStatus: 415, wantCode: problem.UnsupportedMediaType, wantLogCount: 0,
		},
		{
			name: "zero-byte file leaves one failed log", withFile: true,
			fileName: "empty.csv", data: nil,
			wantStatus: 400, wantCode: problem.InvalidArgument, wantLogCount: 1,
		},
		{
			name: "missing file field leaves no log", withFile: false,
			wantStatus: 400, wantCode: problem.InvalidArgument, wantLogCount: 0,
		},
	}
	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			st := testutil.NewOrgStack(t)
			adminID := seedUser(t, st, "roster_failure_admin", "名单管理员", "ADMIN")
			module := newSecModule(t, st, &fakeSession{userID: adminID})
			_, err := module.Private.PostRosterImport(
				problem.WithTraceID(context.Background(), "req-roster-failure"),
				privateapi.PostRosterImportRequestObject{
					Body: rosterUploadBoundary(t, "ADMIN", tc.withFile, tc.fileName, tc.data),
				},
			)
			requireProblem(t, err, tc.wantStatus, tc.wantCode)
			if got := countRows(t, st, "SELECT count(*) FROM org.roster_imports"); got != tc.wantLogCount {
				t.Fatalf("roster_imports = %d, want %d", got, tc.wantLogCount)
			}
			if tc.wantLogCount == 1 {
				if got := countRows(t, st,
					"SELECT count(*) FROM org.roster_imports WHERE status='FAILED' AND total_rows=0 AND error_message LIKE '%empty.csv%'"); got != 1 {
					t.Fatalf("FAILED log with zero counts and file name = %d, want 1", got)
				}
			}
		})
	}
}
