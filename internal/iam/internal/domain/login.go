// Package domain holds IAM's pure rules: no pgx, no http, no clock globals.
//
// Design source: 《用户与登录》 (login/session), ADR-017 (Argon2id + password policy),
// 《数据长什么样》 (iam.users status/role CHECK enums).
package domain

import (
	"strings"

	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/problem"
)

// User statuses from iam.users.status CHECK (《数据长什么样》).
const (
	StatusActive    = "ACTIVE"
	StatusLeft      = "LEFT"
	StatusGraduated = "GRADUATED"
	StatusDisabled  = "DISABLED"
)

// Roles from iam.users.role CHECK (《数据长什么样》).
//
// The vocabulary is owned by platform/authz (the policy table keys on it); IAM's
// account rules re-export it so the two can never drift apart.
const (
	RoleStudent   = string(authz.RoleStudent)
	RoleAssistant = string(authz.RoleAssistant)
	RoleAdmin     = string(authz.RoleAdmin)
	RoleTeacher   = string(authz.RoleTeacher)
)

// Password length bounds. ADR-017 fixes 10..128 and internal/adm/seed enforces the
// same range for the bootstrap ADMIN; login only compares hashes, but keeping the
// rule here documents the single policy and lets registration reuse it later.
const (
	MinPasswordLen = 10
	MaxPasswordLen = 128
)

// ErrInvalidCredentials is the ONLY login failure surfaced to clients.
//
// 《用户与登录》 #5: 失败不区分用户不存在/密码错（防用户枚举）. Every failure mode below
// (unknown user, soft-deleted, non-ACTIVE, wrong password) maps to it.
var ErrInvalidCredentials = problem.ErrUnauthenticated("用户名或密码错误。")

// ErrNotLoggedIn is the 401 for an ABSENT session on GET /api/auth/session.
//
// It deliberately differs from ErrInvalidCredentials: the contract documents the
// unauthenticated-session 401 example detail as 「请先登录。」 (errors.yaml
// Unauthenticated). Reusing the credentials text there was F13 (契约不符). Login
// failures must keep the uniform credentials wording instead (《用户与登录》 #5).
var ErrNotLoggedIn = problem.ErrUnauthenticated("请先登录。")

// NormalizeUsername trims surrounding space; case folding is done in SQL
// (lower(username)) because the unique index is on lower(username).
func NormalizeUsername(username string) string { return strings.TrimSpace(username) }

// ValidateLoginInput rejects hopeless payloads before touching the database.
//
// It deliberately does NOT reveal which field was wrong; the handler turns any
// error into the same 401 to keep the response indistinguishable.
func ValidateLoginInput(username, password string) error {
	if NormalizeUsername(username) == "" {
		return ErrInvalidCredentials
	}
	if len(password) < MinPasswordLen || len(password) > MaxPasswordLen {
		return ErrInvalidCredentials
	}
	return nil
}

// CheckLoginState decides whether an account may start a session.
//
// Only ACTIVE accounts can log in (《用户与登录》 + 《数据长什么样》 status enum). Disabled /
// left / graduated accounts are rejected with the same credentials error so the
// client cannot distinguish "no such user" from "account disabled".
func CheckLoginState(status string) error {
	if status == StatusActive {
		return nil
	}
	return ErrInvalidCredentials
}

// ValidatePasswordPolicy is used when CREATING a password (registration, reset).
// Login must not call it: an existing hash may predate a policy change.
func ValidatePasswordPolicy(password string) error {
	if len(password) < MinPasswordLen || len(password) > MaxPasswordLen {
		return problem.ErrInvalid(
			"密码长度必须在 10..128 个字符之间。")
	}
	return nil
}
