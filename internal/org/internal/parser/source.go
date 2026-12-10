// Package parser turns roster uploads into validated rows.
//
// It owns decoding only: no database, no HTTP. Business validation is
// delegated to internal/domain, so every roster layout shares one set of row
// rules (08 §2.4). Two layouts exist:
//
//   - TEMPLATE (domain.RosterSourceTemplate): the platform's own template
//     (xlsx or csv).
//   - JWC (domain.RosterSourceJWC): the academic affairs office "班级名册"
//     export (xlsx only).
//
// Both map columns by header name instead of by position, so a reordered
// export cannot silently swap 姓名 and 班级 (00 §8).
package parser

import (
	"fmt"

	"jufe-algo/internal/org/internal/domain"
)

// Parser decodes one uploaded file into validated roster rows.
type Parser interface {
	Parse(kind string, fileName string, data []byte) ([]domain.RosterRow, error)
}

// For returns the parser for one declared source. The source values and their
// validation live in domain (RosterSourceTemplate / RosterSourceJWC), so the
// contract enum, the import use case and the parser cannot drift apart.
func For(source string) (Parser, error) {
	switch source {
	case domain.RosterSourceTemplate:
		return templateParser{}, nil
	case domain.RosterSourceJWC:
		return jwcParser{}, nil
	default:
		return nil, domain.InvalidArgument("名单来源必须是 TEMPLATE 或 JWC，收到 %q", source)
	}
}

// UnsupportedMediaTypeError reports an upload whose file type the chosen
// source does not accept. The HTTP boundary maps it to 415.
type UnsupportedMediaTypeError struct {
	FileName string
	// Detail overrides the default message when a source needs its own wording.
	Detail string
	// Allowed names the extensions this source accepts; empty means the
	// template's ".xlsx 或 .csv".
	Allowed string
}

// Error implements error.
func (e *UnsupportedMediaTypeError) Error() string {
	if e.Detail != "" {
		return e.Detail
	}
	allowed := e.Allowed
	if allowed == "" {
		allowed = ".xlsx 或 .csv"
	}
	return fmt.Sprintf("仅支持 %s 名单文件，收到 %q", allowed, e.FileName)
}

// checkFileSize applies the 5 MB cap before decoding (cheap rejection).
func checkFileSize(size int64) error {
	if size <= 0 {
		return domain.InvalidArgument("名单文件为空")
	}
	if size > domain.MaxRosterFileBytes {
		return domain.InvalidArgument("名单文件超过 5MB 上限（%d 字节）", size)
	}
	return nil
}
