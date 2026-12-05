package service

// 名单导入（v1）：xlsx/csv 上传 → 解析归一 → 逐人对比（该学生自己最近一条 committed 记录）→ 管理员提交 →
// 建缺失班级、更新 users 单列班级外键、重算并落 diff_json、写 operation_logs。
// v1 没有学期、没有「移除」概念：名单不需要全量，文件里没出现的学生保持原状（不推断离校）。
// roster_entries 是批次行快照；当前名单 = 该学生最近一条 committed 记录（认领注册同口径）。

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"jufe-algo/app/user/internal/data"
	"jufe-algo/app/user/internal/data/model"

	kerrors "github.com/go-kratos/kratos/v2/errors"
	"github.com/go-kratos/kratos/v2/log"
	"gorm.io/gorm"
)

const (
	rosterDefaultPageSize = 20
	rosterMaxPageSize     = 100
	// rosterTemplateVersion / rosterParserVersion 写入 roster_batches，便于后续模板/解析器升级追溯。
	rosterTemplateVersion = "v1"
	rosterParserVersion   = "v1"
)

// RosterService 名单导入服务（HTTP 接口与 cmd/roster-import CLI 共用）。
type RosterService struct {
	db *gorm.DB
}

// NewRosterService 构造名单导入服务。
func NewRosterService(d *data.Data) *RosterService {
	return &RosterService{db: d.DB}
}

// RosterDiffRow 差异行（新增/变更）。
// studentId7 由单列 student_id 的 DB 生成列派生，只读；studentId10 是 v1 单列原始值（兼容字段）。
type RosterDiffRow struct {
	RowNo        int    `json:"rowNo"`
	StudentID7   string `json:"studentId7"`
	StudentID10  string `json:"studentId10"`
	Name         string `json:"name"`
	College      string `json:"college,omitempty"`
	Major        string `json:"major,omitempty"`
	ClassName    string `json:"className"`
	OldName      string `json:"oldName,omitempty"`
	OldCollege   string `json:"oldCollege,omitempty"`
	OldMajor     string `json:"oldMajor,omitempty"`
	OldClassName string `json:"oldClassName,omitempty"`
}

// RosterPreviewReply 上传预览响应（v1：无学期/移除字段，未变只给计数）。
type RosterPreviewReply struct {
	Code        int64           `json:"code"`
	Message     string          `json:"message"`
	BatchID     int64           `json:"batchId"`
	Kind        string          `json:"kind"`
	FileName    string          `json:"fileName"`
	Total       int             `json:"total"`
	Added       int             `json:"added"`
	Updated     int             `json:"updated"`
	Unchanged   int             `json:"unchanged"`
	Duplicates  []int           `json:"duplicates"`
	AddedRows   []RosterDiffRow `json:"addedRows"`
	UpdatedRows []RosterDiffRow `json:"updatedRows"`
}

// RosterCommitReply 提交响应（unchanged 不落库，由 total-added-updated 推导）。
type RosterCommitReply struct {
	Code      int64  `json:"code"`
	Message   string `json:"message"`
	Added     int    `json:"added"`
	Updated   int    `json:"updated"`
	Unchanged int    `json:"unchanged"`
}

