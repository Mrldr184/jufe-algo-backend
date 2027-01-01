package app_test

import (
	"context"
	"errors"
	"testing"

	"jufe-algo/internal/iam/app"
	"jufe-algo/internal/iam/internal/domain"
	"jufe-algo/internal/platform/problem"
)

// fakeUsers is the repo port double.
type fakeUsers struct {
	byName map[string]domain.User
	byID   map[string]domain.User
	err    error
}

func (f *fakeUsers) FindForLogin(ctx context.Context, username string) (domain.User, error) {
	if f.err != nil {
		return domain.User{}, f.err
	}
	user, ok := f.byName[username]
	if !ok {
		return domain.User{}, domain.ErrInvalidCredentials
	}
	return user, nil
}

func (f *fakeUsers) FindByID(ctx context.Context, userID string) (domain.User, error) {
	if f.err != nil {
		return domain.User{}, f.err
	}
	user, ok := f.byID[userID]
	if !ok {
		return domain.User{}, domain.ErrInvalidCredentials
	}
	return user, nil
}

// fakeSession records what the use case did to the session.
type fakeSession struct {
	userID        string
	csrf          string
	loginFor      string
	loginVer      int
	loginRemember bool
	logoutHit     bool
}

func (f *fakeSession) UserID(ctx context.Context) string { return f.userID }

func (f *fakeSession) CSRFToken(ctx context.Context) string { return f.csrf }

func (f *fakeSession) Login(ctx context.Context, userID string, sessionVersion int, remember bool) (string, error) {
	f.loginFor, f.loginVer, f.loginRemember = userID, sessionVersion, remember
	f.userID, f.csrf = userID, "csrf-token-after-login"
	return f.csrf, nil
}

func (f *fakeSession) Logout(ctx context.Context) error {
	f.logoutHit = true
	f.userID, f.csrf = "", ""
	return nil
}

// okVerifier treats the literal hash "good" as a match.
func okVerifier(password, hash string) (bool, error) { return hash == "good" && password != "", nil }

func activeUser() domain.User {
	return domain.User{
		ID:             "0192f0c4-7a3b-7c4d-8e9f-0123456789ab",
		Username:       "jufe_admin",
		Name:           "管理员",
		Role:           domain.RoleAdmin,
		Status:         domain.StatusActive,
		PasswordHash:   "good",
		SessionVersion: 7,
	}
}

// newService wires the fakes around the password method.
func newService(users *fakeUsers, sessions *fakeSession) *app.Service {
	return app.NewService(users, app.NewPasswordAuthenticator(users, okVerifier), sessions)
}

// login is the call shape every test below uses.
func login(service *app.Service, username, password string, remember bool) (app.LoginResult, error) {
	return service.Login(context.Background(), app.Credentials{Username: username, Password: password}, remember)
}

// TestLoginSuccess starts a session and stamps the version.
func TestLoginSuccess(t *testing.T) {
	user := activeUser()
	sessions := &fakeSession{}
	service := newService(&fakeUsers{byName: map[string]domain.User{user.Username: user}}, sessions)

	result, err := login(service, user.Username, "any-password", true)
	if err != nil {
		t.Fatalf("login: %v", err)
	}
	if result.CSRFToken != "csrf-token-after-login" {
		t.Fatalf("csrf = %q", result.CSRFToken)
	}
	if sessions.loginFor != user.ID {
		t.Fatalf("session user = %q", sessions.loginFor)
	}
	if sessions.loginVer != user.SessionVersion {
		t.Fatalf("session_version = %d, want %d (compared on every private request)", sessions.loginVer, user.SessionVersion)
	}
}

