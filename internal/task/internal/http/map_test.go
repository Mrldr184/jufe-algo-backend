package http

// Mapper coverage for TaskProgressMember.student_id: staff rows carry the student
// number, non-staff rows serialize it as null (or omit it), and the rest of the
// matrix projection is untouched.

import (
	"encoding/json"
	"testing"
	"time"

	taskapp "jufe-algo/internal/task/app"
	"jufe-algo/internal/task/internal/domain"
)

const (
	mapAliceID = "0192f0c4-7a3b-7c4d-8e9f-000000000001"
	mapBobID   = "0192f0c4-7a3b-7c4d-8e9f-000000000002"
	mapTaskID  = "0192f0c4-7a3b-7c4d-8e9f-000000000010"
	mapItemID  = "0192f0c4-7a3b-7c4d-8e9f-000000000020"
)

func TestProgressOfMapsStudentIDAndNull(t *testing.T) {
	studentID := "2023123456"
	checked := true
	view := taskapp.TaskProgressView{
		TaskID: mapTaskID, Status: domain.StatusActive, FromSnapshot: true,
		GeneratedAt: time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC),
		Totals:      taskapp.ProgressTotals{Done: 1, Total: 2, Percent: 50},
		Members: []taskapp.MemberProgress{
			{
				UserID: mapAliceID, Username: "alice", Name: "张三", StudentID: &studentID,
				ClassName: "软件251", TeamName: "队一", Done: 1, Total: 1, Percent: 100,
				Completed: true, Items: []taskapp.MemberItemProgress{{ItemID: mapItemID, Done: true, Checked: &checked}},
			},
			{
				UserID: mapBobID, Username: "bob", Name: "李四",
				Done: 0, Total: 1, Percent: 0, Completed: false,
				Items: []taskapp.MemberItemProgress{{ItemID: mapItemID, Done: false}},
			},
		},
	}

	got := progressOf(view)
	if got.TaskId.String() != mapTaskID || got.Status != "ACTIVE" || !got.FromSnapshot {
		t.Fatalf("task fields regressed: %+v", got)
	}
	if got.Totals.Done != 1 || got.Totals.Total != 2 || got.Totals.Percent != 50 {
		t.Fatalf("totals regressed: %+v", got.Totals)
	}
	if len(got.Members) != 2 || got.Members[0].UserId.String() != mapAliceID || got.Members[1].UserId.String() != mapBobID {
		t.Fatalf("member order/ids regressed: %+v", got.Members)
	}
	if got.Members[0].StudentId == nil || *got.Members[0].StudentId != studentID {
		t.Fatalf("staff student_id = %v, want %q", got.Members[0].StudentId, studentID)
	}
	if got.Members[1].StudentId != nil {
		t.Fatalf("missing student_id = %v, want nil", *got.Members[1].StudentId)
	}
	if got.Members[0].ClassName == nil || *got.Members[0].ClassName != "软件251" || got.Members[0].TeamName == nil || *got.Members[0].TeamName != "队一" {
		t.Fatalf("class/team projection regressed: %+v", got.Members[0])
	}
	if got.Members[0].Items[0].Checked == nil || !*got.Members[0].Items[0].Checked {
		t.Fatalf("checked projection regressed: %+v", got.Members[0].Items[0])
	}

	raw, err := json.Marshal(got)
	if err != nil {
		t.Fatalf("marshal TaskProgress: %v", err)
	}
	var wire struct {
		Members []map[string]json.RawMessage `json:"members"`
	}
	if err := json.Unmarshal(raw, &wire); err != nil {
		t.Fatalf("unmarshal TaskProgress: %v", err)
	}
	if string(wire.Members[0]["student_id"]) != `"`+studentID+`"` {
		t.Fatalf("staff row student_id JSON = %s, want %q", wire.Members[0]["student_id"], studentID)
	}
	if value, exists := wire.Members[1]["student_id"]; exists && string(value) != "null" {
		t.Fatalf("non-staff row student_id JSON = %s, want null or absent", value)
	}
}
