//go:build linux

package linux

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/Muzi2333/clash-core/internal/platform"
)

func TestCapabilitiesMatchMatrix(t *testing.T) {
	a := &adapter{}
	if got, want := a.Capabilities(), platform.CapabilityMatrix[platform.Linux]; got != want {
		t.Fatalf("Linux 能力矩阵与 CapabilityMatrix 不一致：\n got=%+v\nwant=%+v", got, want)
	}
	if a.Tun() == nil || a.Proxy() == nil || a.Process() == nil || a.Fs() == nil {
		t.Fatal("Linux 应提供完整 SPI 子接口")
	}
}

func TestFsWritableAndProcessProbe(t *testing.T) {
	a := &adapter{}
	if !a.Fs().Writable(t.TempDir()) {
		t.Fatal("临时目录应可写")
	}
	pm := a.Process()
	if pm.DetachAttr() == nil || !pm.DetachAttr().Setpgid {
		t.Fatal("DetachAttr 应设置 Setpgid")
	}
	if err := pm.Signal(os.Getpid(), platform.SignalProbe); err != nil {
		t.Fatalf("探测自身进程应成功：%v", err)
	}
	if _, err := pm.List(context.Background()); err != nil {
		t.Fatalf("List 失败：%v", err)
	}
}

func TestTunInspectInvalidName(t *testing.T) {
	state := (&adapter{}).Tun().Inspect("bad/name")
	if state.Checked || state.Reason != "invalid-interface-name" {
		t.Fatalf("非法接口名应被拒绝：%+v", state)
	}
	_ = (&adapter{}).Tun().Probe()
}

func TestProxyStatusReadsEtcTargets(t *testing.T) {
	status, err := (&adapter{}).Proxy().Status()
	if err != nil {
		t.Fatalf("Status 失败：%v", err)
	}
	if len(status.Files) != 3 {
		t.Fatalf("应读取 3 个 /etc 目标，实际 %d", len(status.Files))
	}
}

func TestProxyBlockRoundTrip(t *testing.T) {
	settings := platform.ProxySettings{
		Enabled: true, Port: 7890, NoProxy: "localhost,127.0.0.1",
		Targets: platform.ProxyTargets{Environment: true, Profile: true, Bashrc: true},
	}
	block := proxyBlock(settings, false)
	if !contains(block, "HTTP_PROXY=\"http://127.0.0.1:7890\"") {
		t.Fatalf("代理块缺少 HTTP_PROXY：%s", block)
	}
	stripped, err := stripProxyBlock("before\n" + block + "\nafter\n")
	if err != nil {
		t.Fatalf("stripProxyBlock 失败：%v", err)
	}
	if contains(stripped, "HTTP_PROXY") {
		t.Fatalf("未移除代理块：%q", stripped)
	}
	if !contains(stripped, "before") || !contains(stripped, "after") {
		t.Fatalf("误删了非托管内容：%q", stripped)
	}
}

func contains(haystack, needle string) bool {
	return len(haystack) >= len(needle) && (func() bool {
		for i := 0; i+len(needle) <= len(haystack); i++ {
			if haystack[i:i+len(needle)] == needle {
				return true
			}
		}
		return false
	})()
}

var _ = filepath.Join
