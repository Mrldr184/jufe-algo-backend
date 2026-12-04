package service

// 名单导入（spec §5 / 决策 R3、R13、R21）：xlsx/csv 上传 → 解析校验 → 差异预览 → 管理员提交 →
// 建缺失班级、只更新本 kind 对应班级列、可选取消失者标离校、写统计与操作日志。
// roster_entries 只是批次暂存表；认领时按 kind 分别取当前学期最近已提交批次的条目（见 claim_register.go）。

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	authutil "cwxu-algo/app/common/utils/auth"
	"cwxu-algo/app/user/internal/data"
	"cwxu-algo/app/user/internal/data/model"

	kerrors "github.com/go-kratos/kratos/v2/errors"
	"github.com/go-kratos/kratos/v2/log"
	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"
)

const (
	rosterDefaultPageSize = 20
	rosterMaxPageSize     = 100
)

// RosterService 名单导入服务（HTTP 接口与 cmd/roster-import CLI 共用）。
type RosterService struct {
	db  *gorm.DB
	rdb *redis.Client
}

// NewRosterService 构造名单导入服务。
func NewRosterService(d *data.Data) *RosterService {
	return &RosterService{db: d.DB, rdb: d.RDB}
}

// RosterDiffRow 差异预览的一行。
type RosterDiffRow struct {
	RowNo        int    `json:"rowNo"`
	StudentID7   string `json:"studentId7"`
	StudentID10  string `json:"studentId10"`
	Name         string `json:"name"`
	ClassName    string `json:"className"`
	OldClassName string `json:"oldClassName,omitempty"`
}

// RosterPreviewReply 上传预览响应。
type RosterPreviewReply struct {
	Code        int64           `json:"code"`
	Message     string          `json:"message"`
	BatchID     int64           `json:"batchId"`
	Kind        string          `json:"kind"`
	Term        string          `json:"term"`
	FileName    string          `json:"fileName"`
	Total       int             `json:"total"`
	Added       int             `json:"added"`
	Updated     int             `json:"updated"`
	Removed     int             `json:"removed"`
	Duplicates  []int           `json:"duplicates"`
	AddedRows   []RosterDiffRow `json:"addedRows"`
	UpdatedRows []RosterDiffRow `json:"updatedRows"`
	RemovedRows []RosterDiffRow `json:"removedRows"`
}

// RosterCommitReply 提交响应。
type RosterCommitReply struct {
	Code     int64  `json:"code"`
	Message  string `json:"message"`
	Added    int    `json:"added"`
	Updated  int    `json:"updated"`
	Removed  int    `json:"removed"`
	MarkLeft bool   `json:"markLeft"`
}

// RosterBatchItem 导入记录行。
type RosterBatchItem struct {
	ID          int64  `json:"id"`
	Kind        string `json:"kind"`
	Term        string `json:"term"`
	FileName    string `json:"fileName"`
	UploadedBy  int64  `json:"uploadedBy"`
	TotalRows   int    `json:"totalRows"`
	AddedRows   int    `json:"addedRows"`
	UpdatedRows int    `json:"updatedRows"`
	RemovedRows int    `json:"removedRows"`
	Status      string `json:"status"`
	CreatedAt   int64  `json:"createdAt"`
	CommittedAt int64  `json:"committedAt"`
}

// RosterBatchesReply 导入记录分页响应。
type RosterBatchesReply struct {
	Code     int64             `json:"code"`
	Message  string            `json:"message"`
	Total    int64             `json:"total"`
	Page     int64             `json:"page"`
	PageSize int64             `json:"pageSize"`
	List     []RosterBatchItem `json:"list"`
}

// RosterCommitRequest POST /v1/user/admin/roster/commit 请求体。
type RosterCommitRequest struct {
	BatchID  int64 `json:"batchId"`
	MarkLeft bool  `json:"markLeft"`
}

// RosterBatchesRequest GET /v1/user/admin/roster/batches 查询参数。
type RosterBatchesRequest struct {
	Page     int64  `form:"page"`
	PageSize int64  `form:"pageSize"`
	Status   string `form:"status"`
}

