package server

// HTTP 绑定层测试（C1d）：kratos 的 BindQuery 走 encoding/form codec，tagName=json
// （go-kratos v2.9.2 encoding/form/form.go:27），所以 GET 查询结构体必须带 json 标签；
// 只写 form 标签时 camelCase 查询参数会被静默忽略（C7 冒烟发现的 P1）。
//
// 本文件覆盖：roster/classes/admin-user/team/message/plugin/system 的 GET 结构体绑定，
// 并用反射守护这些结构体（含 POST body 结构体）的 json 标签，避免以后新增 GET 接口再踩坑。

import (
	"net/url"
	"reflect"
	"testing"

	"jufe-algo/app/user/internal/service"

	"github.com/go-kratos/kratos/v2/transport/http/binding"
)

// TestBindQueryCamelCase 表驱动：结构体 + url.Values -> 期望字段。
// 新增 GET 接口时照此追加一行；url.Values 用 camelCase（前端实际发送格式）。
func TestBindQueryCamelCase(t *testing.T) {
	cases := []struct {
		name   string
		values url.Values
		target any
		want   any
	}{
		{
			name: "roster batches kind/status/page/pageSize",
			values: url.Values{
				"page":     {"2"},
				"pageSize": {"5"},
				"status":   {"previewed"},
				"kind":     {"admin"},
			},
			target: &service.RosterBatchesRequest{},
			want:   &service.RosterBatchesRequest{Page: 2, PageSize: 5, Status: "previewed", Kind: "admin"},
		},
		{
			name:   "roster batch batchId",
			values: url.Values{"batchId": {"2"}},
			target: &service.RosterBatchDetailRequest{},
			want:   &service.RosterBatchDetailRequest{BatchID: 2},
		},
		{
			name:   "classes type",
			values: url.Values{"type": {"elective"}},
			target: &service.ClassListRequest{},
			want:   &service.ClassListRequest{Type: "elective"},
		},
		{
			name: "admin user list roleId/classId/keyword/status/page/pageSize",
			values: url.Values{
				"page":     {"2"},
				"pageSize": {"50"},
				"keyword":  {"zhang"},
				"classId":  {"7"},
				"roleId":   {"3"},
				"status":   {"disabled"},
			},
			target: &service.AdminUserListRequest{},
			want:   &service.AdminUserListRequest{Page: 2, PageSize: 50, Keyword: "zhang", ClassID: 7, RoleID: "3", Status: "disabled"},
		},
		{
			name:   "system operation logs page/pageSize/action",
			values: url.Values{"page": {"3"}, "pageSize": {"20"}, "action": {"roster.commit"}},
			target: &service.UserOperationLogRequest{},
			want:   &service.UserOperationLogRequest{Page: 3, PageSize: 20, Action: "roster.commit"},
		},
		{
			name:   "message conversations page/pageSize",
			values: url.Values{"page": {"2"}, "pageSize": {"15"}},
			target: &service.ConversationListRequest{},
			want:   &service.ConversationListRequest{Page: 2, PageSize: 15},
		},
		{
			name:   "message thread userId/page/pageSize",
			values: url.Values{"userId": {"9"}, "page": {"2"}, "pageSize": {"10"}},
			target: &service.ThreadMessagesRequest{},
			want:   &service.ThreadMessagesRequest{UserId: 9, Page: 2, PageSize: 10},
		},
		{
			name: "plugin admin authorizations",
			values: url.Values{
				"pageNum":  {"2"},
				"pageSize": {"10"},
				"keyword":  {"zhang"},
				"status":   {"active"},
				"platform": {"LuoGu"},
			},
			target: &service.AdminListAuthorizationsRequest{},
			want:   &service.AdminListAuthorizationsRequest{PageNum: 2, PageSize: 10, Keyword: "zhang", Status: "active", Platform: "LuoGu"},
		},
		{
			name:   "team list keyword/sort/page/pageSize",
			values: url.Values{"keyword": {"red"}, "sort": {"size"}, "page": {"2"}, "pageSize": {"10"}},
			target: &service.TeamListRequest{},
			want:   &service.TeamListRequest{Keyword: "red", Sort: "size", Page: 2, PageSize: 10},
		},
		{
			name:   "team detail id",
			values: url.Values{"id": {"7"}},
			target: &service.TeamDetailRequest{},
			want:   &service.TeamDetailRequest{ID: 7},
		},
		{
			name:   "team of-user userId",
			values: url.Values{"userId": {"12"}},
			target: &service.TeamOfUserRequest{},
			want:   &service.TeamOfUserRequest{UserID: 12},
		},
		{
			name:   "team applications page/pageSize",
			values: url.Values{"page": {"2"}, "pageSize": {"20"}},
			target: &service.TeamApplicationsRequest{},
			want:   &service.TeamApplicationsRequest{Page: 2, PageSize: 20},
		},
		{
			name:   "admin team list keyword/status/page/pageSize",
			values: url.Values{"keyword": {"red"}, "status": {"active"}, "page": {"3"}, "pageSize": {"30"}},
			target: &service.AdminTeamListRequest{},
			want:   &service.AdminTeamListRequest{Keyword: "red", Status: "active", Page: 3, PageSize: 30},
		},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			if err := binding.BindQuery(tt.values, tt.target); err != nil {
				t.Fatalf("BindQuery 失败: %v", err)
			}
			if got := tt.target; !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("绑定结果 = %#v, want %#v", got, tt.want)
			}
		})
	}
}

