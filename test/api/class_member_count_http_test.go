package api_test

// 班级 member_count（private.yaml Class.member_count / 《班级与名单》）：
// 列表与详情必须返回 org.students 现算值（ADMIN 班看 admin_class_id、ELECTIVE 班看
// elective_class_id），未认领名单学生要计入，空班的 0 也必须出现在 JSON 里。
// PATCH 返回的班级不能因为写查询没聚合而回落成 0；归档守卫仍按 students +
// memberships 两类引用独立校验，只有未认领名单学生时也必须 409。

import (
	"context"
	"net/http"
	"testing"

	"jufe-algo/test/testutil"
)

// classMemberCounts 取列表页里每个班的 member_count，并断言字段确实存在。
func classMemberCounts(t *testing.T, st *stack) map[string]float64 {
	t.Helper()
	counts := make(map[string]float64)
	// 契约上限 100/页；沿 next 收集所有在用班级（不再依赖超出上限的 limit=200）。
	path := "/api/classes?status=ACTIVE&limit=100"
	for page := 0; path != "" && page < 20; page++ {
		body := decodeBodyMap(t, getBody(t, st, path, ""))
		items, ok := body["items"].([]any)
		if !ok {
			t.Fatalf("classes page items = %v, want array", body["items"])
		}
		for _, raw := range items {
			item := raw.(map[string]any)
			value, present := item["member_count"]
			if !present {
				t.Fatalf("class %v has no member_count in the list response", item["id"])
			}
			counts[item["id"].(string)] = value.(float64)
		}
		next, _ := body["next"].(string)
		path = next
	}
	return counts
}

// TestClassMemberCountMatchesRoster covers 《班级与名单》: member_count 口径、0 显式返回、
// PATCH 不回退、有成员（哪怕未认领）禁删。
func TestClassMemberCountMatchesRoster(t *testing.T) {
	testutil.RequirePostgres(t, "班级成员数")
	st, dsn := startServer(t)
	adminCSRF := st.unlockAdmin(t)
	conn := testutil.Connect(t, dsn)
	ctx := context.Background()

	// 空班：0 也必须出现在响应里（契约字段可选，但 0 的语义是「没有成员」）。
	emptyID, emptyBody := createClass(t, st, adminCSRF, "ADMIN", "成员数 空班")
	if got, present := emptyBody["member_count"]; !present || got != float64(0) {
		t.Fatalf("new empty class member_count = %v (present=%v), want 0 present", got, present)
	}

	adminID, _ := createClass(t, st, adminCSRF, "ADMIN", "成员数 行政班")
	electiveID, _ := createClass(t, st, adminCSRF, "ELECTIVE", "成员数 选课班")

	// ADMIN 班两行名单：一行已认领（有 memberships 投影），一行未认领。
	if _, err := conn.Exec(ctx,
		`INSERT INTO org.students (student_id, name, admin_class_id) VALUES
		 ('2400000001', '已认领学生', $1::uuid), ('2400000002', '未认领学生', $1::uuid)`, adminID); err != nil {
		t.Fatalf("seed admin roster: %v", err)
	}
	claimedUser := seedActiveUser(t, dsn, "member_count_claimed")
	if _, err := conn.Exec(ctx,
		`INSERT INTO org.memberships (user_id, admin_class_id) VALUES ($1::uuid, $2::uuid)`, claimedUser, adminID); err != nil {
		t.Fatalf("seed membership: %v", err)
	}
	// ELECTIVE 班一行未认领名单。
	if _, err := conn.Exec(ctx,
		`INSERT INTO org.students (student_id, name, elective_class_id) VALUES ('2400000003', '选课未认领', $1::uuid)`, electiveID); err != nil {
		t.Fatalf("seed elective roster: %v", err)
	}

	// 列表：每个班都和 DB 现算一致（含人数为 0 的空班）。
	counts := classMemberCounts(t, st)
	for _, tc := range []struct {
		id     string
		column string
	}{
		{adminID, "admin_class_id"},
		{electiveID, "elective_class_id"},
		{emptyID, "admin_class_id"},
	} {
		var want int
		if err := conn.QueryRow(ctx,
			`SELECT count(*) FROM org.students WHERE `+tc.column+` = $1::uuid`, tc.id).Scan(&want); err != nil {
			t.Fatalf("count students in %s: %v", tc.column, err)
		}
		got, present := counts[tc.id]
		if !present {
			t.Fatalf("class %s missing from the list", tc.id)
		}
		if int(got) != want {
			t.Fatalf("list member_count for %s = %v, want %d", tc.id, got, want)
		}
	}
	if counts[adminID] != 2 || counts[electiveID] != 1 || counts[emptyID] != 0 {
		t.Fatalf("member counts = admin:%v elective:%v empty:%v, want 2/1/0",
			counts[adminID], counts[electiveID], counts[emptyID])
	}

	// 详情与列表同口径（未认领名单学生计入）。
	detail := decodeBodyMap(t, getBody(t, st, "/api/classes/"+adminID, ""))
	if detail["member_count"] != float64(2) {
		t.Fatalf("detail member_count = %v, want 2", detail["member_count"])
	}

	// PATCH 返回更新后的班级：改名不改成员数，不能回落成 0。
	resp, payload := st.do(t, http.MethodPatch, "/api/classes/"+adminID,
		map[string]any{"name": "成员数 行政班改名"}, adminCSRF)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("patch class = %d, want 200; body=%s", resp.StatusCode, payload)
	}
	if got := decodeBodyMap(t, payload)["member_count"]; got != float64(2) {
		t.Fatalf("patched class member_count = %v, want 2", got)
	}

	// 归档守卫：只有未认领名单学生（没有 memberships）也必须 409。
	resp, payload = st.do(t, http.MethodDelete, "/api/classes/"+adminID, nil, adminCSRF)
	requireProblemCode(t, resp, payload, http.StatusConflict, "FAILED_PRECONDITION",
		"archive class with roster-only students")

	// 引用归零后可归档：守卫与 member_count 口径闭环。
	if _, err := conn.Exec(ctx, `DELETE FROM org.students WHERE admin_class_id = $1::uuid`, adminID); err != nil {
		t.Fatalf("clear roster: %v", err)
	}
	if _, err := conn.Exec(ctx, `DELETE FROM org.memberships WHERE admin_class_id = $1::uuid`, adminID); err != nil {
		t.Fatalf("clear membership: %v", err)
	}
	if resp, payload := st.do(t, http.MethodDelete, "/api/classes/"+adminID, nil, adminCSRF); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("archive empty class = %d, want 204; body=%s", resp.StatusCode, payload)
	}
}
