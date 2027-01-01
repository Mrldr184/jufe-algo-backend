// Package domain holds the ADM business rules: pure functions and value
// objects with zero IO (no pgx, no HTTP, no time.Now). Use cases translate
// these errors once at the app boundary.
package domain

import (
	"encoding/hex"
	"fmt"
	"regexp"
	"unicode/utf8"
)

// System-config rules (《部署与运维》 / 《数据长什么样》).
//
// ops.system_configs is keyed by a dotted lowercase identifier. Most keys are
// opaque JSON objects ("generic"); the teacher invite code is the one key with
// a fixed shape because IAM registration consumes it:
//
//	register.invite_code.teacher = {"salt":"<even-length hex>","hash":"<64 hex>"}
//
// where hash = SHA-256(hexDecode(salt) || inviteCode) in lowercase hex
// (internal/iam/app/hasher.go documents the same storage contract). ADM does
// not know the plaintext invite code, so it validates the shape, not the digest.

// ConfigValueClass selects the structural contract enforced for one config key.
type ConfigValueClass string

const (
	// ConfigValueGeneric only requires a JSON object; unknown keys are stored
	// verbatim ("实现不做业务解释", private.yaml#patchSystemConfig).
	ConfigValueGeneric ConfigValueClass = "GENERIC"
	// ConfigValueTeacherInvite enforces the exact {salt, hash} hex structure.
	ConfigValueTeacherInvite ConfigValueClass = "TEACHER_INVITE"
)

const (
	// MaxConfigKeyLength is the contract path maxLength (private.yaml).
	MaxConfigKeyLength = 128
	// MaxConfigValueBytes caps one stored value. The contract only requires a
	// JSON object; the cap keeps an accidental 1MB paste out of the ops schema
	// (project owner ruling for unknown keys).
	MaxConfigValueBytes = 8 * 1024
)

// configKeyPattern is the contract pattern '^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)*$'.
var configKeyPattern = regexp.MustCompile(`^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)*$`)

// ValidateConfigKey enforces the dotted lowercase identifier rule.
func ValidateConfigKey(key string) error {
	if key == "" {
		return InvalidArgument("配置键不能为空。")
	}
	if utf8.RuneCountInString(key) > MaxConfigKeyLength {
		return InvalidArgument("配置键长度不能超过 %d。", MaxConfigKeyLength)
	}
	if !configKeyPattern.MatchString(key) {
		return InvalidArgument("配置键格式不合法（点分小写标识符）。")
	}
	return nil
}

// ValidateConfigValue enforces the value contract for a key class. sizeBytes is
// the encoded JSON size measured by the caller (domain stays IO-free).
func ValidateConfigValue(class ConfigValueClass, value map[string]any, sizeBytes int) error {
	if value == nil {
		return InvalidArgument("value 必须是 JSON 对象。")
	}
	if sizeBytes > MaxConfigValueBytes {
		return Unprocessable("配置值超过 %d 字节上限。", MaxConfigValueBytes)
	}
	if class == ConfigValueTeacherInvite {
		return validateTeacherInvite(value)
	}
	return nil
}

// validateTeacherInvite enforces the exact {salt, hash} structure. Extra fields
// are rejected rather than ignored so a typo cannot silently disable the check.
func validateTeacherInvite(value map[string]any) error {
	if len(value) != 2 {
		return Unprocessable("教师邀请码配置必须恰好包含 salt 与 hash 两个字段。")
	}
	salt, ok := value["salt"].(string)
	if !ok {
		return Unprocessable("教师邀请码配置的 salt 必须是十六进制字符串。")
	}
	hash, ok := value["hash"].(string)
	if !ok {
		return Unprocessable("教师邀请码配置的 hash 必须是十六进制字符串。")
	}
	if !isEvenHex(salt) {
		return Unprocessable("教师邀请码配置的 salt 必须是偶数长度的十六进制字符串。")
	}
	if len(hash) != 64 || !isHex(hash) {
		return Unprocessable("教师邀请码配置的 hash 必须是 64 位十六进制字符串。")
	}
	return nil
}

// isEvenHex reports whether value is a non-empty, even-length hex string.
func isEvenHex(value string) bool {
	return value != "" && len(value)%2 == 0 && isHex(value)
}

// isHex reports whether value is a non-empty hex string.
func isHex(value string) bool {
	if value == "" {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}

// Code is the closed vocabulary of ADM rule failures (《接口怎么走》).
type Code string

const (
	// CodeInvalidArgument is malformed or out-of-range request data (400).
	CodeInvalidArgument Code = "INVALID_ARGUMENT"
	// CodeUnprocessable is well-formed input that violates a fixed config
	// structure (422); the key itself may be unknown but the value cannot be
	// accepted as-is.
	CodeUnprocessable Code = "UNPROCESSABLE"
	// CodeNotFound hides a missing config key (404).
	CodeNotFound Code = "NOT_FOUND"
)

// Error is the single ADM rule failure type. app.AsProblem maps it to problem+json.
type Error struct {
	Code    Code
	Message string
}

// Error implements error; the message is user-facing.
func (e *Error) Error() string {
	if e == nil {
		return "<nil>"
	}
	return fmt.Sprintf("%s: %s", e.Code, e.Message)
}

// InvalidArgument reports a 400 field violation.
func InvalidArgument(format string, args ...any) *Error {
	return &Error{Code: CodeInvalidArgument, Message: fmt.Sprintf(format, args...)}
}

// Unprocessable reports a 422 semantic rejection.
func Unprocessable(format string, args ...any) *Error {
	return &Error{Code: CodeUnprocessable, Message: fmt.Sprintf(format, args...)}
}

// NotFound reports a 404 for a missing configuration key.
func NotFound(format string, args ...any) *Error {
	return &Error{Code: CodeNotFound, Message: fmt.Sprintf(format, args...)}
}
