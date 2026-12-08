package http

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"mime/multipart"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/xuri/excelize/v2"

	privateapi "jufe-algo/api/gen/go/private"
	orgapp "jufe-algo/internal/org/app"
	"jufe-algo/internal/org/internal/domain"
	"jufe-algo/internal/platform/problem"
)

// toAPIClass maps the domain class projection to the contract schema.
func toAPIClass(class domain.Class) privateapi.Class {
	id, _ := uuid.Parse(class.ID)
	out := privateapi.Class{
		Id:        id,
		Type:      privateapi.ClassType(class.Type),
		Name:      class.Name,
		Status:    privateapi.ClassStatus(class.Status),
		CreatedAt: class.CreatedAt,
		UpdatedAt: class.UpdatedAt,
	}
	if class.College != "" {
		out.College = &class.College
	}
	if class.Major != "" {
		out.Major = &class.Major
	}
	return out
}

// toAPIRosterImport maps a batch to the contract schema.
func toAPIRosterImport(batch orgapp.RosterBatch) (privateapi.RosterImport, error) {
	id, err := uuid.Parse(batch.ID)
	if err != nil {
		return privateapi.RosterImport{}, problem.ErrInternal("名单批次 ID 非法。")
	}
	uploadedBy, err := uuid.Parse(batch.UploadedBy)
	if err != nil {
		return privateapi.RosterImport{}, problem.ErrInternal("上传人 ID 非法。")
	}
	out := privateapi.RosterImport{
		Id:            id,
		Kind:          privateapi.RosterBatchKind(batch.Kind),
		FileName:      batch.FileName,
		FileSha256:    batch.FileSHA256,
		Status:        privateapi.RosterBatchStatus(batch.Status),
		TotalRows:     batch.TotalRows,
		AddedRows:     batch.AddedRows,
		UpdatedRows:   batch.UpdatedRows,
		UnchangedRows: batch.UnchangedRows,
		UploadedBy:    uploadedBy,
		CreatedAt:     batch.CreatedAt,
		CommittedAt:   batch.CommittedAt,
	}
	if batch.FileSizeBytes > 0 {
		size := int(batch.FileSizeBytes)
		out.FileSizeBytes = &size
	}
	if len(batch.Diff) > 0 {
		var diff map[string]any
		if json.Unmarshal(batch.Diff, &diff) == nil {
			out.Diff = &diff
		}
	}
	return out, nil
}

// mapDomainError translates ORG domain errors into problem+json errors.
func mapDomainError(err error) error {
	var de *domain.Error
	if !errors.As(err, &de) {
		return err
	}
	switch de.Code {
	case domain.CodeInvalidArgument:
		return problem.ErrInvalid(de.Message)
	case domain.CodeNotFound:
		return problem.ErrNotFound(de.Message)
	case domain.CodeAlreadyExists:
		return problem.ErrConflict(problem.AlreadyExists, de.Message)
	case domain.CodeFailedPrecondition:
		return problem.ErrConflict(problem.FailedPrecondition, de.Message)
	case domain.CodeUnprocessable:
		return problem.ErrUnprocessable(de.Message)
	default:
		return err
	}
}

// actorFrom lifts the authenticated actor off the context.
//
// The session middleware does not publish the actor yet; the composition root
// will supply it in the W2 wiring step.
func actorFrom(context.Context) orgapp.Actor {
	return orgapp.Actor{Name: "admin", Role: "ADMIN"}
}

// newUploadedBy mints the placeholder uploaded_by UUID.
//
// The authenticated actor will be read from the request context once the
// composition root publishes it in the W2 wiring step.
func newUploadedBy() string {
	id, err := uuid.NewV7()
	if err != nil {
		return uuid.Nil.String()
	}
	return id.String()
}

func derefString(value *string) string {
	if value == nil {
		return ""
	}
	return strings.TrimSpace(*value)
}

func firstNonEmpty(value *string, fallback string) string {
	if value == nil || strings.TrimSpace(*value) == "" {
		return fallback
	}
	return strings.TrimSpace(*value)
}

// rosterTemplateHeaders mirrors 08 §2.4 #5.
var rosterTemplateHeaders = map[string][]string{
	domain.RosterKindAdmin:    {"学号", "姓名", "学院", "专业", "班级"},
	domain.RosterKindElective: {"学号", "姓名", "班级"},
}

// rosterTemplateXLSX builds the import template workbook.
func rosterTemplateXLSX(kind string) ([]byte, error) {
	headers, ok := rosterTemplateHeaders[strings.ToUpper(kind)]
	if !ok {
		return nil, problem.ErrInvalid("kind 只允许 ADMIN 或 ELECTIVE。")
	}
	f := excelize.NewFile()
	defer func() { _ = f.Close() }()
	sheet := f.GetSheetName(0)
	for i, header := range headers {
		axis, err := excelize.CoordinatesToCellName(i+1, 1)
		if err != nil {
			return nil, problem.ErrInternal("生成模板失败。")
		}
		if setErr := f.SetCellValue(sheet, axis, header); setErr != nil {
			return nil, problem.ErrInternal("生成模板失败。")
		}
	}
	buf, err := f.WriteToBuffer()
	if err != nil {
		return nil, problem.ErrInternal("生成模板失败。")
	}
	return buf.Bytes(), nil
}

