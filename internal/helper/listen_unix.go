//go:build !windows

package helper

import (
	"errors"
	"net"
	"os"
	"path/filepath"

	"github.com/Muzi2333/clash-core/internal/platform"
)

// DefaultHelperAddress 返回当前平台的 helper 默认监听地址：
// Unix（fnOS / Linux / macOS）为 RuntimeDir 下的 Unix domain socket。
func DefaultHelperAddress(adapter platform.Adapter) string {
	if v := platform.EnvOr("PRIV_SOCKET_PATH", ""); v != "" {
		return v
	}
	return filepath.Join(adapter.Paths().RuntimeDir, "clash-core-priv.sock")
}

// Listen 按平台监听 helper 本地地址，返回监听器与退出清理函数。
func Listen(address string) (net.Listener, func(), error) { return listenHelper(address) }

// RequirePrivilege 校验 helper 所需的运行权限（Unix: root；Windows: UAC 提升）。
func RequirePrivilege() error { return requirePrivilege() }

// listenHelper 在 Unix domain socket 上绑定特权 API（fnOS / Linux / Docker）。
// 目录不存在时自动创建；socket 权限固定为 0660；调用方必须在退出时执行 cleanup。
func listenHelper(socketPath string) (net.Listener, func(), error) {
	if err := os.MkdirAll(filepath.Dir(socketPath), 0o750); err != nil {
		return nil, nil, err
	}
	if err := removeSocket(socketPath); err != nil {
		return nil, nil, err
	}
	listener, err := net.Listen("unix", socketPath)
	if err != nil {
		return nil, nil, err
	}
	cleanup := func() { _ = os.Remove(socketPath) }
	if err = os.Chmod(socketPath, 0o660); err != nil {
		_ = listener.Close()
		_ = os.Remove(socketPath)
		return nil, nil, err
	}
	return listener, cleanup, nil
}

// requirePrivilege 在 Unix 上强制 root 运行；开发调试可通过
// CLASH_HELPER_ALLOW_NON_ROOT=1 跳过。
func requirePrivilege() error {
	if os.Geteuid() != 0 && os.Getenv(nonRootEnv) != "1" {
		return errors.New("clash-core helper 必须以 root 运行（开发调试可设 CLASH_HELPER_ALLOW_NON_ROOT=1）")
	}
	return nil
}
