// Package domain holds the EXP export rules: the target/format/package
// vocabulary, status machine and expiry semantics, authorization predicates and
// the closed set of boundary errors. No IO, no clock reads, no package state
// (《测试怎么做》: 业务规则放纯函数).
package domain

import (
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"

	"jufe-algo/internal/ojcatalog"
	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/problem"
)

// TargetType is export.export_jobs.target_type (《数据长什么样》, 《导出》).
type TargetType string

// Target values from the database CHECK constraint.
const (
	TargetUser  TargetType = "USER"
	TargetClass TargetType = "CLASS"
	TargetTeam  TargetType = "TEAM"
	TargetTask  TargetType = "TASK"
)

// Valid reports whether t is a known target type.
func (t TargetType) Valid() bool {
	switch t {
	case TargetUser, TargetClass, TargetTeam, TargetTask:
		return true
	default:
		return false
	}
}

// PackageFormatFor derives the package format from the target type: USER is a
// single file, every other target is one file per student inside a ZIP.
func PackageFormatFor(t TargetType) PackageFormat {
	if t == TargetUser {
		return PackageSingleFile
	}
	return PackageZip
}

// Format is the inner file format (export.export_jobs.format).
type Format string

// Format values from the database CHECK constraint.
const (
	FormatCSV Format = "CSV"
	FormatTXT Format = "TXT"
)

// Valid reports whether f is a known inner format.
func (f Format) Valid() bool { return f == FormatCSV || f == FormatTXT }

// Extension is the file extension without the dot.
func (f Format) Extension() string {
	if f == FormatTXT {
		return "txt"
	}
	return "csv"
}

// ContentType is the HTTP Content-Type for the single-file response.
func (f Format) ContentType() string {
	if f == FormatTXT {
		return "text/plain; charset=utf-8"
	}
	return "text/csv; charset=utf-8"
}

// PackageFormat is export.export_jobs.package_format; derived, never client input.
type PackageFormat string

// Package format values from the database CHECK constraint.
const (
	PackageSingleFile PackageFormat = "SINGLE_FILE"
	PackageZip        PackageFormat = "ZIP"
)

// Valid reports whether p is a known package format.
func (p PackageFormat) Valid() bool {
	return p == PackageSingleFile || p == PackageZip
}

// ContentType is the HTTP Content-Type of the downloadable artifact.
func (p PackageFormat) ContentType(f Format) string {
	if p == PackageZip {
		return "application/zip"
	}
	return f.ContentType()
}

// Business limits fixed by 《导出》 (DB also pins students 0..300).
const (
	// MaxStudents is the hard cap on one export's member count.
	MaxStudents = 300
	// MaxRows is the hard cap on one export's submission rows.
	MaxRows int64 = 200000
	// FileTTL is the download window after the job reaches a terminal state.
	FileTTL = 24 * time.Hour
	// JobRetention keeps the terminal job row after the file window (《数据长什么样》).
	JobRetention = 30 * 24 * time.Hour
	// RateLimit is the per-user creation limit inside RateWindow (《导出》 #4).
	RateLimit = 10
	// RateWindow is the rolling window of the creation limit.
	RateWindow = time.Hour
	// RetryAfterSeconds is the polling hint on 202 responses.
	RetryAfterSeconds = 5
)

// Options are the filters stored in export_jobs.options (jsonb).
type Options struct {
	OnlyAC    bool       `json:"only_ac,omitempty"`
	From      *time.Time `json:"from_at,omitempty"`
	To        *time.Time `json:"to_at,omitempty"`
	Platforms []string   `json:"platforms,omitempty"`
}

// CreateInput is the validated create request (handler -> use case).
type CreateInput struct {
	TargetType TargetType
	TargetID   *uuid.UUID
	Format     Format
	Options    Options
}

// ValidateCreate checks the request's closed vocabulary and required fields.
// Syntax-level failures are 400; a missing target id is 422 per the contract.
func ValidateCreate(in CreateInput) error {
	if !in.TargetType.Valid() {
		return problem.ErrInvalid("target_type 只允许 USER、CLASS、TEAM 或 TASK。")
	}
	if !in.Format.Valid() {
		return problem.ErrInvalid("format 只允许 CSV 或 TXT。")
	}
	if in.TargetType != TargetUser && in.TargetID == nil {
		return ErrTargetIDRequired()
	}
	return ValidateOptions(in.Options)
}

