//go:build windows

package helper

import (
	"errors"
	"net"
	"os"

	"golang.org/x/sys/windows"

	"github.com/Muzi2333/clash-core/internal/platform"
	"github.com/Muzi2333/clash-core/internal/privileged"
)

// DefaultHelperAddress 返回当前平台的 helper 默认监听地址：
// Windows 仅支持本机回环 TCP（127.0.0.1:17891）。
func DefaultHelperAddress(adapter platform.Adapter) string {
	if v := platform.EnvOr("PRIV_SOCKET_PATH", ""); v != "" {
		return privileged.HelperTCPAddress(v)
	}
	return privileged.DefaultHelperAddr
}

// Listen 按平台监听 helper 本地地址，返回监听器与退出清理函数。
func Listen(address string) (net.Listener, func(), error) { return listenHelper(address) }

// RequirePrivilege 校验 helper 所需的运行权限（Unix: root；Windows: UAC 提升）。
func RequirePrivilege() error { return requirePrivilege() }

// listenHelper 在 Windows 上绑定回环 TCP。仅本机可达；UAC 提权由外层
// launcher 负责（TUN 与系统级代理写入需要管理员权限）。
func listenHelper(socketPath string) (net.Listener, func(), error) {
	listener, err := net.Listen("tcp", privileged.HelperTCPAddress(socketPath))
	if err != nil {
		return nil, nil, err
	}
	return listener, func() {}, nil
}

// requirePrivilege 检查当前令牌是否已通过 UAC 提升；
// CLASH_HELPER_ALLOW_NON_ROOT=1 保留与 Unix 一致的开发逃生口。
func requirePrivilege() error {
	if os.Getenv(nonRootEnv) == "1" {
		return nil
	}
	if !windows.GetCurrentProcessToken().IsElevated() {
		return errors.New("clash-core helper 必须以管理员身份运行（UAC 已提升）；开发调试可设 CLASH_HELPER_ALLOW_NON_ROOT=1 跳过")
	}
	return nil
}
