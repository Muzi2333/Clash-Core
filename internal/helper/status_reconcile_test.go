package helper

import (
	"context"
	"net"
	"os"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"github.com/Muzi2333/clash-core/internal/platform"
)

// fakeProcess 是 platform.ProcessManager 的最小桩：只回答指定 PID 的可执行路径。
type fakeProcess struct {
	pid   int
	exe   string
	probe int
}

func (p *fakeProcess) List(context.Context) ([]platform.ProcessInfo, error) { return nil, nil }
func (p *fakeProcess) Signal(pid int, sig platform.Signal) error {
	if pid != p.pid {
		return syscall.ESRCH
	}
	if sig == platform.SignalProbe {
		p.probe++
	}
	return nil
}
func (p *fakeProcess) ExecutablePath(pid int) (string, error) {
	if pid != p.pid {
		return "", syscall.ESRCH
	}
	return p.exe, nil
}
func (p *fakeProcess) DetachAttr() *syscall.SysProcAttr { return nil }

func TestReconcileBootstrapStaleReady(t *testing.T) {
	h := newTestServer(t, platform.Windows, nil, nil)
	h.setBootstrap(map[string]any{"state": "ready", "mode": "managed", "message": "Manager 托管 Mihomo Core 已运行", "progress": 100, "pid": 4242})

	// 托管进程已退出：快照必须纠正为 error，不再谎报"已运行"。
	snapshot := h.reconcileBootstrap(nil, "managed")
	if snapshot["state"] != "error" {
		t.Fatalf("期望 state=error，实际 %v", snapshot["state"])
	}
	if strings.Contains(snapshot["message"].(string), "已运行") {
		t.Fatalf("陈旧的成功文案未被替换: %v", snapshot["message"])
	}
	if _, exists := snapshot["pid"]; exists {
		t.Fatal("失败快照不应保留旧 pid")
	}

	// 托管进程仍存活：快照保持 ready。
	h.setBootstrap(map[string]any{"state": "ready", "mode": "managed", "message": "Manager 托管 Mihomo Core 已运行", "progress": 100, "pid": 4242})
	alive := &processInfo{PID: 4242, Managed: true}
	if got := h.reconcileBootstrap(alive, "managed"); got["state"] != "ready" || got["pid"] != 4242 {
		t.Fatalf("存活进程不应改写 ready 快照: %v", got)
	}
}

