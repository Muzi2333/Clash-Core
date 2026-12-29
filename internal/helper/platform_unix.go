//go:build !windows

package helper

import (
	"os"
	"syscall"
)

// fileUIDGID 从 os.FileInfo 提取 uid/gid（Unix 用 syscall.Stat_t；Windows 无）。
func fileUIDGID(info os.FileInfo) (int, int) {
	if stat, ok := info.Sys().(*syscall.Stat_t); ok {
		return int(stat.Uid), int(stat.Gid)
	}
	return -1, -1
}

// permissionError 识别 Unix 的 EPERM：进程存活但当前身份无权操作它。
func permissionError(err error) bool { return err == syscall.EPERM }

// processElevated 报告当前进程是否以 root 运行。
func processElevated() bool { return os.Geteuid() == 0 }
