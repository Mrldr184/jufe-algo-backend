package testutil

// 这些用例不需要 PostgreSQL：它们把「子进程启动」里与并发/端口有关的那部分契约放进
// backend job 的 -race 覆盖（integration job 目前不带 -race，见 t15 的评估）。

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestFreeAddrsAreDistinct(t *testing.T) {
	for round := 0; round < 100; round++ {
		addrs := FreeAddrs(t, 2)
		if addrs[0] == addrs[1] {
			t.Fatalf("round %d: duplicate loopback addrs %v", round, addrs)
		}
	}
}

func TestRetryStopsAtFirstSuccess(t *testing.T) {
	attempts := 0
	err := Retry(3, func(int) error {
		attempts++
		if attempts < 2 {
			return errors.New("bind: address already in use")
		}
		return nil
	})
	if err != nil {
		t.Fatalf("Retry = %v, want nil", err)
	}
	if attempts != 2 {
		t.Fatalf("attempts = %d, want 2（成功即停）", attempts)
	}
}

func TestRetryReportsLastError(t *testing.T) {
	attempts := 0
	err := Retry(3, func(attemptNo int) error {
		attempts++
		return fmt.Errorf("attempt %d failed", attemptNo)
	})
	if err == nil {
		t.Fatal("Retry = nil, want error")
	}
	if attempts != 3 {
		t.Fatalf("attempts = %d, want 3", attempts)
	}
	if !strings.Contains(err.Error(), "attempt 3 failed") {
		t.Fatalf("error must carry the last attempt's cause, got %v", err)
	}
}

func TestRetryRejectsNonPositiveAttempts(t *testing.T) {
	if err := Retry(0, func(int) error { return nil }); err == nil {
		t.Fatal("Retry(0) = nil, want error")
	}
}

// CappedBuffer 的契约是「子进程写、测试读」，并发读写必须无数据竞争（-race 下跑本用例）。
func TestCappedBufferAllowsConcurrentRead(t *testing.T) {
	buf := NewCappedBuffer(0)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 200; i++ {
			_, _ = buf.Write([]byte("serve: listening\n"))
		}
	}()
	for i := 0; i < 200; i++ {
		_ = buf.String()
	}
	<-done
	if got := buf.String(); !strings.Contains(got, "serve: listening") {
		t.Fatalf("buffer lost writes: %q", got)
	}
}

func TestCappedBufferTruncatesButReportsFullWrite(t *testing.T) {
	buf := NewCappedBuffer(8)
	written, err := buf.Write([]byte("0123456789abcdef"))
	if err != nil {
		t.Fatalf("Write: %v", err)
	}
	if written != 16 {
		t.Fatalf("Write reported %d bytes, want 16（io.Writer 要报原始长度）", written)
	}
	if got := buf.String(); got != "01234567" {
		t.Fatalf("buffer = %q, want the first 8 bytes", got)
	}
	if _, err := buf.Write([]byte("more")); err != nil {
		t.Fatalf("Write after cap: %v", err)
	}
	if got := buf.String(); got != "01234567" {
		t.Fatalf("buffer grew past the cap: %q", got)
	}
}
