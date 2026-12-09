//go:build integration && windows

package e2e_test

// Windows 没有可投递的 SIGTERM（Go 的 os.Process.Signal 只支持 Kill）。I-26 定的口径是
// CTRL_BREAK_EVENT：signal.NotifyContext 的列表里有 os.Interrupt，语义与 SIGTERM 等价。
//
// 前提是子进程在**自己的进程组**里（CREATE_NEW_PROCESS_GROUP），否则
// GenerateConsoleCtrlEvent(CTRL_BREAK_EVENT, pid) 找不到该组，或者会连测试进程一起打断。

import (
	"fmt"
	"os/exec"
	"syscall"
	"testing"
)

var (
	kernel32                     = syscall.NewLazyDLL("kernel32.dll")
	procGenerateConsoleCtrlEvent = kernel32.NewProc("GenerateConsoleCtrlEvent")
)

// prepareGracefulStop 把 serve 放进独立进程组，让 CTRL_BREAK 只打到它。
func prepareGracefulStop(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP}
}

// sendGracefulStop 向 serve 的进程组投递 CTRL_BREAK_EVENT。
func sendGracefulStop(t *testing.T, cmd *exec.Cmd) error {
	t.Helper()
	if cmd.Process == nil {
		return fmt.Errorf("serve 进程尚未启动")
	}
	ret, _, err := procGenerateConsoleCtrlEvent.Call(
		uintptr(syscall.CTRL_BREAK_EVENT), uintptr(cmd.Process.Pid))
	if ret == 0 {
		return fmt.Errorf("GenerateConsoleCtrlEvent(CTRL_BREAK_EVENT, pid=%d): %w", cmd.Process.Pid, err)
	}
	return nil
}
