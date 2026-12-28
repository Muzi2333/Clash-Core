//go:build windows

package windows

import (
	"context"
	"os"
	"testing"

	"github.com/Muzi2333/clash-core/internal/platform"
	"github.com/Muzi2333/clash-core/pkg/api"
)

func TestCapabilitiesMatchMatrix(t *testing.T) {
	a := &adapter{}
	if got, want := a.Capabilities(), platform.CapabilityMatrix[platform.Windows]; got != want {
		t.Fatalf("Windows 能力矩阵与 CapabilityMatrix 不一致：\n got=%+v\nwant=%+v", got, want)
	}
	if a.Tun() == nil || a.Proxy() == nil || a.Process() == nil || a.Fs() == nil {
		t.Fatal("Windows 应提供完整 SPI 子接口")
	}
}

func TestElevationReflectsToken(t *testing.T) {
	e := (&adapter{}).Elevation()
	if e.Level != platform.ElevationOptional {
		t.Fatalf("Windows 特权等级应为 optional，实际 %q", e.Level)
	}
	if e.Elevated {
		t.Log("当前测试进程已提权")
	}
}

func TestProcessSignalAndList(t *testing.T) {
	pm := (&adapter{}).Process()
	if pm.DetachAttr() == nil || pm.DetachAttr().CreationFlags == 0 {
		t.Fatal("DetachAttr 应返回 CREATE_NEW_PROCESS_GROUP")
	}
	if err := pm.Signal(os.Getpid(), platform.SignalProbe); err != nil {
		t.Fatalf("探测自身进程应成功：%v", err)
	}
	items, err := pm.List(context.Background())
	if err != nil {
		t.Fatalf("List 失败：%v", err)
	}
	t.Logf("发现内核进程数：%d", len(items))
}

func TestFsWritable(t *testing.T) {
	dir := t.TempDir()
	if !(&adapter{}).Fs().Writable(dir) {
		t.Fatal("临时目录应可写")
	}
}

func TestTunInspectValidation(t *testing.T) {
	tun := (&adapter{}).Tun()
	state := tun.Inspect("../bad")
	if state.Checked {
		t.Fatalf("非法接口名不应被检查：%+v", state)
	}
	if state.Reason != "invalid-interface-name" {
		t.Fatalf("原因应为 invalid-interface-name，实际 %q", state.Reason)
	}
	_ = tun.Probe()
	if err := tun.Repair(); err != platform.ErrUnsupported {
		t.Fatalf("Windows 的 TUN Repair 应返回 ErrUnsupported，实际 %v", err)
	}
}

func TestProxyStatus(t *testing.T) {
	p := (&adapter{}).Proxy()
	if !p.Supported() {
		t.Fatal("Windows 应声明支持系统代理")
	}
	status, err := p.Status()
	if err != nil {
		t.Fatalf("读取系统代理状态失败：%v", err)
	}
	if len(status.Files) != 1 || status.Files[0].Path != `HKCU\Software\Microsoft\Windows\CurrentVersion\Internet Settings` {
		t.Fatalf("系统代理状态结构不符：%+v", status)
	}
}

// 编译期确保接口实现稳定（避免方法签名漂移）。
var (
	_ platform.Adapter        = (*adapter)(nil)
	_ api.Capabilities        = api.Capabilities{}
	_ platform.ProcessManager = platform.ProcessManager(nil)
	_ platform.ProxyAdapter   = platform.ProxyAdapter(nil)
)
