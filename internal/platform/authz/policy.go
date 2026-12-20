package authz

// Action is a closed vocabulary of resource.verb permissions (《权限与可见性》).
type Action string

const (
	UsersRead        Action = "users.read"
	UsersUpdateSelf  Action = "users.update_self"
	UsersUpdateOther Action = "users.update_other"
	UsersDelete      Action = "users.delete"
	UsersRoleStatus  Action = "users.role_status"
	// ClassesRead is the class-list read surface (GET /api/classes): every
	// authenticated role can list classes for the public overview.
	ClassesRead Action = "classes.read"
	// ClassesReadStaff is the staff-only class-detail/member catalog surface
	// (GET /api/classes/{id}, GET /api/classes/{id}/members). Member rows stay
	// staff-only, so STUDENT is denied below.
	ClassesReadStaff Action = "classes.read_staff"
	ClassesWrite     Action = "classes.write"
	RosterWrite      Action = "roster.write"
	// RosterRead is the admin roster read surface (import log list, template
	// download and the student roster browse page).
	// 《权限与可见性》 admin.roster is ADMIN-only, and the preview diff contains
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
	// PeriodReportRead is the content-management weekly/monthly report read surface.
	PeriodReportRead Action = "period_report.read"
)

// policies is the permission matrix, one row per action.
//
// Every row spells out all four roles, Deny included: a missing key behaves exactly
// like Deny, so a cell deleted by accident would lock a role out and nothing could
// tell it apart from a deliberate one.
//
// Scope predicates live in Attrs:
//
//	Self            -> attrs.OwnerID == principal.UserID
//	SelfOrLeader    -> owner or team leader
//	AssistantScope  -> ASSISTANT limited to attrs.InAssistantScope; others allowed
var policies = map[Action]map[Role]Constraint{
	UsersRead: {RoleStudent: Any, RoleAssistant: Any, RoleAdmin: Any, RoleTeacher: Any},
	// 这两行是声明而非强制：改自己 / 改他人的强制点在 iam 的 isSelf 内联判断
	// （internal/iam/internal/http/private.go:104-149），调用点不经过这张表。
	UsersUpdateSelf:  {RoleStudent: Self, RoleAssistant: Self, RoleAdmin: Self, RoleTeacher: Self},
	UsersUpdateOther: {RoleStudent: Deny, RoleAssistant: Deny, RoleAdmin: Any, RoleTeacher: Deny},
	UsersDelete:      {RoleStudent: Deny, RoleAssistant: Deny, RoleAdmin: Any, RoleTeacher: Deny},
	UsersRoleStatus:  {RoleStudent: Deny, RoleAssistant: Deny, RoleAdmin: Any, RoleTeacher: Deny},
	ClassesRead:      {RoleStudent: Any, RoleAssistant: Any, RoleAdmin: Any, RoleTeacher: Any},
	ClassesReadStaff: {RoleStudent: Deny, RoleAssistant: Any, RoleAdmin: Any, RoleTeacher: Any},
	ClassesWrite:     {RoleStudent: Deny, RoleAssistant: Deny, RoleAdmin: Any, RoleTeacher: Deny},
	RosterRead:       {RoleStudent: Deny, RoleAssistant: Deny, RoleAdmin: Any, RoleTeacher: Deny},
	RosterWrite:      {RoleStudent: Deny, RoleAssistant: Deny, RoleAdmin: Any, RoleTeacher: Deny},
	// 《权限与可见性》: 教师只读，不能建/入队。
	TeamCreateApply: {RoleStudent: Any, RoleAssistant: Any, RoleAdmin: Any, RoleTeacher: Deny},
	TeamReview:      {RoleStudent: SelfOrLeader, RoleAssistant: SelfOrLeader, RoleAdmin: Any, RoleTeacher: Deny},
	// 教师无 OJ（《权限与可见性》 / 07 不变量）。
	OJAccountBindSync:    {RoleStudent: Self, RoleAssistant: Self, RoleAdmin: Self, RoleTeacher: Deny},
	OJAccountManageOther: {RoleStudent: Deny, RoleAssistant: Deny, RoleAdmin: Any, RoleTeacher: Deny},
	TaskCreatePersonal:   {RoleStudent: Self, RoleAssistant: Self, RoleAdmin: Self, RoleTeacher: Self},
	// 《权限与可见性》 (2026-12-14): 助教布置班级任务与管理员同权（不再限本人选课班）。
	TaskCreateClass: {RoleStudent: Deny, RoleAssistant: Any, RoleAdmin: Any, RoleTeacher: Any},
	TaskCreateTeam:  {RoleStudent: SelfOrLeader, RoleAssistant: Any, RoleAdmin: Any, RoleTeacher: Any},
	// task.update_archive covers every management write of one task — update,
	// archive and hard delete — because the owner rule is identical (《权限与可见性》:
	// 创建者本人；ADMIN 任意；助教/教师仅本人创建，无班级范围谓词).
	TaskUpdateArchive: {RoleStudent: Self, RoleAssistant: Self, RoleAdmin: Any, RoleTeacher: Self},
	// 判分与导出同权：助教要给非本人班的学生判分/导出，否则「布置了却查不了」。
	TaskManualCheck:       {RoleStudent: Deny, RoleAssistant: Any, RoleAdmin: Any, RoleTeacher: Any},
	TaskStatsExport:       {RoleStudent: Deny, RoleAssistant: Any, RoleAdmin: Any, RoleTeacher: Any},
	CulturePublishDirect:  {RoleStudent: Deny, RoleAssistant: Any, RoleAdmin: Any, RoleTeacher: Any},
	CultureReview:         {RoleStudent: Deny, RoleAssistant: Any, RoleAdmin: Any, RoleTeacher: Any},
	CulturePin:            {RoleStudent: Deny, RoleAssistant: Deny, RoleAdmin: Any, RoleTeacher: Any},
	CultureHonorWrite:     {RoleStudent: Deny, RoleAssistant: Deny, RoleAdmin: Any, RoleTeacher: Any},
	BulletinWrite:         {RoleStudent: Deny, RoleAssistant: Any, RoleAdmin: Any, RoleTeacher: Any},
	ConversationReadWrite: {RoleStudent: Self, RoleAssistant: Self, RoleAdmin: Self, RoleTeacher: Self},
	BroadcastSend:         {RoleStudent: Deny, RoleAssistant: Any, RoleAdmin: Any, RoleTeacher: Any},
	StatisticsRead:        {RoleStudent: Any, RoleAssistant: Any, RoleAdmin: Any, RoleTeacher: Any},
	// 教师无 OJ，不能导出自己的做题记录（《权限与可见性》 export.create_self ❌ TEACHER）。
	ExportCreateSelf:       {RoleStudent: Self, RoleAssistant: Self, RoleAdmin: Self, RoleTeacher: Deny},
	ExportCreateClassTeam:  {RoleStudent: Deny, RoleAssistant: AssistantScope, RoleAdmin: Any, RoleTeacher: Any},
	ExportDownload:         {RoleStudent: Self, RoleAssistant: Self, RoleAdmin: Self, RoleTeacher: Self},
	AdminRosterClassesUser: {RoleStudent: Deny, RoleAssistant: Deny, RoleAdmin: Any, RoleTeacher: Deny},
	AdminOperationLogs:     {RoleStudent: Deny, RoleAssistant: Deny, RoleAdmin: Any, RoleTeacher: Deny},
	AdminSystemHealth:      {RoleStudent: Deny, RoleAssistant: Deny, RoleAdmin: Any, RoleTeacher: Deny},
	PeriodReportRead:       {RoleStudent: Deny, RoleAssistant: Any, RoleAdmin: Any, RoleTeacher: Any},
}