// RosterBatchItem 导入记录行（v1：无学期/移除计数列）。
type RosterBatchItem struct {
	ID          int64  `json:"id"`
	Kind        string `json:"kind"`
	FileName    string `json:"fileName"`
	UploadedBy  int64  `json:"uploadedBy"`
	TotalRows   int    `json:"totalRows"`
	AddedRows   int    `json:"addedRows"`
	UpdatedRows int    `json:"updatedRows"`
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

// RosterCommitRequest POST /v1/user/admin/roster/commit 请求体（v1 无离校标记）。
type RosterCommitRequest struct {
	BatchID int64 `json:"batchId"`
}

// RosterBatchesRequest GET /v1/user/admin/roster/batches 查询参数。
// kind/status 都是可选的 AND 过滤条件；total 是过滤后的总数。
type RosterBatchesRequest struct {
	Page     int64  `json:"page" form:"page"`
	PageSize int64  `json:"pageSize" form:"pageSize"`
	Status   string `json:"status" form:"status"`
	Kind     string `json:"kind" form:"kind"`
}

// RosterBatchDetailRequest GET /v1/user/admin/roster/batch?batchId= 查询参数。
type RosterBatchDetailRequest struct {
	BatchID int64 `json:"batchId" form:"batchId"`
}

// RosterBatchMeta 批次详情元信息（字段见 10 §3.4；无学期/移除字段）。
type RosterBatchMeta struct {
	ID              int64  `json:"id"`
	Kind            string `json:"kind"`
	FileName        string `json:"fileName"`
	FileSha256      string `json:"fileSha256"`
	TemplateVersion string `json:"templateVersion"`
	ParserVersion   string `json:"parserVersion"`
	Status          string `json:"status"`
	Total           int    `json:"total"`
	Added           int    `json:"added"`
	Updated         int    `json:"updated"`
	Unchanged       int    `json:"unchanged"`
	CreatedAt       int64  `json:"createdAt"`
	CommittedAt     int64  `json:"committedAt"`
}

// RosterBatchDetailData 批次详情 data：batch 元信息 + diff（无 diff_json 时为 null）。
type RosterBatchDetailData struct {
	Batch RosterBatchMeta `json:"batch"`
	Diff  *rosterDiffJSON `json:"diff"`
}

// RosterBatchDetailReply GET /v1/user/admin/roster/batch 响应（{code,message,data} 契约）。
type RosterBatchDetailReply struct {
	Code    int64                  `json:"code"`
	Message string                 `json:"message"`
	Data    *RosterBatchDetailData `json:"data"`
}

// PreviewBytes 解析名单文件、逐人对比并落预览批次（不更新任何用户）；管理员确认后调用 Commit。
func (s *RosterService) PreviewBytes(ctx context.Context, kind, fileName string, content []byte, uploadedBy int64) (*RosterPreviewReply, error) {
	kind = strings.TrimSpace(kind)
	fileName = strings.TrimSpace(fileName)
	if fileName == "" {
		fileName = "roster"
	}
	if kind != model.RosterKindAdmin && kind != model.RosterKindElective {
		return nil, kerrors.BadRequest("参数错误", "kind 只能是 admin 或 elective")
	}
	rows, err := parseRosterFile(content, fileName, kind)
	if err != nil {
		return nil, kerrors.BadRequest("名单格式错误", err.Error())
	}
	if len(rows) == 0 {
		return nil, kerrors.BadRequest("名单为空", "名单里没有有效数据行")
	}
	// 选班名单允许只填姓名：在「最近 committed 的行政班条目」里按姓名精确匹配且唯一命中才补学号。
	if kind == model.RosterKindElective {
		if err := s.resolveElectiveNameOnlyRows(ctx, fileName, rows); err != nil {
			return nil, err
		}
	}
	duplicates := rosterDuplicateRows(rows)
	if len(duplicates) > 0 {
		return nil, kerrors.BadRequest("学号重复，整批拒绝", fmt.Sprintf("文件 %s 内学号重复：第 %s 行，请修改后重新上传", fileName, joinRowNumbers(duplicates)))
	}
	// 归一后仍缺学号（仅选班名单可能出现）不允许落库（roster_entries.student_id NOT NULL）。
	for i := range rows {
		if strings.TrimSpace(rows[i].StudentID) == "" {
			return nil, kerrors.BadRequest("名单格式错误", fmt.Sprintf("文件 %s 第 %d 行：学号不能为空（选班名单请补填学号）", fileName, rows[i].RowNo))
		}
	}

	diff, err := s.computeRosterDiff(ctx, kind, rows)
	if err != nil {
		log.Errorf("roster: 计算差异失败 kind=%s err=%v", kind, err)
		return nil, kerrors.InternalServer("预览失败", "生成差异预览失败，请稍后重试")
	}
	diffJSON, err := diff.toJSON()
	if err != nil {
		log.Errorf("roster: 序列化 diff 失败 kind=%s err=%v", kind, err)
		return nil, kerrors.InternalServer("预览失败", "生成差异预览失败，请稍后重试")
	}

	sha := sha256.Sum256(content)
	batch := &model.RosterBatch{
		Kind:            kind,
		FileName:        fileName,
		FileSizeBytes:   int64(len(content)),
		FileSha256:      hex.EncodeToString(sha[:]),
		TemplateVersion: rosterTemplateVersion,
		ParserVersion:   rosterParserVersion,
		UploadedBy:      uploadedBy,
		TotalRows:       len(rows),
		AddedRows:       len(diff.added),
		UpdatedRows:     len(diff.updated),
		Status:          model.RosterBatchStatusPreviewed,
		DiffJSON:        diffJSON,
	}
	entries := make([]model.RosterEntry, 0, len(rows))
	for _, row := range rows {
		entries = append(entries, model.RosterEntry{
			Kind:        kind,
			RowNo:       row.RowNo,
			StudentID:   row.StudentID, // v1 单学号列（10 位）；student_id_7 由 DB 生成列派生
			Name:        row.Name,
			College:     row.College,
			Major:       row.Major,
			ClassName:   row.ClassName,
			ClaimStatus: model.RosterClaimPending,
			SourceRow:   row.SourceRow,
			Errors:      json.RawMessage("[]"),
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
		if isDuplicateRosterBatchError(err) {
			return nil, kerrors.New(409, "名单文件重复", "该文件已上传过（同类型 + 文件内容相同），请刷新导入记录后使用原批次")
		}
		log.Errorf("roster: 保存预览批次失败 kind=%s err=%v", kind, err)
		return nil, kerrors.InternalServer("预览失败", "保存预览批次失败，请稍后重试")
	}
	return &RosterPreviewReply{
		Code:        0,
		Message:     "预览生成成功",
		BatchID:     int64(batch.ID),
		Kind:        kind,
		FileName:    fileName,
		Total:       len(rows),
		Added:       len(diff.added),
		Updated:     len(diff.updated),
		Unchanged:   diff.unchanged,
		Duplicates:  []int{},
		AddedRows:   diff.added,
		UpdatedRows: diff.updated,
	}, nil
}

// Commit 提交预览批次：单事务 CAS previewed→committed、建缺失班级、更新 users 班级外键、
// 重算 diff 并覆盖 diff_json、写 committed_at 与 operation_logs（detail 为合法 JSON）。
func (s *RosterService) Commit(ctx context.Context, batchID int64, operatorID int64, operatorRole int) (*RosterCommitReply, error) {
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
			RowNo:      entry.RowNo,
			StudentID:  entry.StudentID,
			StudentID7: entry.StudentID7,
			Name:       entry.Name,
			College:    entry.College,
			Major:      entry.Major,
			ClassName:  entry.ClassName,
		})
	}

	added, updated, unchanged := 0, 0, 0
	commitErr := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// 1. CAS：只有 previewed 批次能被提交，防并发双提交。
		cas := tx.Model(&model.RosterBatch{}).
			Where("id = ? AND status = ?", batchID, model.RosterBatchStatusPreviewed).
			Updates(map[string]any{
				"status":       model.RosterBatchStatusCommitted,
				"committed_at": time.Now(),
			})
		if cas.Error != nil {
			return cas.Error
		}
		if cas.RowsAffected == 0 {
			return errRosterBatchConflict
		}
		// 2. 事务内重算 diff（基准=每个学生最近一条 committed 记录；本批条目尚未写 committed_at）。
		diff, err := computeRosterDiffWithDB(ctx, tx, batch.Kind, rows)
		if err != nil {
			return err
		}
		added, updated, unchanged = len(diff.added), len(diff.updated), diff.unchanged
		diffJSON, err := diff.toJSON()
		if err != nil {
			return err
		}
		// 3. 建缺失班级（v1 无学期维度：type + LOWER(name)，同名归档班恢复为 active）。
		classIDs, err := ensureRosterClasses(tx, batch.Kind, rows)
		if err != nil {
			return err
		}
		// 4. 学号 → 已有用户 ID 映射（未认领的条目保持 pending）。
		userIDs, err := findRosterEntryOwners(tx, entries)
		if err != nil {
			return err
		}
		// 5. 回填条目 user_id/claim_status（只标记已有用户的条目；v1 无认领时间列）。
		for i := range entries {
			userID, ok := userIDs[entries[i].StudentID]
			if !ok || userID == 0 {
				continue
			}
			if err := tx.Model(&model.RosterEntry{}).Where("id = ?", entries[i].ID).Updates(map[string]any{
				"user_id":      userID,
				"claim_status": model.RosterClaimClaimed,
			}).Error; err != nil {
				return err
			}
		}
		// 6. 按 kind 只更新对应班级列：admin→class_id，elective→elective_class_id。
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
				if userID := userIDs[rows[rowIndex].StudentID]; userID > 0 {
					ownedIDs = append(ownedIDs, userID)
				}
			}
			if len(ownedIDs) == 0 {
				continue
			}
			if err := tx.Model(&model.User{}).Where("id IN ? AND deleted_at IS NULL", ownedIDs).Update(column, classID).Error; err != nil {
				return err
			}
		}
		// 7. 本批条目 committed_at 由提交时刻写入（成为该学生「最近一条 committed 记录」基准）。
		if err := tx.Model(&model.RosterEntry{}).Where("batch_id = ?", batchID).
			Update("committed_at", time.Now()).Error; err != nil {
			return err
		}
		// 8. 批次的计数与 diff_json 按事务内重算结果覆盖（unchanged 不落列，由 total-added-updated 推导）。
		if err := tx.Model(&model.RosterBatch{}).Where("id = ?", batchID).Updates(map[string]any{
			"total_rows":   len(rows),
			"added_rows":   added,
			"updated_rows": updated,
			"diff_json":    diffJSON,
		}).Error; err != nil {
			return err
		}
		// 9. 操作日志（detail 必须是合法 JSON；v1 无学期/移除/离校标记字段）。
		detail, err := json.Marshal(map[string]any{
			"kind":      batch.Kind,
			"total":     len(rows),
			"added":     added,
			"updated":   updated,
			"unchanged": unchanged,
		})
		if err != nil {
			return err
		}
		return tx.Create(&model.OperationLog{
			Service:      model.OperationLogServiceUser,
			OperatorID:   operatorID,
			OperatorRole: operatorRole,
			Action:       "roster.commit",
			TargetType:   "roster_batch",
			TargetID:     batchID,
			Detail:       string(detail),
		}).Error
	})
	if commitErr != nil {
		if errors.Is(commitErr, errRosterBatchConflict) {
			return nil, kerrors.New(409, "批次状态不允许提交", "该批次已被提交，请刷新后重试")
		}
		log.Errorf("roster commit: 提交失败 batchID=%d err=%v", batchID, commitErr)
		return nil, kerrors.InternalServer("提交失败", "提交失败，请稍后重试")
	}
	return &RosterCommitReply{
		Code:      0,
		Message:   "导入成功",
		Added:     added,
		Updated:   updated,
		Unchanged: unchanged,
	}, nil
}