// TestLoginWorksWithAnyAuthenticator proves the seam: the use case opens a
// session for whatever account the method proves, without knowing how.
func TestLoginWorksWithAnyAuthenticator(t *testing.T) {
	user := activeUser()
	sessions := &fakeSession{csrf: "stale"}
	method := authenticatorFunc(func(context.Context, app.Credentials) (app.User, error) { return user, nil })
	service := app.NewService(&fakeUsers{err: errors.New("profile lookup must not run at login")}, method, sessions)

	if _, err := login(service, "whoever", "whatever-pw", false); err != nil {
		t.Fatalf("login: %v", err)
	}
	if sessions.loginFor != user.ID || sessions.loginVer != user.SessionVersion {
		t.Fatalf("session stamped %q/%d, want %q/%d", sessions.loginFor, sessions.loginVer, user.ID, user.SessionVersion)
	}
	if sessions.loginRemember {
		t.Fatal("remember must default to false")
	}
}

// TestLoginRejectsInactiveAccountEvenWhenAuthenticated keeps the account-state
// rule in the use case: a proven identity that is not ACTIVE still gets the
// uniform credentials error and never reaches the session manager.
func TestLoginRejectsInactiveAccountEvenWhenAuthenticated(t *testing.T) {
	sessions := &fakeSession{}
	method := authenticatorFunc(func(context.Context, app.Credentials) (app.User, error) {
		return withStatus(activeUser(), domain.StatusDisabled), nil
	})
	service := app.NewService(&fakeUsers{}, method, sessions)

	_, err := login(service, "jufe_admin", "any-password", false)
	if code := problem.AsError(err).Code; code != problem.Unauthenticated {
		t.Fatalf("code = %s, want UNAUTHENTICATED", code)
	}
	if sessions.loginFor != "" {
		t.Fatal("a disabled account must not open a session")
	}
}

// authenticatorFunc adapts a function to Authenticator (test seam).
type authenticatorFunc func(context.Context, app.Credentials) (app.User, error)

func (f authenticatorFunc) Authenticate(ctx context.Context, cred app.Credentials) (app.User, error) {
	return f(ctx, cred)
}

// TestLoginFailuresAreIndistinguishable is the anti-enumeration assertion.
func TestLoginFailuresAreIndistinguishable(t *testing.T) {
	active := activeUser()
	cases := []struct {
		name  string
		user  domain.User
		found bool
	}{
		{"unknown user", domain.User{}, false},
		{"disabled", withStatus(active, domain.StatusDisabled), true},
		{"left", withStatus(active, domain.StatusLeft), true},
		{"graduated", withStatus(active, domain.StatusGraduated), true},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			users := &fakeUsers{byName: map[string]domain.User{}}
			if testCase.found {
				users.byName[active.Username] = testCase.user
			}
			service := newService(users, &fakeSession{})
			_, err := login(service, active.Username, "any-password", false)
			if err == nil {
				t.Fatal("expected failure")
			}
			if code := problem.AsError(err).Code; code != problem.Unauthenticated {
				t.Fatalf("code = %s, want UNAUTHENTICATED", code)
			}
		})
	}
}

// TestLoginWrongPassword is the timing-independent wrong-password branch.
func TestLoginWrongPassword(t *testing.T) {
	user := activeUser()
	user.PasswordHash = "different"
	service := newService(&fakeUsers{byName: map[string]domain.User{user.Username: user}}, &fakeSession{})
	_, err := login(service, user.Username, "any-password", false)
	if err == nil {
		t.Fatal("expected failure")
	}
	if code := problem.AsError(err).Code; code != problem.Unauthenticated {
		t.Fatalf("code = %s, want UNAUTHENTICATED", code)
	}
}

// TestLoginBadShapeFailsBeforeDatabase keeps malformed input off the repo.
func TestLoginBadShapeFailsBeforeDatabase(t *testing.T) {
	users := &fakeUsers{err: errors.New("repo must not be called")}
	service := newService(users, &fakeSession{})
	if _, err := login(service, "", "short", false); err == nil {
		t.Fatal("expected failure")
	}
}

// TestLoginRepoErrorIsInternal keeps infrastructure failures distinguishable
// server-side (500) rather than masking them as bad credentials.
func TestLoginRepoErrorIsInternal(t *testing.T) {
	users := &fakeUsers{err: errors.New("db down")}
	service := newService(users, &fakeSession{})
	_, err := login(service, "jufe_admin", "any-password", false)
	if err == nil {
		t.Fatal("expected failure")
	}
	if problem.AsError(err) != nil {
		t.Fatalf("infra error must stay a plain error (mapped to 500), got %v", err)
	}
}

