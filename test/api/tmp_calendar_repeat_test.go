package api_test

// 临时（t18）：验证启动抓取被隔离后，赛历「恰好 3 行」用例连续多轮稳定。用完即删。

import (
	"fmt"
	"testing"
)

func TestTmpContestCalendarStable(t *testing.T) {
	for round := 0; round < 10; round++ {
		t.Run(fmt.Sprintf("round-%02d", round), func(t *testing.T) {
			TestContestCalendarPhaseG20(t)
		})
	}
}