// PreviewBytes 解析名单文件并落预览批次（不更新任何用户）；管理员确认后调用 Commit。
func (s *RosterService) PreviewBytes(ctx context.Context, kind, term, fileName string, content []byte, uploadedBy int64) (*RosterPreviewReply, error) {
	kind = strings.TrimSpace(kind)
	term = strings.TrimSpace(term)
	fileName = strings.TrimSpace(fileName)
	if kind != model.RosterKindAdmin && kind != model.RosterKindElective {
		return nil, kerrors.BadRequest("参数错误", "kind 只能是 admin 或 elective")
	}
	if term == "" {
		return nil, kerrors.BadRequest("参数错误", "term 不能为空（如 2026-1）")
	}
	rows, err := parseRosterFile(content, fileName, kind, term)
	if err != nil {
		return nil, kerrors.BadRequest("名单格式错误", err.Error())
	}
	if len(rows) == 0 {
		return nil, kerrors.BadRequest("名单为空", "名单里没有有效数据行")
	}
	// 选班名单允许只填姓名：按行政班名单（同 term 最近已提交批次）精确姓名匹配补全学号。
	if kind == model.RosterKindElective {
		if err := s.resolveElectiveNameOnlyRows(ctx, term, rows); err != nil {
			return nil, err
		}
	}
	duplicates := rosterDuplicateRows(rows)
	if len(duplicates) > 0 {
		return nil, kerrors.BadRequest("学号重复，整批拒绝", fmt.Sprintf("名单内学号重复：第 %s 行，请修改后重新上传", joinRowNumbers(duplicates)))
	}

	diff, err := s.computeRosterDiff(ctx, kind, term, rows)
	if err != nil {
		log.Errorf("roster: 计算差异失败 kind=%s term=%s err=%v", kind, term, err)
		return nil, kerrors.InternalServer("预览失败", "生成差异预览失败，请稍后重试")
	}

	batch := &model.RosterBatch{
		Kind:        kind,
		Term:        term,
		FileName:    fileName,
		UploadedBy:  uploadedBy,
		TotalRows:   len(rows),
		AddedRows:   len(diff.added),
		UpdatedRows: len(diff.updated),
		RemovedRows: len(diff.removed),
		Status:      model.RosterBatchStatusPreviewed,
	}
	entries := make([]model.RosterEntry, 0, len(rows))
	for _, row := range rows {
		entries = append(entries, model.RosterEntry{
			RowNo:       row.RowNo,
			StudentID7:  row.StudentID7,
			StudentID10: row.StudentID10,
			Name:        row.Name,
			College:     row.College,
			Major:       row.Major,
			ClassName:   row.ClassName,
			ClaimStatus: model.RosterClaimPending,
		})
	}
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(batch).Error; err != nil {
			return err
		}
		for i := range entries {
			entries[i].BatchID = int64(batch.ID)
		}
		if len(entries) > 0 {
			if err := tx.CreateInBatches(entries, 200).Error; err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		log.Errorf("roster: 保存预览批次失败 kind=%s term=%s err=%v", kind, term, err)
		return nil, kerrors.InternalServer("预览失败", "保存预览批次失败，请稍后重试")
	}
	return &RosterPreviewReply{
		Code:        0,
		Message:     "预览生成成功",
		BatchID:     int64(batch.ID),
		Kind:        kind,
		Term:        term,
		FileName:    fileName,
		Total:       len(rows),
		Added:       len(diff.added),
		Updated:     len(diff.updated),
		Removed:     len(diff.removed),
		Duplicates:  []int{},
		AddedRows:   diff.added,
		UpdatedRows: diff.updated,
		RemovedRows: diff.removed,
	}, nil
}

