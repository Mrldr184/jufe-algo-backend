package service

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/hibiken/asynq"
)

func TestBuildSpiderHealthReply_MapsQueueInfo(t *testing.T) {
	info := &asynq.QueueInfo{
		Queue:     "spider",
		Pending:   3,
		Active:    1,
		Scheduled: 2,
		Retry:     1,
		Archived:  0,
	}
	servers := []*asynq.ServerInfo{
		{Queues: map[string]int{"spider": 6}, ActiveWorkers: make([]*asynq.WorkerInfo, 2)},
		{Queues: map[string]int{"summary": 1}, ActiveWorkers: make([]*asynq.WorkerInfo, 5)},
	}
	reply := buildSpiderHealthReply(info, nil, servers, nil, 4, time.Unix(1000, 0))

	if reply.Code != 0 || reply.Status != "ok" {
		t.Fatalf("code/status = %d/%q, want 0/ok", reply.Code, reply.Status)
	}
	if reply.Queue != "spider" {
		t.Fatalf("queue = %q, want spider", reply.Queue)
	}
	if reply.Pending != 3 || reply.Active != 1 || reply.Scheduled != 2 || reply.Retry != 1 || reply.Archived != 0 {
		t.Fatalf("asynq 快照映射错误: %+v", reply)
	}
	if want := int64(3 + 2 + 1); reply.Queued != want {
		t.Fatalf("queued = %d, want %d（pending+scheduled+retry）", reply.Queued, want)
	}
	if reply.Running != 1 {
		t.Fatalf("running = %d, want active=1", reply.Running)
	}
	if reply.ActiveWorkers != 2 {
		t.Fatalf("activeWorkers = %d, want 2（只统计消费 spider 队列的 server）", reply.ActiveWorkers)
	}
	if reply.FailedToday != 4 {
		t.Fatalf("failedToday = %d, want 4（DB 口径）", reply.FailedToday)
	}
	if reply.GeneratedAt != 1000 {
		t.Fatalf("generatedAt = %d, want 1000", reply.GeneratedAt)
	}
}

func TestBuildSpiderHealthReply_QueryErrorDegrades(t *testing.T) {
	reply := buildSpiderHealthReply(nil, errors.New("redis: connection refused"), nil, errors.New("boom"), 7, time.Unix(5, 0))

	if reply.Status != "warn" {
		t.Fatalf("status = %q, want warn", reply.Status)
	}
	if reply.Message == "" {
		t.Fatal("降级响应必须带中文提示")
	}
	if reply.Queued != 0 || reply.Running != 0 || reply.ActiveWorkers != 0 {
		t.Fatalf("查询失败时队列指标应为 0: %+v", reply)
	}
	if reply.FailedToday != 7 {
		t.Fatalf("failedToday = %d, want 7", reply.FailedToday)
	}
}

func TestBuildSpiderHealthReply_ArchivedWarns(t *testing.T) {
	reply := buildSpiderHealthReply(&asynq.QueueInfo{Archived: 2}, nil, nil, nil, 0, time.Unix(9, 0))
	if reply.Status != "warn" {
		t.Fatalf("status = %q, want warn（有死信任务）", reply.Status)
	}
	if reply.Archived != 2 {
		t.Fatalf("archived = %d, want 2", reply.Archived)
	}
}

func TestBuildSpiderHealthReply_QueueNotFoundIsEmpty(t *testing.T) {
	// 全新部署 / asynq 键被清理后 Inspector 返回 NOT_FOUND（wrapping asynq.ErrQueueNotFound），
	// 应视为「空队列」而不是故障，否则 0 任务环境健康检查会永远 warn。
	reply := buildSpiderHealthReply(nil, asynq.ErrQueueNotFound, nil, nil, 0, time.Unix(11, 0))
	if reply.Status != "ok" {
		t.Fatalf("status = %q, want ok（NOT_FOUND 视为空队列）", reply.Status)
	}
	if reply.Queued != 0 || reply.Running != 0 || reply.Archived != 0 {
		t.Fatalf("空队列指标应为 0: %+v", reply)
	}
}

func TestBuildSpiderHealthReply_JSONKeepsFrontendFields(t *testing.T) {
	body, err := json.Marshal(buildSpiderHealthReply(&asynq.QueueInfo{Pending: 1}, nil, nil, nil, 2, time.Unix(3, 0)))
	if err != nil {
		t.Fatalf("json.Marshal() error = %v", err)
	}
	var raw map[string]interface{}
	if err := json.Unmarshal(body, &raw); err != nil {
		t.Fatalf("json.Unmarshal() error = %v", err)
	}
	// 1B 前端 SpiderHealthResponse 契约字段 + 2A 新增 asynq 字段都必须存在。
	for _, key := range []string{
		"code", "message", "status", "queued", "running", "failedToday", "generatedAt",
		"queue", "pending", "active", "scheduled", "retry", "archived", "activeWorkers",
	} {
		if _, ok := raw[key]; !ok {
			t.Fatalf("health JSON 缺少字段 %q: %s", key, body)
		}
	}
}

func TestCountSpiderActiveWorkers(t *testing.T) {
	if got := countSpiderActiveWorkers(nil, errors.New("servers fail")); got != 0 {
		t.Fatalf("countSpiderActiveWorkers() = %d, want 0", got)
	}
	servers := []*asynq.ServerInfo{
		nil,
		{Queues: map[string]int{"spider": 1}, ActiveWorkers: make([]*asynq.WorkerInfo, 3)},
		{Queues: map[string]int{"summary": 1}, ActiveWorkers: make([]*asynq.WorkerInfo, 3)},
	}
	if got := countSpiderActiveWorkers(servers, nil); got != 3 {
		t.Fatalf("countSpiderActiveWorkers() = %d, want 3", got)
	}
}
