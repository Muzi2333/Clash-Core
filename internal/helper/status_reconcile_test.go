package helper

import (
	"context"
	"net"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/Muzi2333/clash-core/internal/platform"
)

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