// Commit 提交预览批次：事务内建缺失班级、只更新本 kind 班级列、按 markLeft 处理消失者、写统计与日志。
func (s *RosterService) Commit(ctx context.Context, batchID int64, markLeft bool, operatorID int64, operatorRole int) (*RosterCommitReply, error) {
	if batchID <= 0 {
		return nil, kerrors.BadRequest("参数错误", "batchId 不能为空")
	}
	var batch model.RosterBatch
	if err := s.db.WithContext(ctx).Where("id = ?", batchID).First(&batch).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, kerrors.BadRequest("批次不存在", "导入批次不存在")
		}
		log.Errorf("roster commit: 查询批次失败 batchID=%d err=%v", batchID, err)
		return nil, kerrors.InternalServer("提交失败", "提交失败，请稍后重试")
	}
	if batch.Status != model.RosterBatchStatusPreviewed {
		return nil, kerrors.New(409, "批次状态不允许提交", "该批次已提交或已失败，不能重复提交")
	}
	var entries []model.RosterEntry
	if err := s.db.WithContext(ctx).Where("batch_id = ?", batchID).Order("row_no ASC").Find(&entries).Error; err != nil {
		log.Errorf("roster commit: 查询条目失败 batchID=%d err=%v", batchID, err)
		return nil, kerrors.InternalServer("提交失败", "提交失败，请稍后重试")
	}
	if len(entries) == 0 {
		return nil, kerrors.BadRequest("名单为空", "该批次没有条目，不能提交")
	}
	rows := make([]rosterRawRow, 0, len(entries))
	for _, entry := range entries {
		rows = append(rows, rosterRawRow{
			RowNo:       entry.RowNo,
			StudentID7:  entry.StudentID7,
			StudentID10: entry.StudentID10,
			Name:        entry.Name,
			College:     entry.College,
			Major:       entry.Major,
			ClassName:   entry.ClassName,
		})
	}
	diff, err := s.computeRosterDiff(ctx, batch.Kind, batch.Term, rows)
	if err != nil {
		log.Errorf("roster commit: 计算差异失败 batchID=%d err=%v", batchID, err)
		return nil, kerrors.InternalServer("提交失败", "提交失败，请稍后重试")
	}

	statusChangedUsers := make([]int64, 0)
	newTokenVersions := make(map[int64]int)
	commitErr := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// CAS：只有 previewed 批次能被提交，防并发双提交。
		cas := tx.Model(&model.RosterBatch{}).
			Where("id = ? AND status = ?", batchID, model.RosterBatchStatusPreviewed).
			Updates(map[string]any{
				"status":       model.RosterBatchStatusCommitted,
				"committed_at": time.Now(),
				"total_rows":   len(rows),
				"added_rows":   len(diff.added),
				"updated_rows": len(diff.updated),
				"removed_rows": len(diff.removed),
			})
		if cas.Error != nil {
			return cas.Error
		}
		if cas.RowsAffected == 0 {
			return errRosterBatchConflict
		}
		// 1. 建缺失班级（按本 kind 的班级名）。
		classIDs, err := ensureRosterClasses(tx, batch.Kind, batch.Term, rows)
		if err != nil {
			return err
		}
		// 2. 学号 → 已有用户 ID 映射（未认领的条目保持 pending）。
		userIDs, err := findRosterEntryOwners(tx, entries)
		if err != nil {
			return err
		}
		// 3. 回填条目认领状态（只标记已有用户的条目）。
		for i := range entries {
			userID, ok := userIDs[entries[i].StudentID10]
			if !ok || userID == 0 {
				continue
			}
			if err := tx.Model(&model.RosterEntry{}).Where("id = ?", entries[i].ID).Updates(map[string]any{
				"user_id":      userID,
				"claim_status": model.RosterClaimClaimed,
				"claimed_at":   time.Now(),
			}).Error; err != nil {
				return err
			}
		}
		// 4. 按 kind 只更新对应班级列：admin→class_id，elective→elective_class_id。
		column := "class_id"
		if batch.Kind == model.RosterKindElective {
			column = "elective_class_id"
		}
		for className, classID := range classIDs {
			if classID <= 0 {
				continue
			}
			ownedIDs := make([]int64, 0)
			for rowIndex := range rows {
				if strings.TrimSpace(rows[rowIndex].ClassName) != className {
					continue
				}
				if userID := userIDs[rows[rowIndex].StudentID10]; userID > 0 {
					ownedIDs = append(ownedIDs, userID)
				}
			}
			if len(ownedIDs) == 0 {
				continue
			}
			if err := tx.Model(&model.User{}).Where("id IN ?", ownedIDs).Update(column, classID).Error; err != nil {
				return err
			}
		}
		// 5. 消失者处理：admin 可选取标离校；elective 只清选班班外键。
		if err := applyRosterRemovals(tx, batch.Kind, markLeft, diff.removed, &statusChangedUsers); err != nil {
			return err
		}
		// 6. status=left 的用户强制重登：读回最新 token_version，事务提交后写 Redis 吊销标记。
		if len(statusChangedUsers) > 0 {
			var rowsTV []model.User
			if err := tx.Select("id", "token_version").Where("id IN ?", statusChangedUsers).Find(&rowsTV).Error; err != nil {
				return err
			}
			for _, u := range rowsTV {
				newTokenVersions[int64(u.ID)] = u.TokenVersion
			}
		}
		// 7. 操作日志（roster_entries 为批次暂存表，日志只记统计与批次）。
		return tx.Create(&model.OperationLog{
			Service:      model.OperationLogServiceUser,
			OperatorID:   operatorID,
			OperatorRole: operatorRole,
			Action:       "roster.commit",
			TargetType:   "roster_batch",
			TargetID:     batchID,
			Detail:       fmt.Sprintf("{\"kind\":%q,\"term\":%q,\"total\":%d,\"added\":%d,\"updated\":%d,\"removed\":%d,\"markLeft\":%t}", batch.Kind, batch.Term, len(rows), len(diff.added), len(diff.updated), len(diff.removed), markLeft),
		}).Error
	})
	if commitErr != nil {
		if errors.Is(commitErr, errRosterBatchConflict) {
			return nil, kerrors.New(409, "批次状态不允许提交", "该批次已被提交，请刷新后重试")
		}
		log.Errorf("roster commit: 提交失败 batchID=%d err=%v", batchID, commitErr)
		return nil, kerrors.InternalServer("提交失败", "提交失败，请稍后重试")
	}
	// 事务提交后 best-effort 吊销离校用户会话（DB 是事实源，Redis 失败只记日志）。
	for userID, tv := range newTokenVersions {
		if err := revokeUserSessions(ctx, s.rdb, userID, tv); err != nil {
			log.Errorf("roster commit: 吊销离校用户会话失败 userID=%d err=%v", userID, err)
		}
	}
	return &RosterCommitReply{
		Code:     0,
		Message:  "导入成功",
		Added:    len(diff.added),
		Updated:  len(diff.updated),
		Removed:  len(diff.removed),
		MarkLeft: markLeft,
	}, nil
}

