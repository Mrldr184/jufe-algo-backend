package model

import "time"

// ContestLog 比赛记录的只读 DTO。
//
// 0B 起它不再对应任何数据库表：数据来自 contests + contest_participations JOIN，
// 也用于承载各平台爬虫 FetchContestLog 的抓取结果并组装对外 proto。
// ID 为 contests.id（稳定自增主键），Rank/AcCount/TotalCount 来自用户参赛记录。
type ContestLog struct {
	ID          uint      // 比赛记录 ID（contests.id）
	Platform    string    // 平台
	UserID      int64     // 用户 ID
	ContestId   string    // OJ 侧比赛 ID
	ContestName string    // 比赛名称
	ContestUrl  string    // 比赛链接
	Rank        int       // 排名
	TotalCount  int       // 总题数
	AcCount     int       // 过题数
	Time        time.Time // 比赛开始时间（零值表示未知）
	EndTime     time.Time // 比赛结束时间（零值表示未知）
}