// ValidateOptions checks the filter semantics shared by create and worker.
func ValidateOptions(o Options) error {
	if o.From != nil && o.To != nil && !o.From.Before(*o.To) {
		return ErrRangeInvalid()
	}
	for _, platform := range o.Platforms {
		if !ojcatalog.ValidCode(platform) {
			return problem.ErrInvalid("platforms 含有不支持的平台。")
		}
	}
	return nil
}

// NormalizeOptions validates and canonicalizes the optional filters.
//
// A nil platforms slice means "no filter" (all platforms); an explicitly empty
// array is an empty scope and fails with 422 (openapi ExportJobOptions).
func NormalizeOptions(onlyAC bool, from, to *time.Time, platforms []string) (Options, error) {
	normalized := Options{OnlyAC: onlyAC}
	if from != nil {
		utc := from.UTC()
		normalized.From = &utc
	}
	if to != nil {
		utc := to.UTC()
		normalized.To = &utc
	}
	if platforms != nil && len(platforms) == 0 {
		return Options{}, ErrEmptyScope()
	}
	if platforms != nil {
		seen := make(map[string]struct{}, len(platforms))
		canonical := make([]string, 0, len(platforms))
		for _, raw := range platforms {
			value := strings.ToUpper(strings.TrimSpace(raw))
			if !ojcatalog.ValidCode(value) {
				return Options{}, problem.ErrInvalid("platforms 含有不支持的平台。")
			}
			if _, dup := seen[value]; dup {
				return Options{}, problem.ErrInvalid("platforms 不能重复。")
			}
			seen[value] = struct{}{}
			canonical = append(canonical, value)
		}
		sort.Strings(canonical)
		normalized.Platforms = canonical
	}
	if err := ValidateOptions(normalized); err != nil {
		return Options{}, err
	}
	return normalized, nil
}

// EnsureSupportedTarget rejects target types this build cannot resolve. All four
// contract targets are supported; the fallback remains for a future/unknown value
// so the worker keeps its historical UNSUPPORTED_TARGET classification.
func EnsureSupportedTarget(t TargetType) error {
	switch t {
	case TargetUser, TargetClass, TargetTeam, TargetTask:
		return nil
	default:
		return ErrTargetUnavailable()
	}
}

// CheckStudents enforces the member-count window 1..300.
func CheckStudents(students int) error {
	if students <= 0 {
		return ErrEmptyScope()
	}
	if students > MaxStudents {
		return ErrTooLarge()
	}
	return nil
}

// CheckRows enforces the submission-row budget.
func CheckRows(rows int64) error {
	if rows > MaxRows {
		return ErrTooLarge()
	}
	return nil
}

// QueryFromOptions converts stored options into the read-side filter view.
func QueryFromOptions(o Options) (from, to *time.Time, platforms []string, onlyAC bool) {
	return o.From, o.To, o.Platforms, o.OnlyAC
}

// AuthorizeCreate applies the 《权限与可见性》 export rows:
//   - USER target uses export.create_self (Self: only the caller; TEACHER denied);
//   - CLASS/TEAM/TASK use export.create_class_team_task (ASSISTANT: own ELECTIVE
//     class only, 《权限与可见性》「助教限本人选班班」).
func AuthorizeCreate(principal authz.Principal, target TargetType, attrs authz.Attrs) error {
	switch target {
	case TargetUser:
		return authz.Authorize(principal, authz.ExportCreateSelf, attrs)
	case TargetClass, TargetTeam, TargetTask:
		return authz.Authorize(principal, authz.ExportCreateClassTeam, attrs)
	default:
		return ErrTargetIDRequired()
	}
}

// OwnedBy reports whether the requester owns the job (《权限与可见性》 export.download:
// 发起人). A non-owner must be rendered as 404, never 403.
func OwnedBy(requesterID, ownerID uuid.UUID) bool {
	return requesterID != uuid.Nil && requesterID == ownerID
}