// Batches 导入记录分页；status 可选按 previewed/committed/failed 过滤（后台「失败导入批次数」用），
// kind 可选按 admin/elective 过滤；两者同时传时取交集，total 为过滤后的总数。
func (s *RosterService) Batches(ctx context.Context, page, pageSize int64, status, kind string) (*RosterBatchesReply, error) {
	status, err := normalizeRosterBatchStatus(status)
	if err != nil {
		return nil, err
	}
	kind, err = normalizeRosterKind(kind)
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
	if kind != "" {
		query = query.Where("kind = ?", kind)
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
			FileName:    b.FileName,
			UploadedBy:  b.UploadedBy,
			TotalRows:   b.TotalRows,
			AddedRows:   b.AddedRows,
			UpdatedRows: b.UpdatedRows,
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

// BatchDetail 按 batchId 回读批次详情（管理员；前端路由化向导刷新/后退后重建预览页）。
// 400：batchId 缺失/非法；404：批次不存在；diff:null 表示该批次没有 diff_json，需重新上传预览。
func (s *RosterService) BatchDetail(ctx context.Context, batchID int64) (*RosterBatchDetailReply, error) {
	if batchID <= 0 {
		return nil, kerrors.BadRequest("参数错误", "batchId 不能为空")
	}
	var batch model.RosterBatch
	if err := s.db.WithContext(ctx).Where("id = ?", batchID).First(&batch).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, kerrors.NotFound("批次不存在", "导入批次不存在")
		}
		log.Errorf("roster batch detail: 查询批次失败 batchID=%d err=%v", batchID, err)
		return nil, kerrors.InternalServer("查询失败", "查询批次详情失败，请稍后重试")
	}
	diff, err := parseRosterDiffJSON(batch.DiffJSON)
	if err != nil {
		log.Errorf("roster batch detail: 解析 diff_json 失败 batchID=%d err=%v", batchID, err)
		diff = nil
	}
	unchanged := batch.TotalRows - batch.AddedRows - batch.UpdatedRows
	if unchanged < 0 {
		unchanged = 0
	}
	meta := RosterBatchMeta{
		ID:              int64(batch.ID),
		Kind:            batch.Kind,
		FileName:        batch.FileName,
		FileSha256:      strings.TrimSpace(batch.FileSha256),
		TemplateVersion: batch.TemplateVersion,
		ParserVersion:   batch.ParserVersion,
		Status:          batch.Status,
		Total:           batch.TotalRows,
		Added:           batch.AddedRows,
		Updated:         batch.UpdatedRows,
		Unchanged:       unchanged,
		CreatedAt:       batch.CreatedAt.Unix(),
	}
	if batch.CommittedAt != nil {
		meta.CommittedAt = batch.CommittedAt.Unix()
	}
	return &RosterBatchDetailReply{
		Code:    0,
		Message: "获取批次详情成功",
		Data: &RosterBatchDetailData{
			Batch: meta,
			Diff:  diff,
		},
	}, nil
}

