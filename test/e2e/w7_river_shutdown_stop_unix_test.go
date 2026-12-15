//go:build integration && !windows

package e2e_test

// Unix 停机口径：SIGTERM（systemd KillSignal=SIGTERM，见 《本地跑起来》 / 《代码怎么组织》）。

import (
	"os/exec"
	"syscall"
	"testing"
)

// prepareGracefulStop 在 Unix 上无需准备：信号直接投递给子进程。
func prepareGracefulStop(cmd *exec.Cmd) {}

// sendGracefulStop 投递 SIGTERM。
func sendGracefulStop(t *testing.T, cmd *exec.Cmd) error {
	t.Helper()
	return cmd.Process.Signal(syscall.SIGTERM)
}
