//go:build integration

package e2e_test

// W4-13 e2e 的请求/响应 JSON 形状：只声明测试断言的字段，未知字段由 encoding/json 忽略。
// 契约来源：api/openapi/private.yaml 与 components/{task,team}.yaml（W4-09）。

import "time"

// ---------------------------------------------------------------------------
// 请求/响应 JSON 形状（只声明本测试断言的字段；未知字段由 encoding/json 忽略）
// ---------------------------------------------------------------------------

type w4CreateTaskRequest struct {
	Title       string           `json:"title"`
	Description string           `json:"description"`
	StartAt     string           `json:"start_at"`
	DueAt       string           `json:"due_at"`
	Targets     []w4CreateTarget `json:"targets"`
	Items       []w4CreateItem   `json:"items"`
}

type w4CreateTarget struct {
	Type     string `json:"type"`
	TargetID string `json:"target_id"`
}

type w4CreateItem struct {
	Type        string `json:"type"`
	Platform    string `json:"platform,omitempty"`
	ProblemKey  string `json:"problem_key,omitempty"`
	ProblemName string `json:"problem_name,omitempty"`
	TargetCount *int   `json:"target_count,omitempty"`
	ManualTitle string `json:"manual_title,omitempty"`
}

type taskJSON struct {
	ID          string       `json:"id"`
	Title       string       `json:"title"`
	Description string       `json:"description"`
	CreatorID   string       `json:"creator_id"`
	CreatorRole string       `json:"creator_role"`
	StartAt     time.Time    `json:"start_at"`
	DueAt       time.Time    `json:"due_at"`
	Status      string       `json:"status"`
	CreatedAt   time.Time    `json:"created_at"`
	UpdatedAt   time.Time    `json:"updated_at"`
	ArchivedAt  *time.Time   `json:"archived_at"`
	Targets     []taskTarget `json:"targets"`
	Items       []taskItem   `json:"items"`
	ItemCount   int          `json:"item_count"`
	MyCompleted *bool        `json:"my_completed"`
}

type taskTarget struct {
	Type     string `json:"type"`
	TargetID string `json:"target_id"`
	Name     string `json:"name"`
}

type taskItem struct {
	ID          string  `json:"id"`
	Type        string  `json:"type"`
	Sort        int     `json:"sort"`
	Platform    *string `json:"platform"`
	ProblemKey  *string `json:"problem_key"`
	ProblemName *string `json:"problem_name"`
	TargetCount *int    `json:"target_count"`
	ManualTitle *string `json:"manual_title"`
}

type tasksPageJSON struct {
	Items        []taskJSON `json:"items"`
	DataSyncedAt *time.Time `json:"data_synced_at"`
	Self         string     `json:"self"`
	First        string     `json:"first"`
	Last         string     `json:"last"`
	Next         *string    `json:"next"`
}

type taskBadgeJSON struct {
	UnfinishedCount int `json:"unfinished_count"`
}

type progressJSON struct {
	TaskID       string           `json:"task_id"`
	Status       string           `json:"status"`
	Totals       progressTotals   `json:"totals"`
	Members      []progressMember `json:"members"`
	FromSnapshot bool             `json:"from_snapshot"`
	GeneratedAt  time.Time        `json:"generated_at"`
}

type progressTotals struct {
	Done    int     `json:"done"`
	Total   int     `json:"total"`
	Percent float64 `json:"percent"`
}

type progressMember struct {
	UserID    string         `json:"user_id"`
	Username  string         `json:"username"`
	Name      string         `json:"name"`
	ClassName *string        `json:"class_name"`
	TeamName  *string        `json:"team_name"`
	Done      int            `json:"done"`
	Total     int            `json:"total"`
	Percent   float64        `json:"percent"`
	Completed bool           `json:"completed"`
	Items     []progressItem `json:"items"`
}

type progressItem struct {
	ItemID  string `json:"item_id"`
	Done    bool   `json:"done"`
	Checked *bool  `json:"checked"`
}

type statisticsJSON struct {
	TaskID         string     `json:"task_id"`
	Title          string     `json:"title"`
	Status         string     `json:"status"`
	StartAt        time.Time  `json:"start_at"`
	DueAt          time.Time  `json:"due_at"`
	TotalMembers   int        `json:"total_members"`
	DoneMembers    int        `json:"done_members"`
	CompletionRate float64    `json:"completion_rate"`
	Items          []itemStat `json:"items"`
	FromSnapshot   bool       `json:"from_snapshot"`
	GeneratedAt    time.Time  `json:"generated_at"`
}

