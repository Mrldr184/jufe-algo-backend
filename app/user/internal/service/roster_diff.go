package service

// 名单差异计算：与同 (kind, term) 最近一次已提交批次比较，输出新增 / 变更 / 移除。
// 预览与提交各算一次（提交时重算，避免预览与提交之间名单被改动导致统计不一致）。

import (
	"context"
	"errors"
	"strings"

	"cwxu-algo/app/user/internal/data/model"

	"github.com/go-kratos/kratos/v2/log"
	"gorm.io/gorm"
)

// rosterDiff 预览差异结果。
type rosterDiff struct {
	added   []RosterDiffRow
	updated []RosterDiffRow
	removed []RosterDiffRow
}

// computeRosterDiff 与最近已提交批次比较（kind/term 相同）。
func (s *RosterService) computeRosterDiff(ctx context.Context, kind, term string, rows []rosterRawRow) (rosterDiff, error) {
	result := rosterDiff{
		added:   make([]RosterDiffRow, 0),
		updated: make([]RosterDiffRow, 0),
		removed: make([]RosterDiffRow, 0),
	}
	var prevBatch model.RosterBatch
	err := s.db.WithContext(ctx).
		Where("kind = ? AND term = ? AND status = ?", kind, term, model.RosterBatchStatusCommitted).
		Order("committed_at DESC NULLS LAST, id DESC").
		First(&prevBatch).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			for _, row := range rows {
				result.added = append(result.added, rosterDiffRowFromRaw(row, ""))
			}
			return result, nil
		}
		log.Errorf("roster diff: 查询上一批次失败 kind=%s term=%s err=%v", kind, term, err)
		return result, err
	}
	var prevEntries []model.RosterEntry
	if err := s.db.WithContext(ctx).Where("batch_id = ?", prevBatch.ID).Find(&prevEntries).Error; err != nil {
		log.Errorf("roster diff: 查询上一批次条目失败 batchID=%d err=%v", prevBatch.ID, err)
		return result, err
	}
	prevByStudent := make(map[string]model.RosterEntry, len(prevEntries))
	for _, entry := range prevEntries {
		if key := strings.TrimSpace(entry.StudentID10); key != "" {
			prevByStudent[key] = entry
		}
	}
	currentSet := make(map[string]struct{}, len(rows))
	for _, row := range rows {
		key := strings.TrimSpace(row.StudentID10)
		currentSet[key] = struct{}{}
		prev, ok := prevByStudent[key]
		if !ok {
			result.added = append(result.added, rosterDiffRowFromRaw(row, ""))
			continue
		}
		if rosterRowChanged(prev, row) {
			result.updated = append(result.updated, rosterDiffRowFromRaw(row, prev.ClassName))
		}
	}
	for _, prev := range prevEntries {
		key := strings.TrimSpace(prev.StudentID10)
		if key == "" {
			continue
		}
		if _, ok := currentSet[key]; ok {
			continue
		}
		result.removed = append(result.removed, RosterDiffRow{
			RowNo:        prev.RowNo,
			StudentID7:   prev.StudentID7,
			StudentID10:  prev.StudentID10,
			Name:         prev.Name,
			ClassName:    prev.ClassName,
			OldClassName: prev.ClassName,
		})
	}
	return result, nil
}

func rosterDiffRowFromRaw(row rosterRawRow, oldClassName string) RosterDiffRow {
	return RosterDiffRow{
		RowNo:        row.RowNo,
		StudentID7:   row.StudentID7,
		StudentID10:  row.StudentID10,
		Name:         row.Name,
		ClassName:    row.ClassName,
		OldClassName: oldClassName,
	}
}

// rosterRowChanged 姓名 / 班级 / 学院 / 专业任一变化即视为变更。
func rosterRowChanged(prev model.RosterEntry, row rosterRawRow) bool {
	return strings.TrimSpace(prev.Name) != strings.TrimSpace(row.Name) ||
		strings.TrimSpace(prev.ClassName) != strings.TrimSpace(row.ClassName) ||
		strings.TrimSpace(prev.College) != strings.TrimSpace(row.College) ||
		strings.TrimSpace(prev.Major) != strings.TrimSpace(row.Major)
}
