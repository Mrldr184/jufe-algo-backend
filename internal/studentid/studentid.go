// Package studentid is the shared, pure student-number rule module.
//
// It is a "shared pure package" like internal/ojkit: no IO, no platform deps,
// no domain imports. IAM and ORG both call it so the two entry points
// (claim registration vs admin profile edits) cannot drift apart.
//
// Authoritative rules (legacy v1 app/user/internal/service/student_no.go,
// decisions R21/R22/R25):
//
//	7 位  = 0 + 入学年份后两位 + 学号后 4 位       ^0[0-9]{6}$      例 0256853
//	10 位 = 22 + 入学年份后两位 + 0 + 学号后 4 位  ^220[0-9]{2}0[0-9]{4}$  例 2202506853
//	to10(s7) = "22" + s7[0:3] + "0" + s7[3:7]
//	to7(s10) = s10[2:5] + s10[6:10]
//
// Input cleaning covers the artifacts real Excel exports carry: surrounding
// whitespace (including U+3000), an Excel text-prefix apostrophe, and full-width
// digits. Cleaning never guesses missing digits.
package studentid

import (
	"fmt"
	"strings"
)

const (
	// Len7 is the length of the 7-digit form.
	Len7 = 7
	// Len10 is the length of the canonical 10-digit form.
	Len10 = 10
	// prefix10 is the fixed school prefix of the 10-digit form.
	prefix10 = "22"
	// yearTens10 is the fixed '0' at index 2 (year tens digit).
	yearTens10 = '0'
	// separator10 is the fixed '0' at index 5 (campus/level digit).
	separator10 = '0'
)

// Normalize cleans raw input and returns the canonical 10-digit student id.
//
// Accepted input: 7 digits starting with 0, or 10 digits matching
// ValidateCanonical. Everything else is an error with a user-facing reason;
// callers map it to their own error code (ORG: INVALID_ARGUMENT).
func Normalize(raw string) (string, error) {
	s := clean(raw)
	if s == "" {
		return "", fmt.Errorf("学号不能为空")
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return "", fmt.Errorf("学号只能包含数字，收到 %q", raw)
		}
	}
	switch len(s) {
	case Len10:
		if err := ValidateCanonical(s); err != nil {
			return "", fmt.Errorf("%v，收到 %q", err, raw)
		}
		return s, nil
	case Len7:
		if s[0] != '0' {
			return "", fmt.Errorf("7 位学号必须以 0 开头，收到 %q", raw)
		}
		return to10(s), nil
	default:
		return "", fmt.Errorf("学号必须是 7 位或 10 位数字，收到 %q", raw)
	}
}

// StudentID7 derives the 7-digit form from a canonical 10-digit id.
func StudentID7(s10 string) (string, error) {
	canonical, err := Normalize(s10)
	if err != nil {
		return "", err
	}
	return canonical[2:5] + canonical[6:10], nil
}

// ValidateCanonical checks the canonical 10-digit shape:
// ^220[0-9]{2}0[0-9]{4}$.
func ValidateCanonical(s10 string) error {
	if len(s10) != Len10 {
		return fmt.Errorf("10 位学号长度必须是 10")
	}
	if !strings.HasPrefix(s10, prefix10) {
		return fmt.Errorf("10 位学号必须以 %q 开头", prefix10)
	}
	for i := 0; i < len(s10); i++ {
		if s10[i] < '0' || s10[i] > '9' {
			return fmt.Errorf("学号只能包含数字")
		}
	}
	if s10[2] != yearTens10 {
		return fmt.Errorf("10 位学号第 3 位必须是 %q（入学年份十位）", string(yearTens10))
	}
	if s10[5] != separator10 {
		return fmt.Errorf("10 位学号第 6 位必须是 %q", string(separator10))
	}
	return nil
}

// clean strips Excel artifacts: surrounding whitespace (U+3000 included), a
// leading apostrophe text marker, and full-width digits -> ASCII.
func clean(raw string) string {
	s := strings.TrimSpace(raw)
	s = strings.TrimSpace(strings.TrimPrefix(s, "'"))
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch {
		case r >= '0' && r <= '9':
			b.WriteRune(r)
		case r >= '０' && r <= '９':
			b.WriteRune(r - '０' + '0')
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// to10 maps 0YYXXXX -> 22 0 YY 0 XXXX.
func to10(s7 string) string {
	return prefix10 + string(yearTens10) + s7[1:3] + string(separator10) + s7[3:7]
}
