//go:build darwin

package darwin

import (
	"testing"

	"github.com/Muzi2333/clash-core/internal/platform"
)

func TestCapabilitiesMatchMatrix(t *testing.T) {
	a := &adapter{}
	if got, want := a.Capabilities(), platform.CapabilityMatrix[platform.MacOS]; got != want {
		t.Fatalf("macOS 能力矩阵与 CapabilityMatrix 不一致：\n got=%+v\nwant=%+v", got, want)
	}
	if a.Process() == nil || a.Fs() == nil {
		t.Fatal("macOS 应提供 Process/Fs 基础 SPI")
	}
}

func TestTunAndProxyAreStubs(t *testing.T) {
	if err := (&adapter{}).Tun().Repair(); err != platform.ErrUnsupported {
		t.Fatalf("darwin TUN Repair 应返回 ErrUnsupported，实际 %v", err)
	}
	if (&adapter{}).Proxy().Supported() {
		t.Fatal("darwin 系统代理尚未实现，应声明不支持")
	}
	if _, err := (&adapter{}).Proxy().Apply(platform.ProxySettings{}, platform.ProxyApplyOptions{}); err != platform.ErrUnsupported {
		t.Fatalf("darwin Proxy Apply 应返回 ErrUnsupported，实际 %v", err)
	}
}
