package service

// 二期任务统计/导出/快照纯函数单测（不依赖 DB）。

import (
	"encoding/json"
	"testing"

	"cwxu-algo/app/core_data/internal/data/model"
)

func TestPercentOf(t *testing.T) {
	tests := []struct {
		numerator   int
		denominator int
		want        float64
	}{
		{0, 0, 0},
		{0, 5, 0},
		{5, 5, 100},
		{1, 3, 33.33},
		{2, 3, 66.67},
		{1, 8, 12.5},
	}
	for _, tt := range tests {
		if got := percentOf(tt.numerator, tt.denominator); got != tt.want {
			t.Fatalf("percentOf(%d,%d) = %v, want %v", tt.numerator, tt.denominator, got, tt.want)
		}
	}
}

func TestBuildTargetStats(t *testing.T) {
	membership := &taskMembership{
		Targets: []taskResolvedTarget{
			{TargetType: model.TaskTargetTypeClass, TargetID: 1, TargetName: "软件 231", MemberIDs: []int64{100, 200}},
			{TargetType: model.TaskTargetTypeTeam, TargetID: 2, TargetName: "梦之队", MemberIDs: []int64{100}},
		},
	}
	progress := map[int64]*TaskProgress{
		100: {Done: true, TotalItems: 2, DoneItems: 2},
		200: {Done: false, TotalItems: 2, DoneItems: 1},
	}
	stats := buildTargetStats(membership, progress)
	if len(stats) != 2 {
		t.Fatalf("对象统计数 = %d, want 2", len(stats))
	}
	byKey := make(map[string]TaskTargetStat, len(stats))
	for _, item := range stats {
		byKey[item.TargetType+":"+itoaTest(item.TargetID)] = item
	}
	classStat := byKey["class:1"]
	if classStat.Members != 2 || classStat.Completed != 1 || classStat.CompletionRate != 50 {
		t.Fatalf("班级统计错误: %+v", classStat)
	}
	teamStat := byKey["team:2"]
	if teamStat.Members != 1 || teamStat.Completed != 1 || teamStat.CompletionRate != 100 {
		t.Fatalf("团队统计错误: %+v", teamStat)
	}
	if empty := buildTargetStats(nil, nil); len(empty) != 0 {
		t.Fatalf("空成员应返回空数组: %v", empty)
	}
}

// itoaTest 小工具：任务统计测试里拼 map key。
func itoaTest(v int64) string {
	if v == 0 {
		return "0"
	}
	digits := make([]byte, 0, 8)
	for v > 0 {
		digits = append([]byte{byte('0' + v%10)}, digits...)
		v /= 10
	}
	return string(digits)
}

func TestSafeCSVCell(t *testing.T) {
	tests := map[string]string{
		"":            "",
		"张三":          "张三",
		"=SUM(A1:A2)": "'=SUM(A1:A2)",
		"+1":          "'+1",
		"-1":          "'-1",
		"@cmd":        "'@cmd",
	}
	for input, want := range tests {
		if got := safeCSVCell(input); got != want {
			t.Fatalf("safeCSVCell(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestSnapshotMarshalParseRoundtrip(t *testing.T) {
	payload := &taskSnapshotPayload{
		Version:    1,
		ArchivedAt: 1700000000,
		Task: taskSnapshotTask{
			ID:          7,
			Title:       "第一周训练",
			CreatorID:   100,
			CreatorName: "王老师",
			CreatorRole: 3,
			StartAt:     1699900000,
			DueAt:       1700100000,
		},
		Items: []taskSnapshotItem{
			{ID: 1, ItemType: model.TaskItemTypeProblem, Platform: "CodeForces", ProblemKey: "1A", Title: "CodeForces 1A"},
			{ID: 2, ItemType: model.TaskItemTypeCount, TargetCount: 3, Title: "刷题量 ≥ 3 题"},
		},
		Targets: []taskSnapshotTarget{
			{TargetType: model.TaskTargetTypeClass, TargetID: 9, TargetName: "软件 231", Members: 2},
		},
		Members: []taskSnapshotMember{
			{UserID: 100, Username: "stu1", Name: "张三", StudentID7: "0256853", Done: true, DoneItems: 2, TotalItems: 2,
				TargetRefs: []string{"class:9"},
				Items:      []taskSnapshotItemResult{{ItemID: 1, Done: true, Source: "auto"}, {ItemID: 2, Done: true, Source: "manual"}}},
		},
		Summary: taskSnapshotSummary{TotalMembers: 1, CompletedMembers: 1, CompletionRate: 100},
		ByTarget: []TaskTargetStat{
			{TargetType: model.TaskTargetTypeClass, TargetID: 9, TargetName: "软件 231", Members: 1, Completed: 1, CompletionRate: 100},
		},
	}
	raw, err := marshalTaskSnapshot(payload)
	if err != nil {
		t.Fatalf("序列化快照失败: %v", err)
	}
	parsed, err := parseTaskSnapshot(raw)
	if err != nil {
		t.Fatalf("反序列化快照失败: %v", err)
	}
	reencoded, err := json.Marshal(parsed)
	if err != nil {
		t.Fatalf("再次序列化失败: %v", err)
	}
	var want, got any
	if err := json.Unmarshal([]byte(raw), &want); err != nil {
		t.Fatalf("解析期望值失败: %v", err)
	}
	if err := json.Unmarshal(reencoded, &got); err != nil {
		t.Fatalf("解析实际值失败: %v", err)
	}
	wantJSON, _ := json.Marshal(want)
	gotJSON, _ := json.Marshal(got)
	if string(wantJSON) != string(gotJSON) {
		t.Fatalf("快照 roundtrip 不一致: want=%s got=%s", wantJSON, gotJSON)
	}
	if parsed.Task.ID != 7 || parsed.Members[0].Items[0].Source != "auto" {
		t.Fatalf("快照字段丢失: %+v", parsed)
	}
	if _, err := marshalTaskSnapshot(nil); err == nil {
		t.Fatal("nil payload 应返回错误")
	}
}
