package authz

// Action is a closed vocabulary of resource.verb permissions (08 §0.1).
type Action string

const (
	UsersRead        Action = "users.read"
	UsersUpdateSelf  Action = "users.update_self"
	UsersUpdateOther Action = "users.update_other"
	UsersDelete      Action = "users.delete"
	UsersRoleStatus  Action = "users.role_status"
	ClassesRead      Action = "classes.read"
	// ClassesReadStaff is the class-catalog read surface (list/detail/members).
	// 08 §0.1 attaches the scope note "学生走统计接口，不读列表" to classes.read:
	// students read their class through the statistics endpoints, so the catalog
	// endpoints themselves are staff-only (STUDENT absent below means Deny).
	ClassesReadStaff Action = "classes.read_staff"
	ClassesWrite     Action = "classes.write"
	RosterWrite      Action = "roster.write"
	// RosterRead is the admin roster read surface (import log list, template
	// download and the student roster browse page).
	// 08 §0.1 admin.roster is ADMIN-only, and the preview diff contains
	// student_id + name + class (the P0 leak this action closes).
	RosterRead             Action = "roster.read"
	TeamCreateApply        Action = "team.create_apply"
	TeamReview             Action = "team.review"
	OJAccountBindSync      Action = "oj_account.bind_sync"
	OJAccountManageOther   Action = "oj_account.manage_other"
	TaskCreatePersonal     Action = "task.create_personal"
	TaskCreateClass        Action = "task.create_class"
	TaskCreateTeam         Action = "task.create_team"
	TaskUpdateArchive      Action = "task.update_archive"
	TaskManualCheck        Action = "task.manual_check"
	TaskStatsExport        Action = "task.stats_export"
	CulturePublishDirect   Action = "culture.publish_direct"
	CultureReview          Action = "culture.review"
	CulturePin             Action = "culture.pin"
	CultureHonorWrite      Action = "culture.honor_write"
	BulletinWrite          Action = "bulletin.write"
	ConversationReadWrite  Action = "conversation.read_write"
	BroadcastSend          Action = "broadcast.send"
	StatisticsRead         Action = "statistics.read"
	ExportCreateSelf       Action = "export.create_self"
	ExportCreateClassTeam  Action = "export.create_class_team_task"
	ExportDownload         Action = "export.download"
	AdminRosterClassesUser Action = "admin.roster_classes_users_teams"
	AdminOperationLogs     Action = "admin.operation_logs_config"
	// AdminSystemHealth is the ADMIN diagnostics read (GET /api/admin/system/health).
	// It is separate from admin.operation_logs_config because it exposes runtime state
	// (DB/migration/River) rather than stored ops data.
	AdminSystemHealth Action = "admin.system_health"
)

// policies is the 08 §0.1 matrix, one row per action.
//
// Reading guide: a missing role entry means Deny. Scope predicates live in Attrs:
//
//	Self            -> attrs.OwnerID == principal.UserID
//	SelfOrLeader    -> owner or team leader
//	AssistantScope  -> ASSISTANT limited to attrs.InAssistantScope; others allowed
var policies = map[Action]map[Role]Constraint{
	UsersRead:        {RoleStudent: Any, RoleAssistant: Any, RoleAdmin: Any, RoleTeacher: Any},
	UsersUpdateSelf:  {RoleStudent: Self, RoleAssistant: Self, RoleAdmin: Self, RoleTeacher: Self},
	UsersUpdateOther: {RoleAdmin: Any},
	UsersDelete:      {RoleAdmin: Any},
	UsersRoleStatus:  {RoleAdmin: Any},
	ClassesRead:      {RoleStudent: Any, RoleAssistant: Any, RoleAdmin: Any, RoleTeacher: Any},
	ClassesReadStaff: {RoleAssistant: Any, RoleAdmin: Any, RoleTeacher: Any},
	ClassesWrite:     {RoleAdmin: Any},
	RosterRead:       {RoleAdmin: Any},
	RosterWrite:      {RoleAdmin: Any},
	// 08 §0.1: 教师只读，不能建/入队。
	TeamCreateApply: {RoleStudent: Any, RoleAssistant: Any, RoleAdmin: Any},
	TeamReview:      {RoleStudent: SelfOrLeader, RoleAssistant: SelfOrLeader, RoleAdmin: Any},
	// 教师无 OJ（08 §0.1 / 07 不变量）。
	OJAccountBindSync:    {RoleStudent: Self, RoleAssistant: Self, RoleAdmin: Self},
	OJAccountManageOther: {RoleAdmin: Any},
	TaskCreatePersonal:   {RoleStudent: Self, RoleAssistant: Self, RoleAdmin: Self, RoleTeacher: Self},
	// 08 §0.1 (2026-12-14): 助教布置班级任务与管理员同权（不再限本人选课班）。
	TaskCreateClass: {RoleAssistant: Any, RoleAdmin: Any, RoleTeacher: Any},
	TaskCreateTeam:  {RoleStudent: SelfOrLeader, RoleAssistant: Any, RoleAdmin: Any, RoleTeacher: Any},
	// task.update_archive covers every management write of one task — update,
	// archive and hard delete — because the owner rule is identical (08 §0.1:
	// 创建者本人；ADMIN 任意；助教/教师仅本人创建，无班级范围谓词).
	TaskUpdateArchive: {RoleStudent: Self, RoleAssistant: Self, RoleAdmin: Any, RoleTeacher: Self},
	// 判分与导出同权：助教要给非本人班的学生判分/导出，否则「布置了却查不了」。
	TaskManualCheck:       {RoleAssistant: Any, RoleAdmin: Any, RoleTeacher: Any},
	TaskStatsExport:       {RoleAssistant: Any, RoleAdmin: Any, RoleTeacher: Any},
	CulturePublishDirect:  {RoleAssistant: Any, RoleAdmin: Any, RoleTeacher: Any},
	CultureReview:         {RoleAssistant: Any, RoleAdmin: Any, RoleTeacher: Any},
	CulturePin:            {RoleAdmin: Any, RoleTeacher: Any},
	CultureHonorWrite:     {RoleAdmin: Any, RoleTeacher: Any},
	BulletinWrite:         {RoleAssistant: Any, RoleAdmin: Any, RoleTeacher: Any},
	ConversationReadWrite: {RoleStudent: Self, RoleAssistant: Self, RoleAdmin: Self, RoleTeacher: Self},
	BroadcastSend:         {RoleAssistant: Any, RoleAdmin: Any, RoleTeacher: Any},
	StatisticsRead:        {RoleStudent: Any, RoleAssistant: Any, RoleAdmin: Any, RoleTeacher: Any},
	// 教师无 OJ，不能导出自己的做题记录（08 §0.1 export.create_self ❌ TEACHER）。
	ExportCreateSelf:       {RoleStudent: Self, RoleAssistant: Self, RoleAdmin: Self},
	ExportCreateClassTeam:  {RoleAssistant: AssistantScope, RoleAdmin: Any, RoleTeacher: Any},
	ExportDownload:         {RoleStudent: Self, RoleAssistant: Self, RoleAdmin: Self, RoleTeacher: Self},
	AdminRosterClassesUser: {RoleAdmin: Any},
	AdminOperationLogs:     {RoleAdmin: Any},
	AdminSystemHealth:      {RoleAdmin: Any},
}
