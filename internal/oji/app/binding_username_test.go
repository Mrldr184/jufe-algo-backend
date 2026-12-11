package app_test

// 绑定用例落库的必须是规范值（08 §2.6-1）：牛客链接在 use case 入口就收敛成数字
// uid，昵称直接 400；其它平台的 handle 原样（去首尾空白）落库。

import (
	"context"
	"strings"
	"testing"

	"jufe-algo/internal/platform/problem"
)

func TestCreateNormalizesNowCoderProfileLink(t *testing.T) {
	repo := newFakeBindingRepo()
	view, err := newBindingService(repo, &bindSyncSpy{created: true}).Create(context.Background(),
		bindingStudent, "NOWCODER",
		"https://ac.nowcoder.com/acm/contest/profile/1234567/practice-coding?from=share")
	if err != nil {
		t.Fatalf("Create(NOWCODER, link) = %v，want nil", err)
	}
	if view.Account.Username != "1234567" {
		t.Fatalf("响应 username = %q，want 1234567（链接必须收敛成 uid）", view.Account.Username)
	}
	if len(repo.accounts) != 1 || repo.accounts[0].Username != "1234567" {
		t.Fatalf("落库行 = %+v，want 1 行且 username=1234567", repo.accounts)
	}
	// NOWCODER 是服务端抓取平台：规范化后的 uid 参与首次全量入队。
	if len(repo.marks) != 1 || len(repo.states) != 1 {
		t.Fatalf("首次全量标记 = %+v / sync_states=%d，want 各 1", repo.marks, len(repo.states))
	}
}

func TestCreateRejectsNowCoderNickname(t *testing.T) {
	repo := newFakeBindingRepo()
	_, err := newBindingService(repo, &bindSyncSpy{created: true}).Create(context.Background(),
		bindingStudent, "NOWCODER", "alice")
	boundary := problem.AsError(err)
	if boundary == nil || boundary.Status != 400 || boundary.Code != problem.InvalidArgument {
		t.Fatalf("Create(NOWCODER, 昵称) 问题体 = %+v，want 400 INVALID_ARGUMENT", boundary)
	}
	if !strings.Contains(boundary.Detail, "数字 ID") {
		t.Fatalf("错误文案 = %q，必须说明需要数字 ID", boundary.Detail)
	}
	if len(repo.accounts) != 0 || len(repo.states) != 0 {
		t.Fatalf("拒绝后不得落库：绑定 %d 行 / sync_states %d 行", len(repo.accounts), len(repo.states))
	}
}

func TestRebindNormalizesNowCoderProfileLink(t *testing.T) {
	repo := newFakeBindingRepo()
	service := newBindingService(repo, &bindSyncSpy{created: true})
	created, err := service.Create(context.Background(), bindingStudent, "NOWCODER", "1001")
	if err != nil {
		t.Fatalf("seed Create: %v", err)
	}
	view, err := service.Rebind(context.Background(), bindingStudent, created.Account.ID,
		"https://www.nowcoder.com/users/2002")
	if err != nil {
		t.Fatalf("Rebind(NOWCODER, link) = %v，want nil", err)
	}
	if view.Account.Username != "2002" {
		t.Fatalf("Rebind 后 username = %q，want 2002", view.Account.Username)
	}
	if repo.accounts[0].Username != "2002" {
		t.Fatalf("库内 username = %q，want 2002", repo.accounts[0].Username)
	}
}

func TestCreateKeepsOtherPlatformHandles(t *testing.T) {
	repo := newFakeBindingRepo()
	view, err := newBindingService(repo, &bindSyncSpy{created: true}).Create(context.Background(),
		bindingStudent, "CODEFORCES", "  Tourist  ")
	if err != nil {
		t.Fatalf("Create(CODEFORCES) = %v，want nil", err)
	}
	if view.Account.Username != "Tourist" || repo.accounts[0].Username != "Tourist" {
		t.Fatalf("CF handle = %q/%q，want Tourist（去空白但保留大小写）",
			view.Account.Username, repo.accounts[0].Username)
	}
}