// Template 返回名单模板（CSV，带 BOM，Excel 打开不乱码；v1 无学期列）。
func (s *RosterService) Template(kind string) (fileName, contentType string, body []byte, err error) {
	kind = strings.TrimSpace(kind)
	var header, sample string
	switch kind {
	case model.RosterKindAdmin, "":
		fileName = "roster-admin-template.csv"
		header = "学号,姓名,学院,专业,行政班级"
		sample = "0256853,张三,计算机学院,软件工程,软件工程231班"
	case model.RosterKindElective:
		fileName = "roster-elective-template.csv"
		header = "学号,姓名,选班班名称"
		sample = "0256853,张三,算法竞赛1班"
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

// normalizeRosterKind 归一化导入批次类型过滤：只做 trim + lower，空=不过滤；
// 白名单严格 admin/elective（不接受复数/缩写等别名），非法值返回 400。
func normalizeRosterKind(raw string) (string, error) {
	kind := strings.ToLower(strings.TrimSpace(raw))
	switch kind {
	case "":
		return "", nil
	case model.RosterKindAdmin, model.RosterKindElective:
		return kind, nil
	default:
		return "", kerrors.BadRequest("参数错误", "kind 只能是 admin 或 elective")
	}
}

// isDuplicateRosterBatchError 判断是否命中 roster_batches 的 (kind,file_sha256) 活跃唯一索引。
func isDuplicateRosterBatchError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "23505") || strings.Contains(msg, "duplicate key") || strings.Contains(msg, "unique constraint")
}