type itemStat struct {
	ItemID    string `json:"item_id"`
	Type      string `json:"type"`
	Sort      int    `json:"sort"`
	Label     string `json:"label"`
	DoneCount int    `json:"done_count"`
}

type checkResultJSON struct {
	TaskID    string     `json:"task_id"`
	ItemID    string     `json:"item_id"`
	UserID    string     `json:"user_id"`
	Checked   bool       `json:"checked"`
	CheckedBy string     `json:"checked_by"`
	CheckedAt *time.Time `json:"checked_at"`
	Note      *string    `json:"note"`
}

type targetSummaryPageJSON struct {
	Items []targetSummaryJSON `json:"items"`
}

type targetSummaryJSON struct {
	TaskID         string  `json:"task_id"`
	Title          string  `json:"title"`
	Status         string  `json:"status"`
	ItemCount      int     `json:"item_count"`
	TotalMembers   int     `json:"total_members"`
	DoneMembers    int     `json:"done_members"`
	CompletionRate float64 `json:"completion_rate"`
}

type teamJSON struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	Intro       string    `json:"intro"`
	Announce    string    `json:"announcement"`
	Leader      teamRef   `json:"leader"`
	MemberCount int       `json:"member_count"`
	Status      string    `json:"status"`
	MyRole      *string   `json:"my_role"`
	CreatedAt   time.Time `json:"created_at"`
}

type teamsPageJSON struct {
	Items []teamJSON `json:"items"`
	Self  string     `json:"self"`
	First string     `json:"first"`
	Last  string     `json:"last"`
	Next  *string    `json:"next"`
}

type teamRef struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type teamMemberListJSON struct {
	Items []teamMemberJSON `json:"items"`
}

type teamMemberJSON struct {
	UserID   string    `json:"user_id"`
	Username string    `json:"username"`
	Name     string    `json:"name"`
	Role     string    `json:"role"`
	JoinedAt time.Time `json:"joined_at"`
}

type applicationsPageJSON struct {
	Items []applicationJSON `json:"items"`
}

type applicationJSON struct {
	ID                string     `json:"id"`
	TeamID            string     `json:"team_id"`
	TeamName          string     `json:"team_name"`
	User              teamRef    `json:"user"`
	Status            string     `json:"status"`
	Reason            *string    `json:"reason"`
	ReviewerID        *string    `json:"reviewer_id"`
	ReviewedAt        *time.Time `json:"reviewed_at"`
	ViewedByApplicant bool       `json:"viewed_by_applicant"`
	CreatedAt         time.Time  `json:"created_at"`
}

type teamBadgeJSON struct {
	PendingApplications int `json:"pending_applications"`
	ApplicationUpdates  int `json:"application_updates"`
}

type teamStatisticsJSON struct {
	TeamID        string  `json:"team_id"`
	TeamName      string  `json:"team_name"`
	Members       int     `json:"members"`
	TotalAC       int     `json:"total_ac"`
	WeekAC        int     `json:"week_ac"`
	AvgAC         float64 `json:"avg_ac"`
	ActiveMembers *int    `json:"active_members"`
}

type rankingsPageJSON struct {
	Items  []rankingRowJSON `json:"items"`
	Scope  string           `json:"scope"`
	Period string           `json:"period"`
	Self   string           `json:"self"`
	First  string           `json:"first"`
	Last   string           `json:"last"`
	Next   *string          `json:"next"`
}

type rankingRowJSON struct {
	Rank         int        `json:"rank"`
	UserID       string     `json:"user_id"`
	Username     string     `json:"username"`
	Name         string     `json:"name"`
	Role         string     `json:"role"`
	ClassID      *string    `json:"class_id"`
	ClassName    *string    `json:"class_name"`
	TeamID       *string    `json:"team_id"`
	TeamName     *string    `json:"team_name"`
	Score        int        `json:"score"`
	WeekScore    *int       `json:"week_score"`
	LastSubmitAt *time.Time `json:"last_submit_at"`
}
