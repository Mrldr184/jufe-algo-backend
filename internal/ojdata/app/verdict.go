package app

// 判题状态口径的对外出口（08 §2.7-2）。
//
// verdict 归一化归 OJD，抓取管线（OJI）只能通过 app 层问：它要判断「这一行能不能
// 让增量 checkpoint 越过」，而 ojdata 的 internal 不可 import。

import "jufe-algo/internal/ojdata/internal/domain"

// PendingVerdict reports a raw judge status the platform has not finished judging yet.
//
// 这类行照常入库（用户立刻能看到），但 checkpoint 不许越过它：下一轮增量抓取要再拿到
// 这一行，等平台给出终态后由 ingest 的条件 upsert 把 UNKNOWN 改正成真实 verdict。
func PendingVerdict(raw string) bool { return domain.PendingStatus(raw) }