// Batches 导入记录分页；status 可选按 previewed/committed/failed 过滤（后台「失败导入批次数」用）。
func (s *RosterService) Batches(ctx context.Context, page, pageSize int64, status string) (*RosterBatchesReply, error) {
	status, err := normalizeRosterBatchStatus(status)
	if err != nil {
		return nil, err
	}
	if page < 1 {
		page = 1
	}
	if pageSize < 1 {
		pageSize = rosterDefaultPageSize
	}
	if pageSize > rosterMaxPageSize {
		pageSize = rosterMaxPageSize
	}
	query := s.db.WithContext(ctx).Model(&model.RosterBatch{})
	if status != "" {
		query = query.Where("status = ?", status)
	}
	var total int64
	if err := query.Count(&total).Error; err != nil {
		log.Errorf("roster batches: 统计失败: %v", err)
		return nil, kerrors.InternalServer("查询失败", "查询导入记录失败，请稍后重试")
	}
	var batches []model.RosterBatch
	if err := query.Order("id DESC").Offset(int((page - 1) * pageSize)).Limit(int(pageSize)).Find(&batches).Error; err != nil {
		log.Errorf("roster batches: 查询失败: %v", err)
		return nil, kerrors.InternalServer("查询失败", "查询导入记录失败，请稍后重试")
	}
	list := make([]RosterBatchItem, 0, len(batches))
	for i := range batches {
		b := &batches[i]
		item := RosterBatchItem{
			ID:          int64(b.ID),
			Kind:        b.Kind,
			Term:        b.Term,
			FileName:    b.FileName,
			UploadedBy:  b.UploadedBy,
			TotalRows:   b.TotalRows,
			AddedRows:   b.AddedRows,
			UpdatedRows: b.UpdatedRows,
			RemovedRows: b.RemovedRows,
			Status:      b.Status,
			CreatedAt:   b.CreatedAt.Unix(),
		}
		if b.CommittedAt != nil {
			item.CommittedAt = b.CommittedAt.Unix()
		}
		list = append(list, item)
	}
	return &RosterBatchesReply{
		Code:     0,
		Message:  "获取导入记录成功",
		Total:    total,
		Page:     page,
		PageSize: pageSize,
		List:     list,
	}, nil
}