// readRosterMultipart extracts kind + file bytes from the upload.
func readRosterMultipart(reader *multipart.Reader) (kind, fileName string, data []byte, err error) {
	for {
		part, partErr := reader.NextPart()
		if errors.Is(partErr, io.EOF) {
			break
		}
		if partErr != nil {
			return "", "", nil, problem.ErrInvalid("multipart 解析失败。")
		}
		switch part.FormName() {
		case "kind":
			raw, readErr := io.ReadAll(io.LimitReader(part, 64))
			if readErr != nil {
				return "", "", nil, problem.ErrInvalid("kind 字段读取失败。")
			}
			kind = strings.TrimSpace(string(raw))
		case "file":
			fileName = part.FileName()
			raw, readErr := io.ReadAll(io.LimitReader(part, domain.MaxRosterFileBytes+1))
			if readErr != nil {
				return "", "", nil, problem.ErrInvalid("文件读取失败。")
			}
			data = raw
		}
	}
	if kind == "" {
		return "", "", nil, problem.ErrInvalid("缺少 kind 字段（ADMIN/ELECTIVE）。")
	}
	if len(data) == 0 {
		return "", "", nil, problem.ErrInvalid("缺少文件。")
	}
	if int64(len(data)) > domain.MaxRosterFileBytes {
		return "", "", nil, problem.New(problem.PayloadTooLarge, "名单文件超过 5MB 上限。")
	}
	return kind, fileName, data, nil
}

// cursorPayload is the opaque keyset cursor (JSON, base64url-encoded).
type cursorPayload struct {
	CreatedAt time.Time `json:"t,omitempty"`
	ID        string    `json:"id"`
}

// encodeCursor serializes a keyset cursor.
func encodeCursor(createdAt time.Time, id string) string {
	raw, err := json.Marshal(cursorPayload{CreatedAt: createdAt, ID: id})
	if err != nil {
		return ""
	}
	return base64.RawURLEncoding.EncodeToString(raw)
}

// decodeCursor parses the opaque cursor.
func decodeCursor(cursor string) (time.Time, string, error) {
	raw, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return time.Time{}, "", problem.ErrInvalid("cursor 非法。")
	}
	var payload cursorPayload
	if err = json.Unmarshal(raw, &payload); err != nil || payload.ID == "" {
		return time.Time{}, "", problem.ErrInvalid("cursor 非法。")
	}
	return payload.CreatedAt, payload.ID, nil
}

// rosterImportsURL builds the self/first/next links for the batch list.
func rosterImportsURL(params privateapi.GetRosterImportsParams, cursor *string) string {
	var b strings.Builder
	b.WriteString("/api/roster-imports?limit=")
	limit := 20
	if params.Limit != nil {
		limit = *params.Limit
	}
	b.WriteString(strconv.Itoa(limit))
	if params.Kind != nil && *params.Kind != "" {
		b.WriteString("&kind=")
		b.WriteString(url.QueryEscape(string(*params.Kind)))
	}
	if params.Status != nil && *params.Status != "" {
		b.WriteString("&status=")
		b.WriteString(url.QueryEscape(string(*params.Status)))
	}
	if cursor != nil && *cursor != "" {
		b.WriteString("&cursor=")
		b.WriteString(url.QueryEscape(*cursor))
	}
	return b.String()
}

// classMembersURL builds the self/first/next links for the member list.
func classMembersURL(classID string, limit int, cursor *string) string {
	var b strings.Builder
	b.WriteString("/api/classes/")
	b.WriteString(classID)
	b.WriteString("/members?limit=")
	b.WriteString(strconv.Itoa(limit))
	if cursor != nil && *cursor != "" {
		b.WriteString("&cursor=")
		b.WriteString(url.QueryEscape(*cursor))
	}
	return b.String()
}

// toAPIUser maps IAM's cross-domain summary to the contract user schema.
// student_id/email stay nil (08 §0.1 visibility: staff lists do not expose them).
func toAPIUser(summary orgapp.UserSummary) (privateapi.User, error) {
	id, err := uuid.Parse(summary.ID)
	if err != nil {
		return privateapi.User{}, problem.ErrInternal("用户 ID 非法。")
	}
	out := privateapi.User{
		Id:       id,
		Username: summary.Username,
		Name:     summary.Name,
		Role:     privateapi.UserRole(summary.Role),
		Status:   privateapi.UserStatus(summary.Status),
	}
	if summary.AvatarURL != "" {
		out.AvatarUrl = &summary.AvatarURL
	}
	return out, nil
}
