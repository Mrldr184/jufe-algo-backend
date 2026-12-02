package event

type SpiderEvent struct {
	UserId      int64  `json:"user_id"`
	NeedAll     bool   `json:"need_all"`
	JobId       int64  `json:"job_id"`
	Platform    string `json:"platform"`
	AllowShrink bool   `json:"allow_shrink"` // 允许全量结果少于旧数据（换绑新账号场景）；旧消息缺该字段即为 false
}

type SummaryEvent struct {
	UserId int64  `json:"user_id"`
	Type   string `json:"type"`
}
