package service

// 同步导出进程内限流（03 §5.5）：每用户 6 次/分钟 + 全局同时执行 ≤2。
//
// 单进程单体部署下足够；多实例由 Nginx/网关兜底。参数是代码常量（05 §1 第 7 轮），
// 仅测试注入小值验证 429 与并发信号量。

import (
	"math"
	"sync"
	"time"
)

// exportLimiter 是同步导出的进程内限流器（per-user 滑动窗口 + 全局 in-flight 信号量）。
type exportLimiter struct {
	mu       sync.Mutex
	hits     map[int64][]time.Time
	limit    int
	window   time.Duration
	inFlight chan struct{}
	now      func() time.Time
}

// newExportLimiter 构造限流器；perMinute<=0 关闭频率限制，maxInFlight<=0 关闭并发限制（测试用）。
func newExportLimiter(perMinute, maxInFlight int) *exportLimiter {
	limiter := &exportLimiter{
		hits:   make(map[int64][]time.Time),
		limit:  perMinute,
		window: time.Minute,
		now:    time.Now,
	}
	if maxInFlight > 0 {
		limiter.inFlight = make(chan struct{}, maxInFlight)
	}
	return limiter
}

// acquire 先占并发槽、再记频率：
//   - 并发已满 → 429「导出繁忙，请稍后再试」（不消耗频率配额）；
//   - 本用户窗口内已达上限 → 429「导出过于频繁，请 1 分钟后再试」+ Retry-After 60。
func (l *exportLimiter) acquire(userID int64) error {
	if l == nil {
		return nil
	}
	if l.inFlight != nil {
		select {
		case l.inFlight <- struct{}{}:
		default:
			return exportRateLimited("导出繁忙，请稍后再试", 1)
		}
	}
	if l.limit <= 0 || l.window <= 0 {
		return nil
	}
	now := l.now()
	cutoff := now.Add(-l.window)
	l.mu.Lock()
	kept := l.hits[userID][:0]
	for _, at := range l.hits[userID] {
		if at.After(cutoff) {
			kept = append(kept, at)
		}
	}
	if len(kept) >= l.limit {
		l.hits[userID] = kept
		l.mu.Unlock()
		l.release()
		return exportRateLimited("导出过于频繁，请 1 分钟后再试", 60)
	}
	l.hits[userID] = append(kept, now)
	// 顺手清理过期 key，防止大量用户/随机 ID 打爆内存（上限 10 万键，与认领限流同口径）。
	if len(l.hits) > 100000 {
		for key, times := range l.hits {
			if len(times) == 0 || times[len(times)-1].Before(cutoff) {
				delete(l.hits, key)
			}
		}
	}
	l.mu.Unlock()
	return nil
}

// release 释放并发槽（acquire 返回 nil 后必须 defer release）。
func (l *exportLimiter) release() {
	if l == nil || l.inFlight == nil {
		return
	}
	select {
	case <-l.inFlight:
	default:
	}
}

// ---------------------------------------------------------------- 异步创建频率限流

// exportWindowLimiter 是进程内 per-user 滑动窗口限流（异步导出创建 10 次/小时，05 §2）。
// 单进程单体部署足够；多实例时由网关兜底（与同步限流同一取舍）。
type exportWindowLimiter struct {
	mu     sync.Mutex
	hits   map[int64][]time.Time
	limit  int
	window time.Duration
	now    func() time.Time
}

// newExportWindowLimiter 构造限流器；limit<=0 关闭限流。
func newExportWindowLimiter(limit int, window time.Duration) *exportWindowLimiter {
	return &exportWindowLimiter{
		hits:   make(map[int64][]time.Time),
		limit:  limit,
		window: window,
		now:    time.Now,
	}
}

// allow 记录一次请求并返回是否放行；被限流时同时返回滑动窗口剩余秒数（P2-4：用于 Retry-After，
// 不能固定写死 3600）。窗口外的历史记录顺带清理。
func (l *exportWindowLimiter) allow(userID int64) (bool, int) {
	if l == nil || l.limit <= 0 || l.window <= 0 {
		return true, 0
	}
	now := l.now()
	cutoff := now.Add(-l.window)
	l.mu.Lock()
	defer l.mu.Unlock()
	kept := l.hits[userID][:0]
	for _, at := range l.hits[userID] {
		if at.After(cutoff) {
			kept = append(kept, at)
		}
	}
	if len(kept) >= l.limit {
		l.hits[userID] = kept
		// 最早一条命中滑出窗口即可再试：向上取整到秒，最少 1 秒。
		retryAfter := int(math.Ceil(l.window.Seconds() - now.Sub(kept[0]).Seconds()))
		if retryAfter < 1 {
			retryAfter = 1
		}
		return false, retryAfter
	}
	l.hits[userID] = append(kept, now)
	if len(l.hits) > 100000 {
		for key, times := range l.hits {
			if len(times) == 0 || times[len(times)-1].Before(cutoff) {
				delete(l.hits, key)
			}
		}
	}
	return true, 0
}
