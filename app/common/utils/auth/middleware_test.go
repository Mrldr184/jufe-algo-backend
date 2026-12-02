package auth

import (
	"context"
	"errors"
	"fmt"
	nethttp "net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"cwxu-algo/app/common/permission"
	"cwxu-algo/app/common/utils/session"

	"github.com/alexedwards/scs/v2"
	kerrors "github.com/go-kratos/kratos/v2/errors"
	"github.com/go-kratos/kratos/v2/middleware"
	"github.com/redis/go-redis/v9"
)

// newSessionCtx 在测试用 scs 管理器（默认内存存储）中创建一个新会话上下文。
func newSessionCtx(t *testing.T, sm *scs.SessionManager, values map[string]any) context.Context {
	t.Helper()
	ctx, err := sm.Load(context.Background(), "")
	if err != nil {
		t.Fatalf("scs.Load: %v", err)
	}
	for k, v := range values {
		sm.Put(ctx, k, v)
	}
	return ctx
}

// loggedInValues 构造一个已登录用户的会话数据，tokenVersion 为登录时的 tv 快照。
func loggedInValues(userID int64, tokenVersion int) map[string]any {
	return map[string]any{
		session.KeyUserID:       userID,
		session.KeyUsername:     "alice",
		session.KeyName:         "爱丽丝",
		session.KeyRoleID:       permission.RoleCoach,
		session.KeyTokenVersion: tokenVersion,
	}
}

type fakeLookup struct {
	tv    int64
	found bool
	err   error
}

// TestSessionAuthMiddlewareMatrix 覆盖未登录、有效会话、改密/降级/删号吊销矩阵。
func TestSessionAuthMiddlewareMatrix(t *testing.T) {
	const userID int64 = 42
	tests := []struct {
		name          string
		values        map[string]any
		lookup        fakeLookup
		wantErrCode   int32 // 0 表示放行
		wantDestroyed bool
	}{
		{
			name:        "未登录",
			values:      nil,
			wantErrCode: 401,
		},
		{
			name:   "有效会话且从未吊销",
			values: loggedInValues(userID, 1),
			lookup: fakeLookup{found: false},
		},
		{
			name:   "有效会话且 tv 与 Redis 相等",
			values: loggedInValues(userID, 2),
			lookup: fakeLookup{tv: 2, found: true},
		},
		{
			name:   "重新登录后会话 tv 大于已吊销 tv",
			values: loggedInValues(userID, 5),
			lookup: fakeLookup{tv: 3, found: true},
		},
		{
			name:          "改密/降级后会话 tv 落后，秒级吊销",
			values:        loggedInValues(userID, 1),
			lookup:        fakeLookup{tv: 2, found: true},
			wantErrCode:   401,
			wantDestroyed: true,
		},
		{
			name:          "删号后 Redis 写入 -1，秒级吊销",
			values:        loggedInValues(userID, 1),
			lookup:        fakeLookup{tv: RevokedTokenVersion, found: true},
			wantErrCode:   401,
			wantDestroyed: true,
		},
		{
			name:        "Redis 读取失败时 fail-closed",
			values:      loggedInValues(userID, 1),
			lookup:      fakeLookup{err: errors.New("redis unavailable")},
			wantErrCode: 401,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sm := scs.New()
			ctx := newSessionCtx(t, sm, tt.values)
			lookup := tt.lookup
			mw := sessionAuthMiddleware(sm, func(context.Context, int64) (int64, bool, error) {
				return lookup.tv, lookup.found, lookup.err
			})

			nextCalled := false
			next := func(ctx context.Context, req any) (any, error) {
				nextCalled = true
				sess, err := FromContext(ctx)
				if err != nil {
					t.Fatalf("放行路径 FromContext 失败: %v", err)
				}
				if sess.UserID != userID {
					t.Fatalf("会话 UserID = %d, want %d", sess.UserID, userID)
				}
				if !sess.IsCoach() || sess.TokenVersion <= 0 {
					t.Fatalf("会话字段丢失: %+v", sess)
				}
				if req != "req" {
					t.Fatalf("下游请求参数被丢弃: %v", req)
				}
				return "ok", nil
			}

			out, err := mw(next)(ctx, "req")
			if tt.wantErrCode == 0 {
				if err != nil {
					t.Fatalf("期望放行，实际错误: %v", err)
				}
				if !nextCalled || out != "ok" {
					t.Fatalf("放行路径未调用下游: called=%v out=%v", nextCalled, out)
				}
				if sm.Status(ctx) == scs.Destroyed {
					t.Fatal("正常会话不应被销毁")
				}
				return
			}
			if err == nil {
				t.Fatal("期望返回 401 错误，实际为 nil")
			}
			if nextCalled {
				t.Fatal("拒绝路径不能调用下游")
			}
			if code := kerrors.FromError(err).Code; code != tt.wantErrCode {
				t.Fatalf("错误码 = %d, want %d (err=%v)", code, tt.wantErrCode, err)
			}
			if got := sm.Status(ctx) == scs.Destroyed; got != tt.wantDestroyed {
				t.Fatalf("会话 Destroyed = %v, want %v", got, tt.wantDestroyed)
			}
		})
	}
}

