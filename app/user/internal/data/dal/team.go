package dal

// 二期团队数据访问层（spec §7；迁移 0008）。
//
// 事务约定：所有可能并发修改成员数的写操作（审批通过 / 移出 / 退出 / 转让 / 解散 / 改名）
// 都由 service 先对 teams 行 SELECT ... FOR UPDATE 再加锁，因此本文件把「行锁读取」暴露成
// GetTeamForUpdate / GetMemberForUpdate，事务句柄由 service 传入（tx 为 nil 时用默认连接）。

import (
	"context"
	"fmt"
	"strings"
	"time"

	"jufe-algo/app/user/internal/data"
	"jufe-algo/app/user/internal/data/model"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// lockForUpdate 构造 SELECT ... FOR UPDATE 子句（审批/移出/转让/解散的事务统一用它加行锁）。
func lockForUpdate() clause.Expression {
	return clause.Locking{Strength: "UPDATE"}
}

// TeamDal 团队/成员/申请的数据访问。
type TeamDal struct {
	db *gorm.DB
}

// NewTeamDal 构造团队 DAL。
func NewTeamDal(d *data.Data) *TeamDal {
	return &TeamDal{db: d.DB}
}

// TeamListRow 是团队列表/后台团队列表的一行（含组长姓名与当前成员数）。
type TeamListRow struct {
	ID         int64     `gorm:"column:id"`
	Name       string    `gorm:"column:name"`
	Intro      string    `gorm:"column:intro"`
	LeaderID   int64     `gorm:"column:leader_id"`
	LeaderName string    `gorm:"column:leader_name"`
	Status     string    `gorm:"column:status"`
	CreatedAt  time.Time `gorm:"column:created_at"`
	Members    int64     `gorm:"column:members"`
}

// TeamMemberRow 是团队成员列表的一行（联表 users 取展示字段）。
type TeamMemberRow struct {
	UserID   int64     `gorm:"column:user_id"`
	Username string    `gorm:"column:username"`
	Name     string    `gorm:"column:name"`
	Avatar   string    `gorm:"column:avatar"`
	Role     string    `gorm:"column:role"`
	JoinedAt time.Time `gorm:"column:joined_at"`
}

// TeamApplicationRow 是申请列表的一行（申请人/团队展示字段已联表取出）。
type TeamApplicationRow struct {
	ID                int64      `gorm:"column:id"`
	TeamID            int64      `gorm:"column:team_id"`
	TeamName          string     `gorm:"column:team_name"`
	TeamStatus        string     `gorm:"column:team_status"`
	UserID            int64      `gorm:"column:user_id"`
	UserName          string     `gorm:"column:user_name"`
	UserAvatar        string     `gorm:"column:user_avatar"`
	Reason            string     `gorm:"column:reason"`
	Status            string     `gorm:"column:status"`
	ViewedByApplicant bool       `gorm:"column:viewed_by_applicant"`
	ReviewerID        int64      `gorm:"column:reviewer_id"`
	CreatedAt         time.Time  `gorm:"column:created_at"`
	ReviewedAt        *time.Time `gorm:"column:reviewed_at"`
}

// TeamListFilter 团队列表过滤条件。
type TeamListFilter struct {
	Keyword  string
	Status   string // active / disbanded；空串表示全部
	Sort     string // created（默认）/ members
	Page     int64
	PageSize int64
}

func usableTx(tx *gorm.DB, db *gorm.DB) *gorm.DB {
	if tx != nil {
		return tx
	}
	return db
}

// ---------------------------------------------------------------- teams

// GetTeam 按 ID 读取团队；不存在返回 (nil,nil)。
func (d *TeamDal) GetTeam(ctx context.Context, teamID int64) (*model.Team, error) {
	if teamID <= 0 {
		return nil, nil
	}
	var team model.Team
	err := d.db.WithContext(ctx).Where("id = ?", teamID).First(&team).Error
	if err == gorm.ErrRecordNotFound {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &team, nil
}

// GetTeamForUpdate 在事务内读取并锁定 teams 行（SELECT ... FOR UPDATE）。
// 审批通过前必须调用：同一团队的所有成员数变更因此串行化，保证「含队长 ≤10 人」并发安全。
func (d *TeamDal) GetTeamForUpdate(tx *gorm.DB, teamID int64) (*model.Team, error) {
	if tx == nil {
		return nil, fmt.Errorf("team dal: GetTeamForUpdate 需要事务")
	}
	if teamID <= 0 {
		return nil, nil
	}
	var team model.Team
	err := tx.Where("id = ?", teamID).Clauses(lockForUpdate()).First(&team).Error
	if err == gorm.ErrRecordNotFound {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &team, nil
}

// NameTaken 判断 active 团队里是否已有同名团队（不区分大小写）；excludeTeamID 用于改名时排除自己。
func (d *TeamDal) NameTaken(ctx context.Context, name string, excludeTeamID int64) (bool, error) {
	query := d.db.WithContext(ctx).Model(&model.Team{}).
		Where("status = ? AND LOWER(name) = LOWER(?)", model.TeamStatusActive, name)
	if excludeTeamID > 0 {
		query = query.Where("id <> ?", excludeTeamID)
	}
	var count int64
	if err := query.Count(&count).Error; err != nil {
		return false, err
	}
	return count > 0, nil
}

// CreateTeam 插入团队主体。
func (d *TeamDal) CreateTeam(ctx context.Context, team *model.Team) error {
	if team == nil {
		return fmt.Errorf("team dal: team 不能为 nil")
	}
	return d.db.WithContext(ctx).Create(team).Error
}

// UpdateTeamFields 更新团队可编辑字段（name/intro/announcement），并刷新 updated_at。
func (d *TeamDal) UpdateTeamFields(tx *gorm.DB, teamID int64, updates map[string]any) error {
	if len(updates) == 0 {
		return nil
	}
	updates["updated_at"] = time.Now()
	return usableTx(tx, d.db).Model(&model.Team{}).Where("id = ?", teamID).Updates(updates).Error
}

// DisbandTeam 把团队状态置为 disbanded（成员行与 pending 申请由 service 在同一事务删除/取消）。
func (d *TeamDal) DisbandTeam(tx *gorm.DB, teamID int64) error {
	return usableTx(tx, d.db).Model(&model.Team{}).
		Where("id = ? AND status = ?", teamID, model.TeamStatusActive).
		Updates(map[string]any{"status": model.TeamStatusDisbanded, "updated_at": time.Now()}).Error
}

// ListTeams 分页查询团队列表（status 为空表示 active+disbanded 全查，供后台治理）。
func (d *TeamDal) ListTeams(ctx context.Context, filter TeamListFilter) ([]TeamListRow, int64, error) {
	page, pageSize := filter.Page, filter.PageSize
	if page < 1 {
		page = 1
	}
	if pageSize < 1 {
		pageSize = 10
	}
	if pageSize > 100 {
		pageSize = 100
	}

	countQuery := d.db.WithContext(ctx).Model(&model.Team{})
	if filter.Status != "" {
		countQuery = countQuery.Where("status = ?", filter.Status)
	}
	if keyword := strings.TrimSpace(filter.Keyword); keyword != "" {
		countQuery = countQuery.Where("name ILIKE ?", "%"+keyword+"%")
	}
	var total int64
	if err := countQuery.Count(&total).Error; err != nil {
		return nil, 0, err
	}

	query := d.db.WithContext(ctx).Table("teams AS t").
		Joins("LEFT JOIN users AS u ON u.id = t.leader_id AND u.deleted_at IS NULL").
		Joins("LEFT JOIN team_members AS m ON m.team_id = t.id")
	if filter.Status != "" {
		query = query.Where("t.status = ?", filter.Status)
	}
	if keyword := strings.TrimSpace(filter.Keyword); keyword != "" {
		query = query.Where("t.name ILIKE ?", "%"+keyword+"%")
	}
	order := "t.created_at DESC, t.id DESC"
	if filter.Sort == "members" {
		order = "members DESC, t.created_at DESC, t.id DESC"
	}
	var rows []TeamListRow
	err := query.
		Select("t.id, t.name, t.intro, t.leader_id, COALESCE(u.name, '') AS leader_name, t.status, t.created_at, COUNT(m.user_id) AS members").
		Group("t.id, u.name").
		Order(order).
		Limit(int(pageSize)).
		Offset(int((page - 1) * pageSize)).
		Scan(&rows).Error
	if err != nil {
		return nil, 0, err
	}
	if rows == nil {
		rows = []TeamListRow{}
	}
	return rows, total, nil
}

// GetUserName 读取用户展示名（团队详情里组长可能已不在成员表时兜底取名字）。
func (d *TeamDal) GetUserName(ctx context.Context, userID int64) (string, error) {
	if userID <= 0 {
		return "", nil
	}
	var user model.User
	err := d.db.WithContext(ctx).Select("id", "name").Where("id = ?", userID).First(&user).Error
	if err == gorm.ErrRecordNotFound {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return user.Name, nil
}

// ---------------------------------------------------------------- team_members

// GetMembershipByUser 返回用户当前所在团队（一人一队）；未加入任何团队返回 (nil,nil)。
func (d *TeamDal) GetMembershipByUser(ctx context.Context, userID int64) (*model.TeamMember, error) {
	return d.getMembership(d.db.WithContext(ctx), userID)
}

// GetMembershipByUserTx 事务内读取用户当前所在团队（用于审批时校验申请人是否已入队）。
func (d *TeamDal) GetMembershipByUserTx(tx *gorm.DB, userID int64) (*model.TeamMember, error) {
	return d.getMembership(usableTx(tx, d.db), userID)
}

func (d *TeamDal) getMembership(db *gorm.DB, userID int64) (*model.TeamMember, error) {
	if userID <= 0 {
		return nil, nil
	}
	var member model.TeamMember
	err := db.Where("user_id = ?", userID).First(&member).Error
	if err == gorm.ErrRecordNotFound {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &member, nil
}

// GetMember 读取团队内某成员；不存在返回 (nil,nil)。
func (d *TeamDal) GetMember(ctx context.Context, teamID, userID int64) (*model.TeamMember, error) {
	return d.getMember(d.db.WithContext(ctx), teamID, userID)
}

// GetMemberForUpdate 事务内锁定团队成员行。
func (d *TeamDal) GetMemberForUpdate(tx *gorm.DB, teamID, userID int64) (*model.TeamMember, error) {
	if tx == nil {
		return nil, fmt.Errorf("team dal: GetMemberForUpdate 需要事务")
	}
	return d.getMember(tx.Clauses(lockForUpdate()), teamID, userID)
}

func (d *TeamDal) getMember(db *gorm.DB, teamID, userID int64) (*model.TeamMember, error) {
	if teamID <= 0 || userID <= 0 {
		return nil, nil
	}
	var member model.TeamMember
	err := db.Where("team_id = ? AND user_id = ?", teamID, userID).First(&member).Error
	if err == gorm.ErrRecordNotFound {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &member, nil
}

// CountMembers 统计团队当前成员数（含队长）。
func (d *TeamDal) CountMembers(tx *gorm.DB, teamID int64) (int64, error) {
	var count int64
	err := usableTx(tx, d.db).Model(&model.TeamMember{}).Where("team_id = ?", teamID).Count(&count).Error
	return count, err
}

// ListMemberRows 列出团队成员（联表 users 取展示字段；组长排最前）。
func (d *TeamDal) ListMemberRows(ctx context.Context, teamID int64) ([]TeamMemberRow, error) {
	var rows []TeamMemberRow
	err := d.db.WithContext(ctx).Table("team_members AS m").
		Select("m.user_id, u.username, u.name, u.avatar, m.role, m.joined_at").
		Joins("JOIN users AS u ON u.id = m.user_id AND u.deleted_at IS NULL").
		Where("m.team_id = ?", teamID).
		Order("CASE WHEN m.role = 'leader' THEN 0 ELSE 1 END, m.joined_at ASC, m.user_id ASC").
		Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	if rows == nil {
		rows = []TeamMemberRow{}
	}
	return rows, nil
}

// AddMember 插入团队成员。
func (d *TeamDal) AddMember(tx *gorm.DB, member *model.TeamMember) error {
	if member == nil {
		return fmt.Errorf("team dal: member 不能为 nil")
	}
	return usableTx(tx, d.db).Create(member).Error
}

// RemoveMember 删除团队成员行（不做软删，保证被移出/退出后可立即加入新队）。
func (d *TeamDal) RemoveMember(tx *gorm.DB, teamID, userID int64) (int64, error) {
	result := usableTx(tx, d.db).Where("team_id = ? AND user_id = ?", teamID, userID).Delete(&model.TeamMember{})
	return result.RowsAffected, result.Error
}

// RemoveAllMembers 解散时删除团队全部成员行。
func (d *TeamDal) RemoveAllMembers(tx *gorm.DB, teamID int64) (int64, error) {
	result := usableTx(tx, d.db).Where("team_id = ?", teamID).Delete(&model.TeamMember{})
	return result.RowsAffected, result.Error
}

// UpdateMemberRole 更新成员角色（转让组长时把原组长降为 member、新组长升为 leader）。
func (d *TeamDal) UpdateMemberRole(tx *gorm.DB, teamID, userID int64, role string) error {
	return usableTx(tx, d.db).Model(&model.TeamMember{}).
		Where("team_id = ? AND user_id = ?", teamID, userID).
		Update("role", role).Error
}

// SetLeader 把 teams.leader_id 指向新组长。
func (d *TeamDal) SetLeader(tx *gorm.DB, teamID, leaderID int64) error {
	return usableTx(tx, d.db).Model(&model.Team{}).Where("id = ?", teamID).
		Updates(map[string]any{"leader_id": leaderID, "updated_at": time.Now()}).Error
}

// ---------------------------------------------------------------- team_applications

// GetApplication 按 ID 读取申请；不存在返回 (nil,nil)。
func (d *TeamDal) GetApplication(ctx context.Context, applicationID int64) (*model.TeamApplication, error) {
	return d.getApplication(d.db.WithContext(ctx), applicationID)
}

// GetApplicationForUpdate 事务内锁定申请行。
func (d *TeamDal) GetApplicationForUpdate(tx *gorm.DB, applicationID int64) (*model.TeamApplication, error) {
	if tx == nil {
		return nil, fmt.Errorf("team dal: GetApplicationForUpdate 需要事务")
	}
	return d.getApplication(tx.Clauses(lockForUpdate()), applicationID)
}

func (d *TeamDal) getApplication(db *gorm.DB, applicationID int64) (*model.TeamApplication, error) {
	if applicationID <= 0 {
		return nil, nil
	}
	var app model.TeamApplication
	err := db.Where("id = ?", applicationID).First(&app).Error
	if err == gorm.ErrRecordNotFound {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &app, nil
}

// GetPendingApplication 查用户对某团队是否已有待审申请；不存在返回 (nil,nil)。
func (d *TeamDal) GetPendingApplication(ctx context.Context, teamID, userID int64) (*model.TeamApplication, error) {
	var app model.TeamApplication
	err := d.db.WithContext(ctx).
		Where("team_id = ? AND user_id = ? AND status = ?", teamID, userID, model.TeamApplicationPending).
		First(&app).Error
	if err == gorm.ErrRecordNotFound {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &app, nil
}

// CreateApplication 插入新申请（pending）。
func (d *TeamDal) CreateApplication(ctx context.Context, app *model.TeamApplication) error {
	if app == nil {
		return fmt.Errorf("team dal: application 不能为 nil")
	}
	return d.db.WithContext(ctx).Create(app).Error
}

// ListPendingByTeam 返回团队待审批申请（联表申请人信息，按提交时间正序）。
func (d *TeamDal) ListPendingByTeam(ctx context.Context, teamID int64, limit int) ([]TeamApplicationRow, error) {
	query := d.db.WithContext(ctx).Table("team_applications AS a").
		Select("a.id, a.team_id, COALESCE(t.name, '') AS team_name, COALESCE(t.status, '') AS team_status, "+
			"a.user_id, COALESCE(u.name, '') AS user_name, COALESCE(u.avatar, '') AS user_avatar, "+
			"a.reason, a.status, a.viewed_by_applicant, a.reviewer_id, a.created_at, a.reviewed_at").
		Joins("LEFT JOIN users AS u ON u.id = a.user_id AND u.deleted_at IS NULL").
		Joins("LEFT JOIN teams AS t ON t.id = a.team_id").
		Where("a.team_id = ? AND a.status = ?", teamID, model.TeamApplicationPending).
		Order("a.created_at ASC, a.id ASC")
	if limit > 0 {
		query = query.Limit(limit)
	}
	var rows []TeamApplicationRow
	if err := query.Scan(&rows).Error; err != nil {
		return nil, err
	}
	if rows == nil {
		rows = []TeamApplicationRow{}
	}
	return rows, nil
}

// ListByUser 分页返回用户提交过的申请（含结果），用于 GET /v1/user/team/applications。
func (d *TeamDal) ListByUser(ctx context.Context, userID int64, page, pageSize int64) ([]TeamApplicationRow, int64, error) {
	if page < 1 {
		page = 1
	}
	if pageSize < 1 {
		pageSize = 10
	}
	if pageSize > 50 {
		pageSize = 50
	}
	var total int64
	if err := d.db.WithContext(ctx).Model(&model.TeamApplication{}).
		Where("user_id = ?", userID).Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var rows []TeamApplicationRow
	err := d.db.WithContext(ctx).Table("team_applications AS a").
		Select("a.id, a.team_id, COALESCE(t.name, '') AS team_name, COALESCE(t.status, '') AS team_status, "+
			"a.user_id, '' AS user_name, '' AS user_avatar, a.reason, a.status, a.viewed_by_applicant, "+
			"a.reviewer_id, a.created_at, a.reviewed_at").
		Joins("LEFT JOIN teams AS t ON t.id = a.team_id").
		Where("a.user_id = ?", userID).
		Order("a.created_at DESC, a.id DESC").
		Limit(int(pageSize)).Offset(int((page - 1) * pageSize)).
		Scan(&rows).Error
	if err != nil {
		return nil, 0, err
	}
	if rows == nil {
		rows = []TeamApplicationRow{}
	}
	return rows, total, nil
}

// GetLatestApplication 返回用户对某团队最近一条申请（详情页展示「我的申请状态/可再申请」）。
func (d *TeamDal) GetLatestApplication(ctx context.Context, userID, teamID int64) (*TeamApplicationRow, error) {
	var row TeamApplicationRow
	err := d.db.WithContext(ctx).Table("team_applications AS a").
		Select("a.id, a.team_id, '' AS team_name, '' AS team_status, a.user_id, '' AS user_name, '' AS user_avatar, "+
			"a.reason, a.status, a.viewed_by_applicant, a.reviewer_id, a.created_at, a.reviewed_at").
		Where("a.user_id = ? AND a.team_id = ?", userID, teamID).
		Order("a.created_at DESC, a.id DESC").
		Limit(1).
		Scan(&row).Error
	if err != nil {
		return nil, err
	}
	if row.ID == 0 {
		return nil, nil
	}
	return &row, nil
}

// PendingTeamIDs 返回用户当前待审申请对应的团队 ID 集合（团队列表里标记 myStatus=applied）。
func (d *TeamDal) PendingTeamIDs(ctx context.Context, userID int64) (map[int64]struct{}, error) {
	result := make(map[int64]struct{})
	if userID <= 0 {
		return result, nil
	}
	var teamIDs []int64
	if err := d.db.WithContext(ctx).Model(&model.TeamApplication{}).
		Where("user_id = ? AND status = ?", userID, model.TeamApplicationPending).
		Pluck("team_id", &teamIDs).Error; err != nil {
		return nil, err
	}
	for _, id := range teamIDs {
		result[id] = struct{}{}
	}
	return result, nil
}

// CountPendingByTeam 团队待审批申请数（组长红点）。
func (d *TeamDal) CountPendingByTeam(ctx context.Context, teamID int64) (int64, error) {
	var count int64
	err := d.db.WithContext(ctx).Model(&model.TeamApplication{}).
		Where("team_id = ? AND status = ?", teamID, model.TeamApplicationPending).
		Count(&count).Error
	return count, err
}

// CountUnreadResults 用户已处理但未读的申请结果数（学生端团队红点）。
func (d *TeamDal) CountUnreadResults(ctx context.Context, userID int64) (int64, error) {
	var count int64
	err := d.db.WithContext(ctx).Model(&model.TeamApplication{}).
		Where("user_id = ? AND viewed_by_applicant = FALSE AND status IN ?", userID,
			[]string{model.TeamApplicationApproved, model.TeamApplicationRejected}).
		Count(&count).Error
	return count, err
}

// MarkResultsViewed 把本人指定的（或全部）已处理申请标记为已读；返回实际更新行数。
// 只允许清 approved/rejected 两类结果，pending/cancelled 永不进入红点。
func (d *TeamDal) MarkResultsViewed(ctx context.Context, userID int64, applicationIDs []int64) (int64, error) {
	query := d.db.WithContext(ctx).Model(&model.TeamApplication{}).
		Where("user_id = ? AND viewed_by_applicant = FALSE AND status IN ?", userID,
			[]string{model.TeamApplicationApproved, model.TeamApplicationRejected})
	if len(applicationIDs) > 0 {
		query = query.Where("id IN ?", applicationIDs)
	}
	result := query.Update("viewed_by_applicant", true)
	return result.RowsAffected, result.Error
}

// ReviewApplication 写审批结果（approved/rejected）：reviewer、reviewed_at，并把结果置为未读。
func (d *TeamDal) ReviewApplication(tx *gorm.DB, applicationID, reviewerID int64, status string) error {
	return usableTx(tx, d.db).Model(&model.TeamApplication{}).
		Where("id = ? AND status = ?", applicationID, model.TeamApplicationPending).
		Updates(map[string]any{
			"status":              status,
			"reviewer_id":         reviewerID,
			"reviewed_at":         time.Now(),
			"viewed_by_applicant": false,
		}).Error
}

// CancelApplication 把单条待审申请置为 cancelled（审批时发现申请人已入他队等）。
func (d *TeamDal) CancelApplication(tx *gorm.DB, applicationID, reviewerID int64) error {
	return usableTx(tx, d.db).Model(&model.TeamApplication{}).
		Where("id = ? AND status = ?", applicationID, model.TeamApplicationPending).
		Updates(map[string]any{
			"status":      model.TeamApplicationCancelled,
			"reviewer_id": reviewerID,
			"reviewed_at": time.Now(),
		}).Error
}

// CancelOtherPendingApplications 审批通过后取消该用户在其它团队的全部待审申请，避免同人多队。
func (d *TeamDal) CancelOtherPendingApplications(tx *gorm.DB, userID, exceptTeamID int64) (int64, error) {
	query := usableTx(tx, d.db).Model(&model.TeamApplication{}).
		Where("user_id = ? AND status = ?", userID, model.TeamApplicationPending)
	if exceptTeamID > 0 {
		query = query.Where("team_id <> ?", exceptTeamID)
	}
	result := query.Updates(map[string]any{
		"status":      model.TeamApplicationCancelled,
		"reviewed_at": time.Now(),
	})
	return result.RowsAffected, result.Error
}

// CancelPendingApplicationsOfTeam 解散团队时取消该队全部待审申请（申请人不该再等一个已解散的队）。
func (d *TeamDal) CancelPendingApplicationsOfTeam(tx *gorm.DB, teamID int64) (int64, error) {
	result := usableTx(tx, d.db).Model(&model.TeamApplication{}).
		Where("team_id = ? AND status = ?", teamID, model.TeamApplicationPending).
		Updates(map[string]any{
			"status":      model.TeamApplicationCancelled,
			"reviewed_at": time.Now(),
		})
	return result.RowsAffected, result.Error
}
