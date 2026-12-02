package service

import (
	"context"
	"testing"

	"cwxu-algo/api/core/v1/contest_log"
	kratoserrors "github.com/go-kratos/kratos/v2/errors"
)

// TestGetContestRankingInvalidContestIdReturnsNotFound 覆盖 docs/06 §4B 第 3 点
// “GetContestRanking 查不到返回 404”：非法/不存在的比赛 ID 必须给出 404 语义，
// 而不是 200 空榜单或 500，前端才能据此展示“比赛不存在”。
func TestGetContestRankingInvalidContestIdReturnsNotFound(t *testing.T) {
	svc := ContestLogService{} // 非法 ID 在查库前就被拒绝，零值服务即可覆盖该分支
	for _, contestID := range []string{"", "abc", "-1", "0", "   "} {
		_, err := svc.GetContestRanking(context.Background(), &contest_log.GetContestRankingReq{ContestId: contestID})
		if err == nil {
			t.Fatalf("contestId=%q 应返回 404 错误", contestID)
		}
		if code := kratoserrors.Code(err); code != 404 {
			t.Fatalf("contestId=%q 错误码 = %d, want 404 (err=%v)", contestID, code, err)
		}
	}
}
