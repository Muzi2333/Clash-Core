//go:build android

package android

import (
	"fmt"
	"sync/atomic"

	"github.com/Muzi2333/clash-core/internal/platform"
)

var (
	// -1 表示尚未注入 VpnService fd；由 Kotlin VpnService.establish() 后调用 SetVpnFd 写入。
	vpnFd = atomic.Int64{}
	vpnMTU = atomic.Int64{}
)

func init() {
	vpnFd.Store(-1)
	vpnMTU.Store(0)
}

// SetVpnFd 保存 Android VpnService.Builder.establish() 返回的原始 fd 与 MTU。
// fd 由 Kotlin 侧在调用前完成 protect()，交由 Mihomo Tun 直接读写。
func SetVpnFd(fd, mtu int) {
	if fd < 0 {
		ClearVpnFd()
		return
	}
	vpnFd.Store(int64(fd))
	vpnMTU.Store(int64(mtu))
}

// ClearVpnFd 在 VPN 断开、服务停止或授权撤销时 clears fd，避免后续探测误报已连接。
func ClearVpnFd() {
	vpnFd.Store(-1)
	vpnMTU.Store(0)
}

// VpnFd 返回当前注入的 fd 与 MTU；fd < 0 表示未连接。
func VpnFd() (fd int, mtu int) {
	return int(vpnFd.Load()), int(vpnMTU.Load())
}

type androidTunAdapter struct{}

var tunAdapterInstance = &androidTunAdapter{}

func (*androidTunAdapter) Inspect(name string) platform.TunState {
	fd, _ := VpnFd()
	connected := fd >= 0
	return platform.TunState{
		Name:    name,
		Checked: true,
		Exists:  connected,
		Up:      connected,
		TUN:     connected,
	}
}

func (*androidTunAdapter) Probe() platform.TunProbe {
	fd, _ := VpnFd()
	if fd < 0 {
		return platform.TunProbe{
			Driver: true,
			Device: false,
			Usable: false,
			Error:  "等待 Android VpnService 授权并注入 tun fd",
		}
	}
	return platform.TunProbe{Driver: true, Device: true, Usable: true}
}

func (*androidTunAdapter) Repair() error {
	return fmt.Errorf("%w: Android TUN 必须由 VpnService.prepare() 用户授权后建立 fd", platform.ErrUnsupported)
}