// ensureRosterClasses 为名单中出现过的班级名建立/恢复 classes 记录（v1 无学期维度）：
// 先找 active（type + LOWER(name)），找不到时同名归档班恢复为 active；都没有则新建。
// 已有班级缺学院/专业时用名单值补齐（不覆盖已有非空值）。
func ensureRosterClasses(tx *gorm.DB, kind string, rows []rosterRawRow) (map[string]int64, error) {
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
		err := tx.Where("type = ? AND LOWER(name) = LOWER(?)", kind, name).
			Order("(status = 'active') DESC, id DESC").
			First(&cls).Error
		switch {
		case err == nil:
			updates := map[string]any{}
			if cls.College == "" && infos[name].college != "" {
				updates["college"] = infos[name].college
			}
			if cls.Major == "" && infos[name].major != "" {
				updates["major"] = infos[name].major
			}
			if cls.Status == model.ClassStatusArchived {
				updates["status"] = model.ClassStatusActive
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

// findRosterEntryOwners 返回 学号10 → 已有用户ID（只查未删除用户；v1 单列 student_id）。
func findRosterEntryOwners(tx *gorm.DB, entries []model.RosterEntry) (map[string]int64, error) {
	ids := make([]string, 0, len(entries))
	for _, entry := range entries {
		if id := strings.TrimSpace(entry.StudentID); id != "" {
			ids = append(ids, id)
		}
	}
	result := make(map[string]int64, len(ids))
	if len(ids) == 0 {
		return result, nil
	}
	var users []model.User
	if err := tx.Select("id", "student_id").
		Where("student_id IN ? AND deleted_at IS NULL", ids).Find(&users).Error; err != nil {
		return nil, err
	}
	for i := range users {
		if id := users[i].StudentIDOrEmpty(); id != "" {
			result[id] = int64(users[i].ID)
		}
	}
	return result, nil
}

// resolveElectiveNameOnlyRows 选班名单只填姓名的行：在「最近 committed 的行政班条目」里按姓名精确匹配，
// 唯一命中才补出 10 位学号；0 命中或 >1 命中整批拒绝并给出可读原因（保留的既有能力，v1 收紧为唯一命中）。
func (s *RosterService) resolveElectiveNameOnlyRows(ctx context.Context, fileName string, rows []rosterRawRow) error {
	names := make([]string, 0)
	needResolve := false
	for i := range rows {
		if strings.TrimSpace(rows[i].StudentID) != "" {
			continue
		}
		needResolve = true
		name := strings.TrimSpace(rows[i].Name)
		if name != "" {
			names = append(names, name)
		}
	}
	if !needResolve {
		return nil
	}
	byName := make(map[string][]string)
	if len(names) > 0 {
		var adminEntries []model.RosterEntry
		if err := s.db.WithContext(ctx).
			Select("DISTINCT ON (student_id) *").
			Where("kind = ? AND committed_at IS NOT NULL AND name IN ?", model.RosterKindAdmin, names).
			Order("student_id, committed_at DESC, id DESC").
			Find(&adminEntries).Error; err != nil {
			log.Errorf("roster: 查询行政班最近 committed 条目失败: %v", err)
			return kerrors.InternalServer("预览失败", "生成差异预览失败，请稍后重试")
		}
		for _, entry := range adminEntries {
			id := strings.TrimSpace(entry.StudentID)
			if id == "" {
				continue
			}
			key := strings.TrimSpace(entry.Name)
			byName[key] = append(byName[key], id)
		}
	}
	for i := range rows {
		if strings.TrimSpace(rows[i].StudentID) != "" {
			continue
		}
		name := strings.TrimSpace(rows[i].Name)
		matches := byName[name]
		switch {
		case len(matches) == 0:
			return kerrors.BadRequest("选班名单无法匹配", fmt.Sprintf("文件 %s 第 %d 行：姓名在行政班最近 committed 名单中找不到，请补填学号", fileName, rows[i].RowNo))
		case len(matches) > 1:
			return kerrors.BadRequest("选班名单无法匹配", fmt.Sprintf("文件 %s 第 %d 行：姓名在行政班名单中命中 %d 个学号（重名），请补填学号", fileName, rows[i].RowNo, len(matches)))
		}
		studentNo, err := NormalizeStudentNo(matches[0])
		if err != nil {
			return kerrors.BadRequest("选班名单无法匹配", fmt.Sprintf("文件 %s 第 %d 行：匹配到的学号格式异常，请补填学号", fileName, rows[i].RowNo))
		}
		rows[i].StudentID = studentNo.ID10
		rows[i].StudentID7 = studentNo.ID7
	}
	return nil
}

// rosterDuplicateRows 返回文件内重复学号的物理行号（升序去重）。
func rosterDuplicateRows(rows []rosterRawRow) []int {
	seen := make(map[string]int, len(rows))
	dupSet := make(map[int]struct{})
	for _, row := range rows {
		if row.StudentID == "" {
			continue
		}
		if first, ok := seen[row.StudentID]; ok {
			dupSet[first] = struct{}{}
			dupSet[row.RowNo] = struct{}{}
			continue
		}
		seen[row.StudentID] = row.RowNo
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
