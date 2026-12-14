package domain

import "strings"

// Import log statuses (status CHECK in 《数据长什么样》).
const (
	RosterImportStatusSucceeded = "SUCCEEDED"
	RosterImportStatusFailed    = "FAILED"
)

// ValidateRosterImportStatus normalizes an import-log status filter.
func ValidateRosterImportStatus(raw string) (string, error) {
	s := strings.ToUpper(strings.TrimSpace(raw))
	switch s {
	case RosterImportStatusSucceeded, RosterImportStatusFailed:
		return s, nil
	default:
		return "", InvalidArgument("导入状态必须是 SUCCEEDED 或 FAILED，收到 %q", raw)
	}
}
