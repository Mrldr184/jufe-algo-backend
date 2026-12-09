package domain

import "time"

// User is the login/session projection shared by repo and app.
//
// It lives in domain so the repo adapter and the use case agree on one shape
// without either importing the other (03 §1.1 layering).
type User struct {
	ID             string
	Username       string
	Name           string
	Role           string
	Status         string
	PasswordHash   string
	SessionVersion int
	AvatarURL      string
	StudentID      *string
	Email          *string

	// PasswordChangedAt is the "password was set by the user" marker.
	//
	// SEMANTICS (project owner decision 2026-12-08, no DDL): NULL means the current
	// password was issued by a machine/administrator (seed bootstrap admin or
	// admin password reset) and the user MUST change it before using anything
	// else. A successful user-initiated change sets it to the change time.
	PasswordChangedAt   *time.Time
	PasswordChangeCount int
	IsTest              bool
	CreatedAt           time.Time
}

// MustChangePassword reports whether the account still uses a machine-issued
// password and therefore has to change it (see PasswordChangedAt semantics).
func (u User) MustChangePassword() bool { return u.PasswordChangedAt == nil }