// normalizeRosterBatchStatus 归一化导入批次状态过滤：空=不过滤；其余只认三种合法状态。
func normalizeRosterBatchStatus(raw string) (string, error) {
	status := strings.ToLower(strings.TrimSpace(raw))
	switch status {
	case "":
		return "", nil
	case model.RosterBatchStatusPreviewed, model.RosterBatchStatusCommitted, model.RosterBatchStatusFailed:
		return status, nil
	default:
		return "", kerrors.BadRequest("参数错误", "status 只能是 previewed/committed/failed")
	}
}

// Template 返回名单模板（CSV，带 BOM，Excel 打开不乱码）。
func (s *RosterService) Template(kind string) (fileName, contentType string, body []byte, err error) {
	kind = strings.TrimSpace(kind)
	var header, sample string
	switch kind {
	case model.RosterKindAdmin, "":
		fileName = "roster-admin-template.csv"
		header = "学号,姓名,学院,专业,行政班级,学期"
		sample = "0256853,张三,计算机学院,软件工程,软件工程231班,2026-1"
	case model.RosterKindElective:
		fileName = "roster-elective-template.csv"
		header = "学号,姓名,选班班名称,学期"
		sample = "0256853,张三,算法竞赛1班,2026-1"
	default:
		return "", "", nil, kerrors.BadRequest("参数错误", "kind 只能是 admin 或 elective")
	}
	var buf bytes.Buffer
	buf.WriteString("\xEF\xBB\xBF")
	buf.WriteString(header)
	buf.WriteString("\n")
	buf.WriteString(sample)
	buf.WriteString("\n")
	return fileName, "text/csv; charset=utf-8", buf.Bytes(), nil
}

var errRosterBatchConflict = errors.New("roster batch already committed")

// revokeUserSessions 包装 auth.RevokeUserSessions，rdb 为 nil 时跳过（CLI 导入不需要 Redis）。
func revokeUserSessions(ctx context.Context, rdb *redis.Client, userID int64, tokenVersion int) error {
	if rdb == nil {
		return nil
	}
	return authutil.RevokeUserSessions(ctx, rdb, userID, tokenVersion)
}