func TestEmbeddedKernelStatusUsesInProcessState(t *testing.T) {
	kernel := &fakeKernelControl{running: true}
	h := newEmbeddedKernelServer(t, kernel)
	h.setBootstrap(map[string]any{"state": "stopped", "mode": "embedded", "progress": 0})

	status, err := h.systemStatus(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if status["running"] != true || status["managedRunning"] != true {
		t.Fatalf("嵌入式内核运行时应报告 running=true: %v", status)
	}
	bootstrap, ok := status["bootstrap"].(map[string]any)
	if !ok || bootstrap["state"] != "ready" || bootstrap["mode"] != "embedded" {
		t.Fatalf("嵌入式运行状态应覆盖陈旧快照: %v", status["bootstrap"])
	}
	if status["canRestartService"] != true {
		t.Fatalf("嵌入式运行时应允许重启: %v", status)
	}
	if status["portConflict"] != nil {
		t.Fatalf("嵌入式内核不应通过独立监听探测报告端口冲突: %v", status["portConflict"])
	}
	if status["effectiveMode"] != "managed" {
		t.Fatalf("嵌入式内核运行时 effectiveMode 应为 managed，而不是外部程序: %v", status["effectiveMode"])
	}
}

func TestEmbeddedKernelStoppedStatusIsNotExternal(t *testing.T) {
	kernel := &fakeKernelControl{running: false}
	h := newEmbeddedKernelServer(t, kernel)
	h.setBootstrap(map[string]any{"state": "ready", "mode": "embedded", "progress": 100})

	status, err := h.systemStatus(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if status["running"] != false || status["managedRunning"] != false {
		t.Fatalf("嵌入式内核停止时应报告 running=false: %v", status)
	}
	bootstrap, ok := status["bootstrap"].(map[string]any)
	if !ok || bootstrap["state"] != "stopped" || bootstrap["mode"] != "embedded" {
		t.Fatalf("嵌入式停止状态应纠正陈旧 ready: %v", status["bootstrap"])
	}
	if status["effectiveMode"] != "stopped" {
		t.Fatalf("嵌入式内核停止时 effectiveMode 应为 stopped: %v", status["effectiveMode"])
	}
}

func TestSystemStatusReportsStaleBootstrap(t *testing.T) {
	h := newTestServer(t, platform.Windows, nil, nil)
	h.setBootstrap(map[string]any{"state": "ready", "mode": "managed", "message": "Manager 托管 Mihomo Core 已运行", "progress": 100, "pid": 4242})

	status, err := h.systemStatus(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if status["running"] != false || status["managedRunning"] != false {
		t.Fatalf("期望 running/managedRunning=false，实际 %v / %v", status["running"], status["managedRunning"])
	}
	bootstrap, ok := status["bootstrap"].(map[string]any)
	if !ok || bootstrap["state"] != "error" {
		t.Fatalf("期望 bootstrap.state=error，实际 %v", status["bootstrap"])
	}
}

// 托管内核存活时，端口正被自己监听；systemStatus 不得把它误报成外部占用。
func TestSystemStatusIgnoresSelfPortWhenManagedRunning(t *testing.T) {
	h := newTestServer(t, platform.Windows, nil, nil)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	port := listener.Addr().(*net.TCPAddr).Port
	pid := os.Getpid()
	content := "mixed-port: 7890\nexternal-controller: 127.0.0.1:" + strconv.Itoa(port) + "\nsecret: \"test\"\n"
	if err := os.WriteFile(h.config.managedConfig, []byte(content), 0o640); err != nil {
		t.Fatal(err)
	}
	// 让 managedProcess 认为「托管内核仍在运行」：PID 文件 + 可执行路径一致。
	if err := os.MkdirAll(h.config.managedConfigDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(h.config.managedCore, []byte("fake"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(h.config.managedPID, []byte(strconv.Itoa(pid)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	h.process = &fakeProcess{pid: pid, exe: h.config.managedCore}
	if h.managedProcess() == nil {
		t.Fatal("期望 managedProcess 识别为运行中")
	}

	status, err := h.systemStatus(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if status["portConflict"] != nil {
		t.Fatalf("托管内核运行时不应报告 portConflict: %v", status["portConflict"])
	}
	if h.managedPortConflict() != nil {
		t.Fatal("托管内核运行时 managedPortConflict 应为 nil")
	}
	if diagnostics := h.tunDiagnostics(); diagnostics["portConflict"] != nil {
		t.Fatalf("托管内核运行时 TUN 诊断不应含 portConflict: %v", diagnostics["portConflict"])
	}
}

func TestManagedPortConflictAndTunDiagnostics(t *testing.T) {
	h := newTestServer(t, platform.Windows, &fakeTun{probe: platform.TunProbe{Device: true, Driver: true, Usable: true}}, nil)
	if h.managedPortConflict() != nil {
		t.Fatal("空闲端口不应报告冲突")
	}

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	port := listener.Addr().(*net.TCPAddr).Port

	content := "mixed-port: 7890\nexternal-controller: 127.0.0.1:" + strconv.Itoa(port) + "\nsecret: \"test\"\n"
	if err := os.WriteFile(h.config.managedConfig, []byte(content), 0o640); err != nil {
		t.Fatal(err)
	}
	conflict := h.managedPortConflict()
	if conflict == nil || !strings.Contains(conflict.Error(), "端口占用") {
		t.Fatalf("期望端口冲突诊断，实际 %v (raw=%v)", conflict, h.checkManagedPorts())
	}

	diagnostics := h.tunDiagnostics()
	capability, _ := diagnostics["capability"].(map[string]any)
	if capability["reason"] != "port-conflict" {
		t.Fatalf("期望 reason=port-conflict，实际 %v", capability["reason"])
	}
	if capability["supported"] != false {
		t.Fatalf("端口冲突时不应允许启用 TUN，实际 %v", capability["supported"])
	}
	if diagnostics["portConflict"] == nil {
		t.Fatal("诊断信息应包含 portConflict 详情")
	}
}
