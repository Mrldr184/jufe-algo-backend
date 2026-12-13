package domain

// 定时同步的失败退避（08 §2.7-5）。
//
// 背景：从未成功过的绑定（last_success_at IS NULL）会被每小时扫描反复重新建单
// （≈24 条/天/人），作业页刷屏且没有意义。失败后按「连续失败次数」指数退避，成功
// 即清零（MarkSyncStateSucceeded 同时把 next_retry_at 置空）。
//
// 序列：1h → 2h → 4h → 8h → 16h → 24h（上限，不再增长）。第 0 次（还没失败过）
// 与第 1 次共用 1h。退避只作用于周期扫描；BIND/MANUAL/REBUILD 作业由调用方直接入队，
// 不受退避影响（08 §2.6-4 的首次全量抓取语义不变）。

import "time"

const (
	// RetryBaseDelay 是第一次失败后的等待时间。
	RetryBaseDelay = time.Hour
	// RetryMaxDelay 是退避上限：再多的连续失败也不会超过这个间隔。
	RetryMaxDelay = 24 * time.Hour
)

// RetryDelay 返回「连续失败 consecutiveFail 次后」到下一次定时重试的等待时间。
func RetryDelay(consecutiveFail int) time.Duration {
	if consecutiveFail <= 1 || RetryBaseDelay <= 0 {
		return RetryBaseDelay
	}
	delay := RetryBaseDelay
	for step := 2; step <= consecutiveFail; step++ {
		if delay >= RetryMaxDelay {
			break
		}
		delay *= 2
	}
	if delay > RetryMaxDelay {
		return RetryMaxDelay
	}
	return delay
}
