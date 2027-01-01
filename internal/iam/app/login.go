// Package app holds IAM use cases (login / current session / logout).
//
// Ports are narrow interfaces so the use case is unit-testable without PostgreSQL
// or scs (《测试怎么做》: 单实现接口只允许作为测试 seam / 跨域边界).
package app

import (
	"context"
	"errors"

	"github.com/alexedwards/argon2id"

	"jufe-algo/internal/iam/internal/domain"
)

// Session is the authenticated session surface (implemented by platform/session.Manager).
type Session interface {
	UserID(ctx context.Context) string
	CSRFToken(ctx context.Context) string
	Login(ctx context.Context, userID string, sessionVersion int, remember bool) (string, error)
	Logout(ctx context.Context) error
}

// UserReader loads the login projection (by username at login, by id for GET).
type UserReader interface {
	FindForLogin(ctx context.Context, username string) (User, error)
	FindByID(ctx context.Context, userID string) (User, error)
}

// CurrentUserLoader reloads the profile row behind an existing session.
type CurrentUserLoader interface {
	FindByID(ctx context.Context, userID string) (User, error)
}

// User is the projection shared with the repo adapter (owned by domain).
type User = domain.User

// PasswordVerifier compares a plaintext password with a stored hash.
//
// Production uses Argon2id (ADR-017); tests inject a fake so no hashing cost is paid.
type PasswordVerifier func(password, hash string) (bool, error)

// Argon2idVerifier compares using the parameters encoded in the hash string,
// which is why ADR-017 says the params live in the hash (no config coupling).
func Argon2idVerifier(password, hash string) (bool, error) {
	match, err := argon2id.ComparePasswordAndHash(password, hash)
	if err != nil {
		// A malformed hash must not become a 500 (that would leak account state);
		// report "no match" and let the caller keep the uniform 401.
		return false, nil
	}
	return match, nil
}

// Service is the login use case: authenticate by the configured method, then open
// a session. It knows nothing about how credentials are verified.
type Service struct {
	users    CurrentUserLoader
	auth     Authenticator
	sessions Session
}

// NewService builds the login service around one authentication method.
func NewService(users CurrentUserLoader, auth Authenticator, sessions Session) *Service {
	return &Service{users: users, auth: auth, sessions: sessions}
}

// Login authenticates the credentials and starts a session.
//
// remember opt-ins the long-lived cookie (ADR-030): the session side owns the
// durations, the use case only forwards the user choice.
//
// Every failure (unknown user, soft-deleted, non-ACTIVE, wrong password) returns
// domain.ErrInvalidCredentials so the client cannot enumerate accounts (《用户与登录》 #5).
func (s *Service) Login(ctx context.Context, cred Credentials, remember bool) (LoginResult, error) {
	if err := domain.ValidateLoginInput(cred.Username, cred.Password); err != nil {
		return LoginResult{}, err
	}
	user, err := s.auth.Authenticate(ctx, cred)
	if err != nil {
		return LoginResult{}, err
	}
	if err := domain.CheckLoginState(user.Status); err != nil {
		return LoginResult{}, err
	}
	csrfToken, err := s.sessions.Login(ctx, user.ID, user.SessionVersion, remember)
	if err != nil {
		return LoginResult{}, err
	}
	return LoginResult{User: user, CSRFToken: csrfToken}, nil
}

// Current returns the logged-in user and CSRF token, or ErrNotLoggedIn.
//
// The anonymous branch must NOT reuse ErrInvalidCredentials: that would render the
// login-failure detail 「用户名或密码错误。」 on an unauthenticated GET, while the
// contract's 401 example is 「请先登录。」 (errors.yaml Unauthenticated).
// The same detail applies to a stale session whose user is gone or no longer
// ACTIVE: those are "session invalid", not "login failed". Such a session is
// destroyed before the error is returned, so a client cannot keep replaying a
// cookie that would otherwise hit the user table on every request.
// It reads the session (user_id) then the user row so the response always carries
// current profile data (a rename must show immediately). session_version itself is
// enforced by platform/session middleware on every private request.
func (s *Service) Current(ctx context.Context) (LoginResult, error) {
	userID := s.sessions.UserID(ctx)
	if userID == "" {
		return LoginResult{}, domain.ErrNotLoggedIn
	}
	user, err := s.users.FindByID(ctx, userID)
	if err != nil {
		if errors.Is(err, domain.ErrUserNotFound) || errors.Is(err, domain.ErrInvalidCredentials) {
			return LoginResult{}, s.invalidateSession(ctx)
		}
		return LoginResult{}, err
	}
	if domain.CheckLoginState(user.Status) != nil {
		return LoginResult{}, s.invalidateSession(ctx)
	}
	return LoginResult{User: user, CSRFToken: s.sessions.CSRFToken(ctx)}, nil
}

// invalidateSession destroys a session whose backing user is gone or not ACTIVE,
// then reports it as unauthenticated (401 UNAUTHENTICATED / 请先登录。).
//
// The destroy is best-effort on purpose: the caller must still receive the
// contract 401 rather than an infrastructure error, and a failed delete is
// retried by the session store's expiry sweep instead of looping in the handler.
func (s *Service) invalidateSession(ctx context.Context) error {
	_ = s.sessions.Logout(ctx)
	return domain.ErrNotLoggedIn
}

// UserID returns the current session's user id ("" when anonymous). Sibling
// use cases (self password change) need the id without reloading the row.
func (s *Service) UserID(ctx context.Context) string { return s.sessions.UserID(ctx) }

// Logout destroys the session; it is idempotent (anonymous logout is a no-op).
func (s *Service) Logout(ctx context.Context) error { return s.sessions.Logout(ctx) }

// LoginResult is what the HTTP layer renders after a successful login.
type LoginResult struct {
	User      User
	CSRFToken string
}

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
