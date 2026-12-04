package data

import (
	"context"
	"errors"
	"testing"
)

// B6 回归：UpdateCacheDal 在 rdb 为 nil（单测/降级装配）时只跳过缓存删除，不能因空指针
// 让已提交的 DB 更新（如管理员重置密码）返回失败。
func TestUpdateCacheDal_NilClientSkipsCacheDelete(t *testing.T) {
	dbCalls := 0
	err := UpdateCacheDal(context.Background(), nil, "user:1:profile", func() error {
		dbCalls++
		return nil
	})
	if err != nil || dbCalls != 1 {
		t.Fatalf("err=%v dbCalls=%d, want nil/1", err, dbCalls)
	}

	wantErr := errors.New("db update failed")
	dbCalls = 0
	err = UpdateCacheDal(context.Background(), nil, "user:1:profile", func() error {
		dbCalls++
		return wantErr
	})
	if !errors.Is(err, wantErr) || dbCalls != 1 {
		t.Fatalf("err=%v dbCalls=%d, want %v/1", err, dbCalls, wantErr)
	}
}