// TestLoadAndSaveFeedsMiddleware 验证 scs.LoadAndSave(HTTP Filter) 与 Kratos 中间件的真实装配：
// Cookie 中的会话令牌必须能被 SessionAuthMiddleware 读到。
func TestLoadAndSaveFeedsMiddleware(t *testing.T) {
	const userID int64 = 7
	sm := scs.New()
	sm.Cookie.Name = "juxfe_test_sid"

	baseCtx := newSessionCtx(t, sm, loggedInValues(userID, 1))
	token, _, err := sm.Commit(baseCtx)
	if err != nil {
		t.Fatalf("scs.Commit: %v", err)
	}

	mw := sessionAuthMiddleware(sm, func(context.Context, int64) (int64, bool, error) {
		return 0, false, nil
	})
	handler := middleware.Chain(mw)(func(ctx context.Context, req any) (any, error) {
		return FromContext(ctx)
	})

	h := sm.LoadAndSave(nethttp.HandlerFunc(func(w nethttp.ResponseWriter, r *nethttp.Request) {
		out, callErr := handler(r.Context(), nil)
		if callErr != nil {
			e := kerrors.FromError(callErr)
			w.WriteHeader(int(e.Code))
			return
		}
		sess := out.(*Session)
		w.Header().Set("X-User-Id", strconv.FormatInt(sess.UserID, 10))
		w.WriteHeader(nethttp.StatusOK)
	}))

	// 带有效 Cookie：200 且上下文拿到正确 userId
	req := httptest.NewRequest(nethttp.MethodGet, "/v1/user/auth/me", nil)
	req.AddCookie(&nethttp.Cookie{Name: sm.Cookie.Name, Value: token})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != nethttp.StatusOK {
		t.Fatalf("已登录请求状态码 = %d, want 200", rec.Code)
	}
	if got := rec.Header().Get("X-User-Id"); got != fmt.Sprintf("%d", userID) {
		t.Fatalf("X-User-Id = %q, want %d", got, userID)
	}

	// 不带 Cookie：401
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(nethttp.MethodGet, "/v1/user/auth/me", nil))
	if rec.Code != nethttp.StatusUnauthorized {
		t.Fatalf("匿名请求状态码 = %d, want 401", rec.Code)
	}
}

func TestTokenVersionKey(t *testing.T) {
	cases := map[int64]string{
		1:                "auth:tv:1",
		42:               "auth:tv:42",
		9007199254740991: "auth:tv:9007199254740991",
	}
	for userID, want := range cases {
		if got := TokenVersionKey(userID); got != want {
			t.Fatalf("TokenVersionKey(%d) = %q, want %q", userID, got, want)
		}
	}
	if TokenVersionTTL < session.Lifetime {
		t.Fatalf("TokenVersionTTL(%v) 必须覆盖会话绝对有效期(%v)", TokenVersionTTL, session.Lifetime)
	}
}

func TestRevokeUserSessionsValidation(t *testing.T) {
	if err := RevokeUserSessions(context.Background(), nil, 1, 2); !errors.Is(err, ErrNilRedisClient) {
		t.Fatalf("nil rdb 应返回 ErrNilRedisClient, got %v", err)
	}
	if err := RevokeUserSessions(context.Background(), nil, 0, 2); err == nil {
		t.Fatal("userID=0 应返回参数错误")
	}
	if err := RevokeUserSessions(context.Background(), nil, -3, -1); err == nil {
		t.Fatal("userID 为负应返回参数错误")
	}
}

// TestRevokeUserSessionsRedisUnavailable 验证 Redis 不可达时错误向上返回（调用方需记日志并告警）。
func TestRevokeUserSessionsRedisUnavailable(t *testing.T) {
	rdb := redis.NewClient(&redis.Options{
		Addr:        "127.0.0.1:1",
		DialTimeout: 50 * time.Millisecond,
		MaxRetries:  -1,
	})
	defer func() { _ = rdb.Close() }()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := RevokeUserSessions(ctx, rdb, 42, int(RevokedTokenVersion)); err == nil {
		t.Fatal("Redis 不可达时应返回错误")
	}
}
