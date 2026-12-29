//go:build windows

package privileged

import (
	"context"
	"net"
	"strings"
	"time"
)

// dialHelper 在 Windows 上连接 helper：
//   - 形如 host:port（或空 / 命名管道）的配置按回环 TCP 处理（W3c 起的默认形态）；
//   - 遗留的 Unix domain socket 路径（含路径分隔符且不是 host:port）仍按 unix 拨号，
//     以兼容 Win10+ AF_UNIX 上的旧部署与既有测试。
func dialHelper(ctx context.Context, socketPath string) (net.Conn, error) {
	value := strings.TrimSpace(socketPath)
	if UnixSocketPath(value) {
		return (&net.Dialer{Timeout: 3 * time.Second}).DialContext(ctx, "unix", value)
	}
	return (&net.Dialer{Timeout: 3 * time.Second}).DialContext(ctx, "tcp", HelperTCPAddress(value))
}
