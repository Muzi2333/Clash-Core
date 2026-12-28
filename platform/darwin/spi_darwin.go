//go:build darwin

// macOS 的 SPI 最小实现：进程与文件访问复用 platformunix，TUN / 系统代理为占位
// （macOS 交付暂缓，见 docs/05 §2；能力矩阵中已声明 tun / hostProxyEnvironment，
// 待 macOS 阶段补全 networksetup / utun 实现）。
package darwin

import (
	"os"

	"github.com/Muzi2333/clash-core/internal/platform"
)

// tunAdapter 是 macOS 的最小占位：只做只读检查，不创建/修复设备。
type tunAdapter struct{}

func newTunAdapter() platform.TunAdapter { return &tunAdapter{} }

// Inspect 在 macOS 上暂不支持（返回未检查状态）。
func (t *tunAdapter) Inspect(name string) platform.TunState {
	return platform.TunState{Name: name, Reason: "not-implemented-on-darwin"}
}

// Probe 报告 utun 能力未实现。
func (t *tunAdapter) Probe() platform.TunProbe {
	return platform.TunProbe{Error: "TUN 探测在 macOS 上尚未实现"}
}

// Repair 在 macOS 上无对应操作。
func (t *tunAdapter) Repair() error { return platform.ErrUnsupported }

// proxyAdapter 是 macOS 的最小占位（真实实现用 networksetup，待 macOS 阶段）。
type proxyAdapter struct{}

func newProxyAdapter() platform.ProxyAdapter { return proxyAdapter{} }

func (proxyAdapter) Supported() bool { return false }

func (proxyAdapter) Apply(platform.ProxySettings, platform.ProxyApplyOptions) ([]string, error) {
	return nil, platform.ErrUnsupported
}

func (proxyAdapter) Status() (platform.ProxyStatus, error) {
	return platform.ProxyStatus{}, platform.ErrUnsupported
}

// 供编译期确认 os 包被使用（保留给后续实现读取 home/环境）。
var _ = os.Getenv
