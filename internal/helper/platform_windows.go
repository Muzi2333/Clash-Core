//go:build windows

package helper

import (
	"errors"
	"os"
	"syscall"

	"golang.org/x/sys/windows"
)

// fileUIDGID 在 Windows 上是空操作：没有 uid/gid 归属需要保留。
func fileUIDGID(info os.FileInfo) (int, int) { return -1, -1 }

// permissionError 把 access denied 视为「进程仍存在，只是打不开」。
func permissionError(err error) bool {
	return errors.Is(err, windows.ERROR_ACCESS_DENIED) || errors.Is(err, syscall.Errno(5))
}

// processElevated 报告当前进程令牌是否已通过 UAC 提权。
func processElevated() bool {
	return windows.GetCurrentProcessToken().IsElevated()
}
