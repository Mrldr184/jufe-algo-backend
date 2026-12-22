package http

import (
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
	"jufe-algo/internal/org/internal/parser"
	"jufe-algo/internal/platform/httpkit"
	"jufe-algo/internal/platform/problem"
)

// toAPIClass maps the domain class projection to the contract schema.
func toAPIClass(class domain.Class) privateapi.Class {
	id, _ := uuid.Parse(class.ID)
	// member_count is optional in the contract but its 0 is meaningful; always set
	// the pointer so omitempty cannot drop a class that has no members.
	memberCount := class.MemberCount
	out := privateapi.Class{
		Id:          id,
		Type:        privateapi.ClassType(class.Type),
		Name:        class.Name,
		Status:      privateapi.ClassStatus(class.Status),
		MemberCount: &memberCount,
		CreatedAt:   class.CreatedAt,
		UpdatedAt:   class.UpdatedAt,
	}
	if class.College != "" {
		out.College = &class.College
	}
	if class.Major != "" {
		out.Major = &class.Major
	}
	return out
}

// toAPIRosterImport maps an import log to the contract schema.
func toAPIRosterImport(log orgapp.RosterImport) (privateapi.RosterImport, error) {
	id, err := uuid.Parse(log.ID)
	if err != nil {
		return privateapi.RosterImport{}, problem.ErrInternal("导入日志 ID 非法。")
	}
	uploadedBy, err := uuid.Parse(log.UploadedBy)
	if err != nil {
		return privateapi.RosterImport{}, problem.ErrInternal("上传人 ID 非法。")
	}
	var errorMessage *string
	if log.ErrorMessage != "" {
		errorMessage = &log.ErrorMessage
	}
	return privateapi.RosterImport{
		Id: id, Kind: privateapi.RosterKind(log.Kind), FileName: log.FileName,
		TotalRows: log.TotalRows, InsertedRows: log.InsertedRows, UpdatedRows: log.UpdatedRows,
		UnchangedRows: log.UnchangedRows, Status: privateapi.RosterImportStatus(log.Status),
		ErrorMessage: errorMessage, UploadedBy: uploadedBy, CreatedAt: log.CreatedAt,
	}, nil
}

// mapDomainError translates ORG domain errors into problem+json errors.
// The mapping lives in app.AsProblem so the claim registrar adapter (IAM path)
// and this handler render identical status/code.
//
// The roster parser reports an unsupported extension as a transport-level
// media-type error (R43): it is mapped to 415 UNSUPPORTED_MEDIA_TYPE here, not
// through the domain-code switch (which would render it as 400).
func mapDomainError(err error) error {
	var unsupported *parser.UnsupportedMediaTypeError
	if errors.As(err, &unsupported) {
		return problem.New(problem.UnsupportedMediaType, err.Error())
	}
	return orgapp.AsProblem(err)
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

// rosterTemplateHeaders mirrors 《班级与名单》 #5.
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

// readRosterMultipart extracts kind + source + file bytes from the upload.
//
// A request without a file field is rejected here (400, no import log). A file
// field with zero bytes is a real upload attempt: its bytes are passed through
// so the import use case records one FAILED log with zero counts.
func readRosterMultipart(reader *multipart.Reader) (kind, source, fileName string, data []byte, err error) {
	var hasFile bool
	for {
		part, partErr := reader.NextPart()
		if errors.Is(partErr, io.EOF) {
			break
		}
		if partErr != nil {
			return "", "", "", nil, problem.ErrInvalid("multipart 解析失败。")
		}
		switch part.FormName() {
		case "kind":
			raw, readErr := io.ReadAll(io.LimitReader(part, 64))
			if readErr != nil {
				return "", "", "", nil, problem.ErrInvalid("kind 字段读取失败。")
			}
			kind = strings.TrimSpace(string(raw))
		case "source":
			raw, readErr := io.ReadAll(io.LimitReader(part, 64))
			if readErr != nil {
				return "", "", "", nil, problem.ErrInvalid("source 字段读取失败。")
			}
			source = strings.TrimSpace(string(raw))
		case "file":
			hasFile = true
			fileName = part.FileName()
			raw, readErr := io.ReadAll(io.LimitReader(part, domain.MaxRosterFileBytes+1))
			if readErr != nil {
				return "", "", "", nil, problem.ErrInvalid("文件读取失败。")
			}
			data = raw
		}
	}
	if kind == "" {
		return "", "", "", nil, problem.ErrInvalid("缺少 kind 字段（ADMIN/ELECTIVE）。")
	}
	if !hasFile {
		return "", "", "", nil, problem.ErrInvalid("缺少文件字段。")
	}
	if int64(len(data)) > domain.MaxRosterFileBytes {
		return "", "", "", nil, problem.New(problem.PayloadTooLarge, "名单文件超过 5MB 上限。")
	}
	return kind, source, fileName, data, nil
}

// cursorPayload is the opaque keyset cursor (JSON, base64url-encoded).
type cursorPayload struct {
	CreatedAt time.Time `json:"t,omitempty"`
	Name      string    `json:"n,omitempty"`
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

// encodeClassCursor serializes the (name, id) keyset position of the class list.
func encodeClassCursor(name, id string) string {
	raw, err := json.Marshal(cursorPayload{Name: name, ID: id})
	if err != nil {
		return ""
	}
	return base64.RawURLEncoding.EncodeToString(raw)
}

// decodeClassCursor parses a class-list cursor; malformed input is 400.
func decodeClassCursor(cursor string) (*orgapp.ClassCursor, error) {
	if len(cursor) > 512 {
		return nil, problem.ErrInvalid("cursor 非法。")
	}
	raw, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return nil, problem.ErrInvalid("cursor 非法。")
	}
	var payload cursorPayload
	if err := json.Unmarshal(raw, &payload); err != nil || payload.ID == "" || payload.Name == "" {
		return nil, problem.ErrInvalid("cursor 非法。")
	}
	if _, err := uuid.Parse(payload.ID); err != nil {
		return nil, problem.ErrInvalid("cursor 非法。")
	}
	return &orgapp.ClassCursor{Name: payload.Name, ID: payload.ID}, nil
}

// classesPageURL rebuilds a requestable /api/classes page URL via the shared
// pagination helper, keeping type/status and replacing the cursor.
func classesPageURL(classType, status string, limit int, cursor string) string {
	values := url.Values{}
	if classType != "" {
		values.Set("type", classType)
	}
	if status != "" {
		values.Set("status", status)
	}
	base := &url.URL{Path: "/api/classes", RawQuery: values.Encode()}
	return httpkit.LinkFor(base, limit, cursor)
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
// student_id stays nil (《权限与可见性》 visibility: staff lists do not expose it).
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