// ensureRosterClasses 为名单中出现过的班级名建立 classes 记录（缺则建，已有则补齐空学院/专业）。
func ensureRosterClasses(tx *gorm.DB, kind, term string, rows []rosterRawRow) (map[string]int64, error) {
	type classInfo struct {
		college, major string
	}
	infos := make(map[string]classInfo)
	order := make([]string, 0)
	for _, row := range rows {
		name := strings.TrimSpace(row.ClassName)
		if name == "" {
			continue
		}
		if _, ok := infos[name]; !ok {
			order = append(order, name)
		}
		info := infos[name]
		if info.college == "" {
			info.college = strings.TrimSpace(row.College)
		}
		if info.major == "" {
			info.major = strings.TrimSpace(row.Major)
		}
		infos[name] = info
	}
	result := make(map[string]int64, len(order))
	for _, name := range order {
		var cls model.Class
		err := tx.Where("type = ? AND term = ? AND name = ?", kind, term, name).First(&cls).Error
		switch {
		case err == nil:
			updates := map[string]any{}
			if cls.College == "" && infos[name].college != "" {
				updates["college"] = infos[name].college
			}
			if cls.Major == "" && infos[name].major != "" {
				updates["major"] = infos[name].major
			}
			if len(updates) > 0 {
				if err := tx.Model(&model.Class{}).Where("id = ?", cls.ID).Updates(updates).Error; err != nil {
					return nil, err
				}
			}
			result[name] = int64(cls.ID)
		case errors.Is(err, gorm.ErrRecordNotFound):
			created := model.Class{
				Type:    kind,
				Term:    term,
				Name:    name,
				College: infos[name].college,
				Major:   infos[name].major,
				Status:  model.ClassStatusActive,
			}
			if err := tx.Create(&created).Error; err != nil {
				return nil, err
			}
			result[name] = int64(created.ID)
		default:
			return nil, err
		}
	}
	return result, nil
}

// findRosterEntryOwners 返回 学号10 → 已有用户ID（只查未删除用户）。
func findRosterEntryOwners(tx *gorm.DB, entries []model.RosterEntry) (map[string]int64, error) {
	ids10 := make([]string, 0, len(entries))
	ids7 := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.StudentID10 != "" {
			ids10 = append(ids10, entry.StudentID10)
		}
		if entry.StudentID7 != "" {
			ids7 = append(ids7, entry.StudentID7)
		}
	}
	result := make(map[string]int64, len(ids10))
	if len(ids10) == 0 && len(ids7) == 0 {
		return result, nil
	}
	var users []model.User
	if err := tx.Select("id", "student_id_7", "student_id_10").
		Where("student_id_10 IN ? OR student_id_7 IN ?", ids10, ids7).Find(&users).Error; err != nil {
		return nil, err
	}
	for i := range users {
		if id := users[i].StudentID10OrEmpty(); id != "" {
			result[id] = int64(users[i].ID)
		}
		if id := users[i].StudentID7OrEmpty(); id != "" {
			result[id] = int64(users[i].ID)
		}
	}
	return result, nil
}

// applyRosterRemovals 处理名单消失者：admin 且 markLeft=true 时置 status=left；
// elective 消失只清 elective_class_id（spec §5.4 第 3 条）。
func applyRosterRemovals(tx *gorm.DB, kind string, markLeft bool, removed []RosterDiffRow, statusChangedUsers *[]int64) error {
	if len(removed) == 0 {
		return nil
	}
	ids10 := make([]string, 0, len(removed))
	for _, row := range removed {
		if row.StudentID10 != "" {
			ids10 = append(ids10, row.StudentID10)
		}
	}
	if len(ids10) == 0 {
		return nil
	}
	var users []model.User
	if err := tx.Select("id", "student_id_10").Where("student_id_10 IN ?", ids10).Find(&users).Error; err != nil {
		return err
	}
	if kind == model.RosterKindElective {
		// 选班名单消失：只清选班班外键，不动账号状态。
		return tx.Model(&model.User{}).Where("student_id_10 IN ?", ids10).Update("elective_class_id", nil).Error
	}
	// 行政班名单消失：默认只把上一批条目置 absent；管理员显式勾选 markLeft 才标离校。
	newStatus := model.RosterClaimAbsent
	if markLeft {
		newStatus = model.RosterClaimLeft
	}
	if err := tx.Model(&model.RosterEntry{}).
		Where("student_id_10 IN ? AND claim_status IN ?", ids10, []string{model.RosterClaimPending, model.RosterClaimClaimed}).
		Update("claim_status", newStatus).Error; err != nil {
		return err
	}
	if !markLeft {
		return nil
	}
	if len(users) == 0 {
		return nil
	}
	userIDs := make([]int64, 0, len(users))
	for i := range users {
		userIDs = append(userIDs, int64(users[i].ID))
	}
	if err := tx.Model(&model.User{}).Where("id IN ?", userIDs).
		Updates(map[string]any{"status": UserStatusLeft, "token_version": gorm.Expr("token_version + 1")}).Error; err != nil {
		return err
	}
	*statusChangedUsers = append(*statusChangedUsers, userIDs...)
	return nil
}

