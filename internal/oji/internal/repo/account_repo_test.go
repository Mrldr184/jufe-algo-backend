package repo

// D1（I-169）：重复绑定必须映射成契约的 409 ALREADY_EXISTS，不能把数据库唯一冲突
// 当未知错误漏成 500。预检只能覆盖串行重复；并发下由 23505 兜底，因此映射函数是
// 接口契约的一部分，单独锁定。

import (
	"errors"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"

	"jufe-algo/internal/platform/problem"
)

func TestMapBindingWriteErrorMapsUniqueViolationsTo409(t *testing.T) {
	cases := []struct {
		name       string
		err        error
		wantCode   problem.Code
		wantStatus int
	}{
		{
			name: "user platform constraint by name",
			err: &pgconn.PgError{
				Code: "23505", ConstraintName: "uq_platform_accounts_user_platform",
				Message: "duplicate key value violates unique constraint \"uq_platform_accounts_user_platform\"",
			},
			wantCode: problem.AlreadyExists, wantStatus: 409,
		},
		{
			name: "user platform constraint by message only",
			err: &pgconn.PgError{
				Code:    "23505",
				Message: "duplicate key value violates unique constraint \"uq_platform_accounts_user_platform\"",
			},
			wantCode: problem.AlreadyExists, wantStatus: 409,
		},
		{
			name: "platform username constraint",
			err: &pgconn.PgError{
				Code: "23505", ConstraintName: "uq_platform_accounts_platform_username",
				Message: "duplicate key value violates unique constraint \"uq_platform_accounts_platform_username\"",
			},
			wantCode: problem.AlreadyExists, wantStatus: 409,
		},
		{
			name:     "unknown unique violation still 409",
			err:      &pgconn.PgError{Code: "23505", Message: "duplicate key value violates unique constraint"},
			wantCode: problem.AlreadyExists, wantStatus: 409,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mapped := mapBindingWriteError(tc.err)
			payload := problem.FromError(mapped)
			if payload.Status != tc.wantStatus || payload.Code != tc.wantCode {
				t.Fatalf("mapped error = %d/%s（%v），want %d/%s",
					payload.Status, payload.Code, mapped, tc.wantStatus, tc.wantCode)
			}
		})
	}
}

func TestMapBindingWriteErrorLeavesOtherErrorsAlone(t *testing.T) {
	plain := errors.New("connection reset")
	if got := mapBindingWriteError(plain); got != plain {
		t.Fatalf("non-pg error was rewritten: %v", got)
	}
	other := &pgconn.PgError{Code: "23503", Message: "foreign key violation"}
	if got := mapBindingWriteError(other); got != other {
		t.Fatalf("non-23505 pg error was rewritten: %v", got)
	}
}
