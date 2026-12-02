package task

import (
	"errors"
	"testing"

	"github.com/hibiken/asynq"
)

func TestBindFollowupDispatcher_RejectsAfterClose(t *testing.T) {
	d := NewBindFollowupDispatcher(asynq.RedisClientOpt{Addr: "127.0.0.1:1"}, nil)
	if err := d.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
	if err := d.Close(); err != nil {
		t.Fatalf("Close() 幂等 error = %v", err)
	}
	if _, err := d.DispatchPendingFullSync(7); !errors.Is(err, ErrBindFollowupDispatcherClosed) {
		t.Fatalf("DispatchPendingFullSync() error = %v, want ErrBindFollowupDispatcherClosed", err)
	}
}

func TestBindFollowupDispatcher_RequiresDB(t *testing.T) {
	d := NewBindFollowupDispatcher(asynq.RedisClientOpt{Addr: "127.0.0.1:1"}, nil)
	if _, err := d.DispatchPendingFullSync(7); err == nil {
		t.Fatal("DispatchPendingFullSync() error = nil, want 缺少 DB 的显式错误（不得静默丢任务）")
	}
}