// resolveElectiveNameOnlyRows 选班名单只填姓名的行：按行政班名单（同 term 最近已提交批次）
// 精确姓名唯一匹配补全学号；找不到/重名 → 整批拒绝（异常行不静默跳过）。
func (s *RosterService) resolveElectiveNameOnlyRows(ctx context.Context, term string, rows []rosterRawRow) error {
	needResolve := false
	for i := range rows {
		if rows[i].StudentID10 == "" {
			needResolve = true
			break
		}
	}
	if !needResolve {
		return nil
	}
	var batch model.RosterBatch
	err := s.db.WithContext(ctx).
		Where("kind = ? AND term = ? AND status = ?", model.RosterKindAdmin, term, model.RosterBatchStatusCommitted).
		Order("committed_at DESC NULLS LAST, id DESC").First(&batch).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return kerrors.BadRequest("选班名单无法匹配", "选班名单存在只填姓名的行，但尚未导入行政班名单，请先导入行政班名单")
		}
		log.Errorf("roster: 查询行政班批次失败: %v", err)
		return kerrors.InternalServer("预览失败", "生成差异预览失败，请稍后重试")
	}
	var adminEntries []model.RosterEntry
	if err := s.db.WithContext(ctx).Where("batch_id = ?", batch.ID).Find(&adminEntries).Error; err != nil {
		log.Errorf("roster: 查询行政班条目失败: %v", err)
		return kerrors.InternalServer("预览失败", "生成差异预览失败，请稍后重试")
	}
	byName := make(map[string][]model.RosterEntry, len(adminEntries))
	for _, entry := range adminEntries {
		key := strings.TrimSpace(entry.Name)
		byName[key] = append(byName[key], entry)
	}
	for i := range rows {
		if rows[i].StudentID10 != "" {
			continue
		}
		matches := byName[strings.TrimSpace(rows[i].Name)]
		if len(matches) == 0 {
			return kerrors.BadRequest("选班名单无法匹配", fmt.Sprintf("第 %d 行：姓名在行政班名单中找不到，请补填学号", rows[i].RowNo))
		}
		if len(matches) > 1 {
			return kerrors.BadRequest("选班名单无法匹配", fmt.Sprintf("第 %d 行：姓名在行政班名单中重名，请补填学号", rows[i].RowNo))
		}
		rows[i].StudentID7 = matches[0].StudentID7
		rows[i].StudentID10 = matches[0].StudentID10
	}
	return nil
}

// rosterDuplicateRows 返回文件内重复学号的物理行号（升序去重）。
func rosterDuplicateRows(rows []rosterRawRow) []int {
	seen := make(map[string]int, len(rows))
	dupSet := make(map[int]struct{})
	for _, row := range rows {
		if row.StudentID10 == "" {
			continue
		}
		if first, ok := seen[row.StudentID10]; ok {
			dupSet[first] = struct{}{}
			dupSet[row.RowNo] = struct{}{}
			continue
		}
		seen[row.StudentID10] = row.RowNo
	}
	result := make([]int, 0, len(dupSet))
	for rowNo := range dupSet {
		result = append(result, rowNo)
	}
	sort.Ints(result)
	return result
}

func joinRowNumbers(rowNumbers []int) string {
	parts := make([]string, 0, len(rowNumbers))
	for _, n := range rowNumbers {
		parts = append(parts, fmt.Sprintf("%d", n))
	}
	return strings.Join(parts, "、")
}
