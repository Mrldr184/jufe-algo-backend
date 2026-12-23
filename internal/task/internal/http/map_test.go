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

// TestTaskOfMapsOptionalCreatorName pins creator_name on every Task projection
// (list/detail/lifecycle all use taskOf): present when resolved, omitted safely
// when the creator account cannot be resolved.
func TestTaskOfMapsOptionalCreatorName(t *testing.T) {
	view := taskapp.TaskView{
		ID: mapTaskID, Title: "任务", CreatorID: mapAliceID, CreatorName: "王老师",
		CreatorRole: "TEACHER", Status: domain.StatusActive,
		Items: []taskapp.ItemView{}, Targets: []taskapp.TargetView{},
	}
	got := taskOf(view)
	if got.CreatorName == nil || *got.CreatorName != "王老师" {
		t.Fatalf("creator_name = %v, want 王老师", got.CreatorName)
	}
	raw, err := json.Marshal(got)
	if err != nil {
		t.Fatalf("marshal Task: %v", err)
	}
	var wire map[string]json.RawMessage
	if err := json.Unmarshal(raw, &wire); err != nil {
		t.Fatalf("unmarshal Task: %v", err)
	}
	if string(wire["creator_name"]) != `"王老师"` {
		t.Fatalf("creator_name JSON = %s, want \"王老师\"", wire["creator_name"])
	}
	if string(wire["creator_id"]) != `"`+mapAliceID+`"` {
		t.Fatalf("creator_id JSON = %s, want stable UUID", wire["creator_id"])
	}

	view.CreatorName = ""
	got = taskOf(view)
	if got.CreatorName != nil {
		t.Fatalf("missing creator_name = %v, want nil", *got.CreatorName)
	}
	raw, err = json.Marshal(got)
	if err != nil {
		t.Fatalf("marshal Task without name: %v", err)
	}
	wire = nil
	if err := json.Unmarshal(raw, &wire); err != nil {
		t.Fatalf("unmarshal Task without name: %v", err)
	}
	if _, present := wire["creator_name"]; present {
		t.Fatalf("missing creator_name must be omitted, got %s", wire["creator_name"])
	}
}
