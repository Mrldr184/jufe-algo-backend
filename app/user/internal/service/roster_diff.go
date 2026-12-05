package service

// 名单差异计算（v1）：逐人对比——文件里每个学生 vs 该学生自己「最近一条 committed」的 roster_entries
// 记录（不是上一批全量）；只输出新增/变更两组行 + 未变计数；**不推断、不处理「移除」**。
// preview 与 commit 各算一次（commit 在事务内重算 diff 并覆盖 diff_json，保证落库的是最终生效差异）。

import (
	"context"
	"encoding/json"
	"strings"

	"jufe-algo/app/user/internal/data/model"

	"github.com/go-kratos/kratos/v2/log"
	"gorm.io/gorm"
)

// rosterDiff 预览差异结果：只含新增/变更行与未变计数（v1 无 removed）。
type rosterDiff struct {
	added     []RosterDiffRow
	updated   []RosterDiffRow
	unchanged int
}

// rosterDiffJSON 是 diff_json 的落库结构：未变行不落数组（只由 total-added-updated 推导）。
type rosterDiffJSON struct {
	AddedRows   []RosterDiffRow `json:"addedRows"`
	UpdatedRows []RosterDiffRow `json:"updatedRows"`
}

func (d rosterDiff) toJSON() (json.RawMessage, error) {
	payload := rosterDiffJSON{
		AddedRows:   d.added,
		UpdatedRows: d.updated,
	}
	if payload.AddedRows == nil {
		payload.AddedRows = []RosterDiffRow{}
	}
	if payload.UpdatedRows == nil {
		payload.UpdatedRows = []RosterDiffRow{}
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	return json.RawMessage(encoded), nil
}

// parseRosterDiffJSON 反序列化 diff_json；空值/null 返回 nil（接口层返回 diff:null）。
func parseRosterDiffJSON(raw json.RawMessage) (*rosterDiffJSON, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return nil, nil
	}
	var payload rosterDiffJSON
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, err
	}
	if payload.AddedRows == nil {
		payload.AddedRows = []RosterDiffRow{}
	}
	if payload.UpdatedRows == nil {
		payload.UpdatedRows = []RosterDiffRow{}
	}
	return &payload, nil
}

// computeRosterDiff 逐人对比（预览用，服务默认 DB）。
func (s *RosterService) computeRosterDiff(ctx context.Context, kind string, rows []rosterRawRow) (rosterDiff, error) {
	return computeRosterDiffWithDB(ctx, s.db, kind, rows)
}

// computeRosterDiffWithDB 逐人对比（commit 在事务内重算时传 tx，保证与提交同快照）。
// 基准 = 每个学生自己最近一条 committed 记录（kind + student_id + committed_at DESC）。
func computeRosterDiffWithDB(ctx context.Context, db *gorm.DB, kind string, rows []rosterRawRow) (rosterDiff, error) {
	result := rosterDiff{
		added:   make([]RosterDiffRow, 0),
		updated: make([]RosterDiffRow, 0),
	}
	studentIDs := make([]string, 0, len(rows))
	for _, row := range rows {
		if strings.TrimSpace(row.StudentID) != "" {
			studentIDs = append(studentIDs, row.StudentID)
		}
	}
	latest, err := latestCommittedEntriesByStudent(ctx, db, kind, studentIDs)
	if err != nil {
		return result, err
	}
	for _, row := range rows {
		prev, ok := latest[strings.TrimSpace(row.StudentID)]
		if !ok {
			result.added = append(result.added, rosterDiffRowFromRaw(row, nil))
			continue
		}
		if rosterRowChanged(prev, row) {
			result.updated = append(result.updated, rosterDiffRowFromRaw(row, &prev))
			continue
		}
		result.unchanged++
	}
	return result, nil
}

// latestCommittedEntriesByStudent 一次批量取「每个学生最近一条 committed 记录」。
// DISTINCT ON (student_id) + committed_at DESC 是 v1「当前名单」唯一口径；不按批次比较。
func latestCommittedEntriesByStudent(ctx context.Context, db *gorm.DB, kind string, studentIDs []string) (map[string]model.RosterEntry, error) {
	result := make(map[string]model.RosterEntry, len(studentIDs))
	if db == nil || len(studentIDs) == 0 {
		return result, nil
	}
	ids := make([]string, 0, len(studentIDs))
	seen := make(map[string]struct{}, len(studentIDs))
	for _, id := range studentIDs {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		return result, nil
	}
	var entries []model.RosterEntry
	if err := db.WithContext(ctx).
		Select("DISTINCT ON (student_id) *").
		Where("kind = ? AND committed_at IS NOT NULL AND student_id IN ?", kind, ids).
		Order("student_id, committed_at DESC, id DESC").
		Find(&entries).Error; err != nil {
		log.Errorf("roster diff: 查询学生最近 committed 记录失败 kind=%s err=%v", kind, err)
		return result, err
	}
	for i := range entries {
		result[strings.TrimSpace(entries[i].StudentID)] = entries[i]
	}
	return result, nil
}

// rosterDiffRowFromRaw 把文件行转为响应行；变更行附旧值（姓名/班级/学院/专业）。
func rosterDiffRowFromRaw(row rosterRawRow, prev *model.RosterEntry) RosterDiffRow {
	diffRow := RosterDiffRow{
		RowNo:       row.RowNo,
		StudentID7:  row.StudentID7,
		StudentID10: row.StudentID,
		Name:        row.Name,
		College:     row.College,
		Major:       row.Major,
		ClassName:   row.ClassName,
	}
	if prev != nil {
		diffRow.OldName = strings.TrimSpace(prev.Name)
		diffRow.OldCollege = strings.TrimSpace(prev.College)
		diffRow.OldMajor = strings.TrimSpace(prev.Major)
		diffRow.OldClassName = strings.TrimSpace(prev.ClassName)
	}
	return diffRow
}

// rosterRowChanged 姓名 / 班级 / 学院 / 专业任一变化即视为变更（与最近一条 committed 记录比较）。
func rosterRowChanged(prev model.RosterEntry, row rosterRawRow) bool {
	return strings.TrimSpace(prev.Name) != strings.TrimSpace(row.Name) ||
		strings.TrimSpace(prev.ClassName) != strings.TrimSpace(row.ClassName) ||
		strings.TrimSpace(prev.College) != strings.TrimSpace(row.College) ||
		strings.TrimSpace(prev.Major) != strings.TrimSpace(row.Major)
}
