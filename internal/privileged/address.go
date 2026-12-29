package privileged

import (
	"net"
	"strings"
)

// DefaultHelperAddr 是 Windows 上提权 helper 监听的回环 TCP 端点。
// 仅限本机回环，保持特权接口不对外可达。
const DefaultHelperAddr = "127.0.0.1:17891"

// HelperTCPAddress 把配置的地址规整为可用于 Dial 的 TCP 地址。
// 空值、命名管道路径（\\...）或非 host:port 形式的遗留值都回退到回环默认值，
// 避免配置错误导致连到非法网络。
func HelperTCPAddress(socketPath string) string {
	value := strings.TrimSpace(socketPath)
	if value == "" || strings.HasPrefix(value, `\\`) {
		return DefaultHelperAddr
	}
	if host, port, err := net.SplitHostPort(value); err == nil && host != "" && port != "" {
		return value
	}
	return DefaultHelperAddr
}

// UnixSocketPath 报告配置值是否为本地路径（遗留 Unix socket 路径）而非 TCP 地址。
// W3c 的 helper 默认回环 TCP；该判定只用于兼容旧部署/测试里的路径形态。
func UnixSocketPath(socketPath string) bool {
	value := strings.TrimSpace(socketPath)
	if value == "" || strings.HasPrefix(value, `\\`) {
		return false
	}
	if strings.ContainsAny(value, `/\`) {
		_, _, err := net.SplitHostPort(value)
		return err != nil
	}
	return false
}
