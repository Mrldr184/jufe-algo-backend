package httpkit

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/google/uuid"

	"jufe-algo/internal/platform/problem"
)

// MaxJSONBodyBytes caps JSON request bodies before decoding (ADR-011: 413 is
// only for oversized bodies; 400/422 are for syntax/semantics).
const MaxJSONBodyBytes int64 = 1 << 20 // 1 MiB

// RequireBody rejects an absent request body with the shared 400
// INVALID_ARGUMENT; the response detail is part of the HTTP contract.
func RequireBody[T any](body *T) error {
	return RequireBodyDetail(body, "请求体缺失。")
}

// RequireBodyDetail is RequireBody with an explicit detail for endpoints whose
// contract wording differs from the shared message.
func RequireBodyDetail[T any](body *T, detail string) error {
	if body == nil {
		return problem.ErrInvalid(detail)
	}
	return nil
}

// ParseJSON strictly decodes the request body into dst:
//   - caps the body at MaxJSONBodyBytes (413 PAYLOAD_TOO_LARGE),
//   - rejects unknown fields (400 INVALID_ARGUMENT),
//   - rejects trailing data and empty bodies.
func ParseJSON(w http.ResponseWriter, r *http.Request, dst any) error {
	limited := http.MaxBytesReader(w, r.Body, MaxJSONBodyBytes)
	decoder := json.NewDecoder(limited)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(dst); err != nil {
		return jsonDecodeError(err)
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return problem.ErrInvalid("请求体必须是单个 JSON 对象。")
	}
	return nil
}

// jsonDecodeError maps decoder failures to the contract's 400/413/422 codes.
func jsonDecodeError(err error) error {
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		return problem.New(problem.PayloadTooLarge, "请求体超过大小上限。")
	}
	var typeErr *json.UnmarshalTypeError
	if errors.As(err, &typeErr) {
		return problem.ErrInvalid(fmt.Sprintf("字段 %s 类型不正确。", typeErr.Field))
	}
	if errors.Is(err, io.EOF) {
		return problem.ErrInvalid("请求体不能为空。")
	}
	return problem.ErrInvalid("请求体不是合法的 JSON。")
}

// ParseQueryInt reads an optional integer query parameter, defaulting when absent
// and returning 400 when it is not an integer.
func ParseQueryInt(r *http.Request, name string, defaultValue int) (int, error) {
	raw := strings.TrimSpace(r.URL.Query().Get(name))
	if raw == "" {
		return defaultValue, nil
	}
	value, err := strconv.Atoi(raw)
	if err != nil {
		return 0, problem.ErrInvalid(fmt.Sprintf("参数 %s 必须是整数。", name))
	}
	return value, nil
}

// ParseQueryEnum reads an optional enum query parameter and validates membership.
func ParseQueryEnum(r *http.Request, name string, allowed []string, defaultValue string) (string, error) {
	raw := strings.TrimSpace(r.URL.Query().Get(name))
	if raw == "" {
		return defaultValue, nil
	}
	for _, candidate := range allowed {
		if raw == candidate {
			return raw, nil
		}
	}
	return "", problem.ErrInvalid(fmt.Sprintf("参数 %s 取值不合法。", name))
}

// PathUUID parses a UUID path parameter (ADR-008: all public ids are UUIDv7).
func PathUUID(r *http.Request, name string) (uuid.UUID, error) {
	raw := r.PathValue(name)
	id, err := uuid.Parse(raw)
	if err != nil {
		return uuid.Nil, problem.ErrInvalid("链接无效，请返回列表重新进入。")
	}
	return id, nil
}

// QueryValues returns the values for name, trimming empties (CSV lists are split
// by the caller so each resource can decide its own grammar).
func QueryValues(r *http.Request, name string) []string {
	values := r.URL.Query()[name]
	out := make([]string, 0, len(values))
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

// RequireNoUnknownQuery rejects query parameters outside allowed (《接口怎么走》 #6).
func RequireNoUnknownQuery(r *http.Request, allowed ...string) error {
	if len(r.URL.Query()) == 0 {
		return nil
	}
	permitted := make(map[string]struct{}, len(allowed))
	for _, name := range allowed {
		permitted[name] = struct{}{}
	}
	for name := range r.URL.Query() {
		if _, ok := permitted[name]; !ok {
			return problem.ErrInvalid(fmt.Sprintf("未知查询参数 %s。", name))
		}
	}
	return nil
}

// URLValues is a test/helper seam for building query strings.
func URLValues(pairs ...string) url.Values {
	values := make(url.Values, len(pairs)/2)
	for i := 0; i+1 < len(pairs); i += 2 {
		values.Set(pairs[i], pairs[i+1])
	}
	return values
}

// MustUUID parses a stored id. Stored ids come from uuid columns, so an invalid
// value is a data error and degrades to uuid.Nil instead of failing the response.
func MustUUID(value string) uuid.UUID {
	parsed, err := uuid.Parse(value)
	if err != nil {
		return uuid.Nil
	}
	return parsed
}

// deref returns *value, or the zero value when value is nil.
func deref[T any](value *T) T {
	if value == nil {
		var zero T
		return zero
	}
	return *value
}

// StrOr dereferences an optional string ("" when absent).
func StrOr(value *string) string { return deref(value) }

// TrimmedStrOr dereferences an optional string and trims surrounding spaces
// ("" when absent).
func TrimmedStrOr(value *string) string {
	if value == nil {
		return ""
	}
	return strings.TrimSpace(*value)
}

// BoolOr dereferences an optional bool (false when absent).
func BoolOr(value *bool) bool { return deref(value) }

// OptionalString maps an empty string to nil so optional contract fields stay
// absent instead of rendering as "".
func OptionalString(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}
