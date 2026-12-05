package service

import (
	"context"
	"errors"
	"jufe-algo/app/common/event"
	"testing"

	"github.com/hibiken/asynq"
)

type fakeSummaryGenerator struct {
	lastDayCalls  int
	recentCalls   int
	lastDayUserID int64
	recentUserID  int64
	err           error
}

func (f *fakeSummaryGenerator) PersonalLastDay(userId int64) error {
	f.lastDayCalls++
	f.lastDayUserID = userId
	return f.err
}

func (f *fakeSummaryGenerator) PersonalRecent(userId int64) error {
	f.recentCalls++
	f.recentUserID = userId
	return f.err
}

func mustSummaryTask(t *testing.T, payload event.SummaryGeneratePayload) *asynq.Task {
	t.Helper()
	task, err := event.NewSummaryGenerateTask(payload)
	if err != nil {
		t.Fatalf("NewSummaryGenerateTask() error = %v", err)
	}
	return task
}

func TestHandleSummaryGenerate_DispatchesByType(t *testing.T) {
	cases := []struct {
		name       string
		typ        string
		wantLast   int
		wantRecent int
	}{
		{name: "PersonalLastDay", typ: event.SummaryTypePersonalLastDay, wantLast: 1},
		{name: "PersonalRecent", typ: event.SummaryTypePersonalRecent, wantRecent: 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gen := &fakeSummaryGenerator{}
			c := NewConsumer(asynq.RedisClientOpt{}, gen)
			if err := c.HandleSummaryGenerate(context.Background(), mustSummaryTask(t, event.SummaryGeneratePayload{UserId: 8, Type: tc.typ})); err != nil {
				t.Fatalf("HandleSummaryGenerate() error = %v", err)
			}
			if gen.lastDayCalls != tc.wantLast || gen.recentCalls != tc.wantRecent {
				t.Fatalf("calls = last:%d recent:%d, want last:%d recent:%d", gen.lastDayCalls, gen.recentCalls, tc.wantLast, tc.wantRecent)
			}
			if gen.lastDayUserID != 0 && gen.lastDayUserID != 8 {
				t.Fatalf("PersonalLastDay userId = %d, want 8", gen.lastDayUserID)
			}
			if gen.recentUserID != 0 && gen.recentUserID != 8 {
				t.Fatalf("PersonalRecent userId = %d, want 8", gen.recentUserID)
			}
		})
	}
}

func TestHandleSummaryGenerate_UnknownTypeIsPermanent(t *testing.T) {
	gen := &fakeSummaryGenerator{}
	c := NewConsumer(asynq.RedisClientOpt{}, gen)
	err := c.HandleSummaryGenerate(context.Background(), mustSummaryTask(t, event.SummaryGeneratePayload{UserId: 8, Type: "UnknownType"}))
	if !errors.Is(err, asynq.SkipRetry) {
		t.Fatalf("HandleSummaryGenerate() error = %v, want SkipRetry", err)
	}
	if gen.lastDayCalls != 0 || gen.recentCalls != 0 {
		t.Fatal("未知类型不应调用任何生成用例")
	}
}

func TestHandleSummaryGenerate_InvalidPayloadIsPermanent(t *testing.T) {
	c := NewConsumer(asynq.RedisClientOpt{}, &fakeSummaryGenerator{})
	err := c.HandleSummaryGenerate(context.Background(), asynq.NewTask(event.TypeSummaryGenerate, []byte("{")))
	if !errors.Is(err, asynq.SkipRetry) {
		t.Fatalf("HandleSummaryGenerate() error = %v, want SkipRetry", err)
	}
}

func TestHandleSummaryGenerate_TransientErrorPropagates(t *testing.T) {
	transient := errors.New("ark api 503")
	c := NewConsumer(asynq.RedisClientOpt{}, &fakeSummaryGenerator{err: transient})
	err := c.HandleSummaryGenerate(context.Background(), mustSummaryTask(t, event.SummaryGeneratePayload{UserId: 8, Type: event.SummaryTypePersonalRecent}))
	if !errors.Is(err, transient) {
		t.Fatalf("HandleSummaryGenerate() error = %v, want %v", err, transient)
	}
	if errors.Is(err, asynq.SkipRetry) {
		t.Fatal("瞬态错误不应返回 SkipRetry")
	}
}

func TestConsumerStart_RequiresSummary(t *testing.T) {
	if err := (&Consumer{}).Start(); err == nil {
		t.Fatal("Start() error = nil, want 依赖缺失错误")
	}
}
