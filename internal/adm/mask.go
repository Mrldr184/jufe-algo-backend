package adm

// Audit-detail redaction (ADR-009 / 08 §2.15-9 / 07 §3.11).
//
// The writer is the last line of defence: call sites are supposed to pass only
// ids, counts, enums and field names, but one careless key would persist a
// password hash, an invite token, a student number or an article body for the
// whole audit retention window (operation_logs rows are never deleted). The
// masking therefore runs unconditionally before every insert; callers must not
// depend on it and must still keep detail PII-free.

import (
	"regexp"
	"strings"
)

// MaskedValue replaces every sensitive key and every PII value in detail.
const MaskedValue = "[REDACTED]"

const (
	// maxMaskDepth bounds container traversal: the root object is level 1, so at
	// most three nested levels are inspected. Deeper subtrees are replaced
	// wholesale — a caller dumping an entire entity graph must not make the
	// audit write expensive or leak a deeply nested secret.
	maxMaskDepth = 4
	// maxMaskNodes bounds how many containers/values are visited in one detail.
	maxMaskNodes = 512
)

// sensitiveKeys are matched case-insensitively as substrings of the key after
// removing '_' and '-'. Password / password_hash / userPassword and
// studentId / student_id / STUDENT_ID therefore all hit.
//
// "detail" is included because nested detail objects are exactly where bodies
// tend to hide; "body" covers request/response payloads and article bodies.
var sensitiveKeys = []string{
	"password", "passwd", "token", "csrf", "email",
	"studentid", "contentmd", "body", "detail",
}

var (
	studentNumberValue = regexp.MustCompile(`^\d{10}$`)
	emailValue         = regexp.MustCompile(`^[A-Za-z0-9._%+\-]+@[A-Za-z0-9.\-]+\.[A-Za-z]{2,}$`)
)

// maskState carries the traversal budget for one MaskDetail call.
type maskState struct {
	nodes int
}

// MaskDetail returns a deep copy of an audit detail with sensitive keys and
// PII values replaced by MaskedValue. The input map is never modified, so a
// caller cannot observe a partially masked object through its own reference.
func MaskDetail(detail map[string]any) map[string]any {
	if detail == nil {
		return map[string]any{}
	}
	state := &maskState{}
	return state.object(detail, 1)
}

// object masks one JSON object at the given nesting level.
func (s *maskState) object(in map[string]any, level int) map[string]any {
	out := make(map[string]any, len(in))
	for key, value := range in {
		if sensitiveKey(key) {
			out[key] = MaskedValue
			continue
		}
		out[key] = s.value(value, level+1)
	}
	return out
}

// value masks one value; containers are walked to the depth budget, strings are
// checked for student numbers and e-mail addresses.
func (s *maskState) value(value any, level int) any {
	if level > maxMaskDepth || s.exhausted() {
		return MaskedValue
	}
	s.nodes++
	switch typed := value.(type) {
	case map[string]any:
		return s.object(typed, level)
	case []any:
		items := make([]any, 0, len(typed))
		for _, item := range typed {
			items = append(items, s.value(item, level+1))
		}
		return items
	case string:
		if sensitiveString(typed) {
			return MaskedValue
		}
		return typed
	default:
		return value
	}
}

// exhausted reports whether the traversal budget is spent.
func (s *maskState) exhausted() bool { return s.nodes >= maxMaskNodes }

// sensitiveKey reports whether a detail key names secret or PII content.
func sensitiveKey(key string) bool {
	normalized := normalizeKey(key)
	for _, sensitive := range sensitiveKeys {
		if strings.Contains(normalized, sensitive) {
			return true
		}
	}
	return false
}

// normalizeKey lowercases a key and drops the separators so that snake_case and
// camelCase spellings cannot dodge the blacklist.
func normalizeKey(key string) string {
	normalized := strings.ToLower(key)
	normalized = strings.ReplaceAll(normalized, "_", "")
	return strings.ReplaceAll(normalized, "-", "")
}

// sensitiveString reports whether a detail value is a 10-digit student number or
// an e-mail address (08 §2.15-9 privacy red line).
func sensitiveString(value string) bool {
	return studentNumberValue.MatchString(value) || emailValue.MatchString(value)
}