// TestCurrentRequiresSession covers the anonymous GET branch (F13).
//
// The unauthenticated session must carry the contract detail 「请先登录。」, not the
// login-failure text: reusing ErrInvalidCredentials here was the F13 mismatch.
func TestCurrentRequiresSession(t *testing.T) {
	service := newService(&fakeUsers{}, &fakeSession{})
	_, err := service.Current(context.Background())
	if err == nil {
		t.Fatal("expected failure")
	}
	boundary := problem.AsError(err)
	if boundary == nil {
		t.Fatalf("anonymous Current must return a problem error, got %v", err)
	}
	if boundary.Code != problem.Unauthenticated {
		t.Fatalf("code = %s", boundary.Code)
	}
	if boundary.Detail != "请先登录。" {
		t.Fatalf("detail = %q, want 请先登录。 (F13 contract)", boundary.Detail)
	}
}

// TestCurrentInvalidatesGoneOrInactiveSession covers the stale-session branches:
// a user deleted after login or one that became non-ACTIVE must produce the
// unauthenticated detail 「请先登录。」 AND destroy the cookie session, so the
// client cannot keep replaying a cookie that would hit the user table each time.
func TestCurrentInvalidatesGoneOrInactiveSession(t *testing.T) {
	active := activeUser()
	disabled := withStatus(active, domain.StatusDisabled)
	cases := []struct {
		name     string
		users    *fakeUsers
		sessions *fakeSession
	}{
		{
			name:     "deleted user (ErrUserNotFound)",
			users:    &fakeUsers{err: domain.ErrUserNotFound},
			sessions: &fakeSession{userID: active.ID},
		},
		{
			name:     "missing row (ErrInvalidCredentials)",
			users:    &fakeUsers{byID: map[string]domain.User{}},
			sessions: &fakeSession{userID: active.ID},
		},
		{
			name:     "disabled user",
			users:    &fakeUsers{byID: map[string]domain.User{disabled.ID: disabled}},
			sessions: &fakeSession{userID: disabled.ID},
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			service := newService(testCase.users, testCase.sessions)
			_, err := service.Current(context.Background())
			boundary := problem.AsError(err)
			if boundary == nil {
				t.Fatalf("stale session must return a problem error, got %v", err)
			}
			if boundary.Code != problem.Unauthenticated || boundary.Detail != "请先登录。" {
				t.Fatalf("problem = %s/%q, want UNAUTHENTICATED/请先登录。", boundary.Code, boundary.Detail)
			}
			if !testCase.sessions.logoutHit {
				t.Fatal("stale session must be destroyed (Logout) to stop repeated user lookups")
			}
		})
	}
}

// TestCurrentReturnsFreshUserData proves GET re-reads the row (rename visible).
func TestCurrentReturnsFreshUserData(t *testing.T) {
	user := activeUser()
	user.Name = "改名后"
	sessions := &fakeSession{userID: user.ID, csrf: "csrf-existing"}
	service := newService(&fakeUsers{byID: map[string]domain.User{user.ID: user}}, sessions)

	result, err := service.Current(context.Background())
	if err != nil {
		t.Fatalf("current: %v", err)
	}
	if result.User.Name != "改名后" {
		t.Fatalf("name = %q", result.User.Name)
	}
	if result.CSRFToken != "csrf-existing" {
		t.Fatalf("csrf = %q", result.CSRFToken)
	}
}

// TestLogoutIsIdempotent covers DELETE (no session is not an error).
func TestLogoutIsIdempotent(t *testing.T) {
	sessions := &fakeSession{}
	service := newService(&fakeUsers{}, sessions)
	if err := service.Logout(context.Background()); err != nil {
		t.Fatalf("logout: %v", err)
	}
	if !sessions.logoutHit {
		t.Fatal("logout must reach the session manager")
	}
}

func withStatus(user domain.User, status string) domain.User {
	user.Status = status
	return user
}
