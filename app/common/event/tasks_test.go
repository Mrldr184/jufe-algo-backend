package event

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"jufe-algo/app/common/conf"

	"github.com/hibiken/asynq"
)

// optionValue 按选项类型取出投递选项的值，便于逐项断言（Task 的 opts 为私有字段）。
func optionValue(t *testing.T, opts []asynq.Option, wantType asynq.OptionType) interface{} {
	t.Helper()
	for _, opt := range opts {
		if opt.Type() == wantType {
			return opt.Value()
		}
	}
	t.Fatalf("任务选项缺少 %v", wantType)
	return nil
}

func TestNewSpiderRefreshTask_TypeQueueRetryTimeoutAndTaskID(t *testing.T) {
	task, err := NewSpiderRefreshTask(SpiderRefreshPayload{
		UserId:      7,
		NeedAll:     true,
		JobId:       42,
		Platform:    "  LuoGu  ",
		AllowShrink: true,
	})
	if err != nil {
		t.Fatalf("NewSpiderRefreshTask() error = %v", err)
	}
	if got := task.Type(); got != TypeSpiderRefresh {
		t.Fatalf("task.Type() = %q, want %q", got, TypeSpiderRefresh)
	}

	payload, err := DecodeSpiderRefreshPayload(task.Payload())
	if err != nil {
		t.Fatalf("DecodeSpiderRefreshPayload() error = %v", err)
	}
	want := SpiderRefreshPayload{UserId: 7, NeedAll: true, JobId: 42, Platform: "LuoGu", AllowShrink: true}
	if payload != want {
		t.Fatalf("payload = %+v, want %+v", payload, want)
	}

	opts := spiderRefreshTaskOptions(42)
	if got := optionValue(t, opts, asynq.QueueOpt); got != QueueSpider {
		t.Fatalf("queue = %v, want %q", got, QueueSpider)
	}
	if got := optionValue(t, opts, asynq.MaxRetryOpt); got != SpiderRefreshMaxRetry {
		t.Fatalf("max retry = %v, want %d", got, SpiderRefreshMaxRetry)
	}
	if got := optionValue(t, opts, asynq.TimeoutOpt); got != SpiderRefreshTimeout {
		t.Fatalf("timeout = %v, want %v", got, SpiderRefreshTimeout)
	}
	if got := optionValue(t, opts, asynq.TaskIDOpt); got != "spider-job-42" {
		t.Fatalf("task id = %v, want spider-job-42", got)
	}
	if SpiderTaskID(42) != "spider-job-42" {
		t.Fatalf("SpiderTaskID(42) = %q", SpiderTaskID(42))
	}
}

func TestNewSpiderRefreshTask_RejectsInvalidPayload(t *testing.T) {
	cases := []struct {
		name    string
		payload SpiderRefreshPayload
	}{
		{name: "zero job id", payload: SpiderRefreshPayload{UserId: 1, JobId: 0}},
		{name: "negative job id", payload: SpiderRefreshPayload{UserId: 1, JobId: -3}},
		{name: "zero user id", payload: SpiderRefreshPayload{UserId: 0, JobId: 3}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := NewSpiderRefreshTask(tc.payload); !errors.Is(err, ErrInvalidPayload) {
				t.Fatalf("NewSpiderRefreshTask() error = %v, want ErrInvalidPayload", err)
			}
		})
	}
}

func TestDecodeSpiderRefreshPayload_InvalidPayloadIsPermanent(t *testing.T) {
	cases := map[string][]byte{
		"empty":        nil,
		"broken json":  []byte("{not-json"),
		"missing job":  []byte(`{"user_id":1,"need_all":true}`),
		"missing user": []byte(`{"job_id":3,"need_all":true}`),
		"wrong type":   []byte(`{"job_id":"3","user_id":1}`),
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := DecodeSpiderRefreshPayload(body); !errors.Is(err, ErrInvalidPayload) {
				t.Fatalf("DecodeSpiderRefreshPayload(%q) error = %v, want ErrInvalidPayload", body, err)
			}
		})
	}
}

// TestSpiderPayloadJSONFieldNames 锁定 payload 的 JSON 字段名：回滚到 RabbitMQ 时旧消息可复用。
func TestSpiderPayloadJSONFieldNames(t *testing.T) {
	body, err := json.Marshal(SpiderRefreshPayload{UserId: 1, NeedAll: true, JobId: 2, Platform: "QOJ", AllowShrink: true})
	if err != nil {
		t.Fatalf("json.Marshal() error = %v", err)
	}
	var raw map[string]interface{}
	if err := json.Unmarshal(body, &raw); err != nil {
		t.Fatalf("json.Unmarshal() error = %v", err)
	}
	for _, key := range []string{"user_id", "need_all", "job_id", "platform", "allow_shrink"} {
		if _, ok := raw[key]; !ok {
			t.Fatalf("payload JSON 缺少字段 %q: %s", key, body)
		}
	}
}

func TestRedisOptFromConf_MapsExistingRedisConfig(t *testing.T) {
	opt := RedisOptFromConf(&conf.Data{Redis: &conf.Data_Redis{
		Network:  "unix",
		Addr:     "/tmp/redis.sock",
		Password: "secret",
	}})
	if opt.Network != "unix" || opt.Addr != "/tmp/redis.sock" || opt.Password != "secret" || opt.DB != 0 {
		t.Fatalf("RedisOptFromConf() = %+v", opt)
	}
	if got := RedisOptFromConf(nil); got.DB != 0 || got.Addr != "" {
		t.Fatalf("RedisOptFromConf(nil) = %+v, want zero value with DB 0", got)
	}
}

// TestTaskTimeoutBudgets 防止有人误把 spider 超时调到小于平台内部重试所需时间。
func TestTaskTimeoutBudgets(t *testing.T) {
	if SpiderRefreshTimeout <= 0 || SpiderRefreshMaxRetry <= 0 {
		t.Fatalf("spider 任务约束非法: timeout=%v retry=%d", SpiderRefreshTimeout, SpiderRefreshMaxRetry)
	}
	if SpiderRefreshTimeout < 5*time.Minute {
		t.Fatalf("spider 任务超时 %v 过短（平台内部重试最多 12 次）", SpiderRefreshTimeout)
	}
}
