package app

import (
	"context"

	"jufe-algo/internal/iam/internal/domain"
)

// Authenticator proves who the caller is and returns the local account.
//
// It is the seam between "how the caller proves an identity" and everything that
// follows (account state, session stamping, password policy). Password login is
// the only implementation; a second method (a school identity provider, say) adds
// another implementation plus a way for the contract to name it, and neither the
// login use case, the session manager nor any other domain changes.
type Authenticator interface {
	Authenticate(ctx context.Context, cred Credentials) (User, error)
}

// Credentials are what the client presented. A method that does not use one of
// the fields ignores it.
type Credentials struct {
	Username string
	Password string
}

// PasswordAuthenticator verifies the local Argon2id hash on iam.users.
//
// Every failure (unknown user, soft-deleted, wrong password) is
// domain.ErrInvalidCredentials so the client cannot enumerate accounts
// (《用户与登录》 #5). Account state is deliberately not checked here: the login use
// case decides whether a proven identity may open a session, because that rule
// holds for every authentication method, not only passwords.
type PasswordAuthenticator struct {
	users  UserReader
	verify PasswordVerifier
}

// NewPasswordAuthenticator builds the password method; a nil verifier means Argon2id.
func NewPasswordAuthenticator(users UserReader, verify PasswordVerifier) *PasswordAuthenticator {
	if verify == nil {
		verify = Argon2idVerifier
	}
	return &PasswordAuthenticator{users: users, verify: verify}
}

// Authenticate implements Authenticator.
func (a *PasswordAuthenticator) Authenticate(ctx context.Context, cred Credentials) (User, error) {
	user, err := a.users.FindForLogin(ctx, cred.Username)
	if err != nil {
		return User{}, err
	}
	match, err := a.verify(cred.Password, user.PasswordHash)
	if err != nil || !match {
		return User{}, domain.ErrInvalidCredentials
	}
	return user, nil
}