// TestRequestStructsHaveJSONTags 守护所有手写请求结构体：导出字段必须有 json 标签。
// kratos BindQuery 以 json 为 form tag 名；缺标签会导致 camelCase 参数静默丢失。
func TestRequestStructsHaveJSONTags(t *testing.T) {
	structs := []any{
		// GET 查询参数（BindQuery）
		service.UserOperationLogRequest{},
		service.ConversationListRequest{},
		service.ThreadMessagesRequest{},
		service.AdminListAuthorizationsRequest{},
		service.RosterBatchesRequest{},
		service.RosterBatchDetailRequest{},
		service.AdminUserListRequest{},
		service.ClassListRequest{},
		service.TeamListRequest{},
		service.TeamDetailRequest{},
		service.TeamOfUserRequest{},
		service.TeamApplicationsRequest{},
		service.AdminTeamListRequest{},
		// POST body（ctx.Bind -> json codec）
		service.RegisterInviteCodeRequest{},
		service.ChangePasswordRequest{},
		service.DeleteUserRequest{},
		service.SendMessageRequest{},
		service.MarkMessageReadRequest{},
		service.BroadcastMessageRequest{},
		service.AuthorizeCodeRequest{},
		service.TokenRequest{},
		service.RevokeRequest{},
		service.ClaimRegisterRequest{},
		service.RosterCommitRequest{},
		service.AdminUpdateOrgRequest{},
		service.AdminResetPasswordRequest{},
		service.AdminClassCreateRequest{},
		service.AdminClassUpdateRequest{},
		service.AdminClassDeleteRequest{},
		service.AdminClassMergeRequest{},
		service.TeamApplicationsViewedRequest{},
		service.TeamCreateRequest{},
		service.TeamApplyRequest{},
		service.TeamReviewRequest{},
		service.TeamMemberRemoveRequest{},
		service.TeamLeaveRequest{},
		service.TeamTransferRequest{},
		service.TeamDisbandRequest{},
		service.TeamUpdateRequest{},
		service.AdminTeamDisbandRequest{},
		service.AdminTeamMemberRemoveRequest{},
	}
	for _, item := range structs {
		typ := reflect.TypeOf(item)
		for i := 0; i < typ.NumField(); i++ {
			field := typ.Field(i)
			if !field.IsExported() {
				continue
			}
			if _, ok := field.Tag.Lookup("json"); !ok {
				t.Errorf("%s.%s 缺少 json 标签（BindQuery/Bind 会绑定不到 camelCase 参数）", typ.Name(), field.Name)
			}
		}
	}
}
