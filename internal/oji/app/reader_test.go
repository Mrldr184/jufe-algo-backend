package app_test

// ListAccountHandles 是主页公开投影的跨域读口：原样转交 repo 结果，nil 依赖时
// 报无绑定（部分测试不装 OJI 也能编译），错误原样上抛。

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"jufe-algo/internal/oji/app"
)

type accountHandleStub struct {
	handles []app.AccountHandle
	err     error
	userID  string
}

func (s *accountHandleStub) ListAccountHandles(_ context.Context, userID string) ([]app.AccountHandle, error) {
	s.userID = userID
	return s.handles, s.err
}

func TestReaderListAccountHandles(t *testing.T) {
	handles := []app.AccountHandle{
		{Platform: "ATCODER", Username: "chokudai"},
		{Platform: "CODEFORCES", Username: "Tourist"},
	}
	stub := &accountHandleStub{handles: handles}
	reader := app.NewReader(nil, nil, stub)
	got, err := reader.ListAccountHandles(context.Background(), "user-1")
	if err != nil {
		t.Fatalf("ListAccountHandles: %v", err)
	}
	if stub.userID != "user-1" {
		t.Fatalf("reader forwarded userID %q, want user-1", stub.userID)
	}
	if !reflect.DeepEqual(got, handles) {
		t.Fatalf("ListAccountHandles = %v, want %v", got, handles)
	}

	boom := errors.New("boom")
	if _, err := app.NewReader(nil, nil, &accountHandleStub{err: boom}).ListAccountHandles(context.Background(), "u"); !errors.Is(err, boom) {
		t.Fatalf("ListAccountHandles error = %v, want boom", err)
	}

	var nilReader *app.Reader
	if got, err := nilReader.ListAccountHandles(context.Background(), "u"); err != nil || got != nil {
		t.Fatalf("nil reader = (%v, %v), want (nil, nil)", got, err)
	}
	if got, err := app.NewReader(nil, nil, nil).ListAccountHandles(context.Background(), "u"); err != nil || got != nil {
		t.Fatalf("unwired reader = (%v, %v), want (nil, nil)", got, err)
	}
}
