package helper

import (
	"context"
	"net"
	"strconv"
	"strings"
	"testing"

	"github.com/Muzi2333/clash-core/internal/platform"
)

const preflightTestConfig = `mixed-port: 7890
port: 7899
socks-port: 7898
redir-port: 7895
tproxy-port: 7896
allow-lan: false
external-controller: 127.0.0.1:9090
secret: "test-secret"
dns:
  enable: true
  listen: 127.0.0.1:1053
listeners:
  - name: agent-in
    type: mixed
    listen: 127.0.0.1
    port: 10080
    proxy: DIRECT
`

func TestConfiguredListenersWithDNS(t *testing.T) {
	items := configuredListenersWithDNS(preflightTestConfig)
	keys := map[string]bool{}
	for _, item := range items {
		keys[listenerConfigKey(item.label)] = true
	}
	for _, expected := range []string{"controller", "mixed", "http", "socks", "redir", "tproxy", "dns", "listener:agent-in"} {
		if !keys[expected] {
			t.Fatalf("预检缺少监听项 %s，实际 %v", expected, keys)
		}
	}
	if len(items) < 12 {
		t.Fatalf("应覆盖 TCP/UDP 两个协议，实际仅 %d 项", len(items))
	}
}

func TestPreflightDetectsOccupiedInboundPort(t *testing.T) {
	h := newTestServer(t, platform.Windows, nil, nil)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	port := portOf(ln.Addr().String())
	config := strings.Replace(preflightTestConfig, "mixed-port: 7890", "mixed-port: "+strconv.Itoa(port), 1)
	if err := atomicWrite(h.config.managedConfig, []byte(config), 0o640); err != nil {
		t.Fatal(err)
	}
	report, err := h.preflight(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, conflict := range report.Conflicts {
		if conflict.Key == "mixed" && conflict.Port == port {
			found = true
			if conflict.Occupant == nil || conflict.Occupant.Kind != "unknown" {
				t.Fatalf("无 PortInspector 的测试平台应标记 unknown，实际 %+v", conflict.Occupant)
			}
		}
	}
	if !found {
		t.Fatalf("未检出被占用的混合代理端口 %d，conflicts=%+v", port, report.Conflicts)
	}
	if report.Recommended != "reassign" {
		t.Fatalf("非代理占用应推荐 reassign，实际 %s", report.Recommended)
	}
	if report.EffectiveMode != "stopped" {
		t.Fatalf("无托管与可达外部内核时应为 stopped，实际 %s", report.EffectiveMode)
	}
}

func TestPreflightIgnoresListenersOwnedByRunningEmbeddedKernel(t *testing.T) {
	kernel := &fakeKernelControl{running: true}
	h := newEmbeddedKernelServer(t, kernel)
	config := "mixed-port: 7890\\nmode: rule\\nexternal-controller: 127.0.0.1:9090\\n"
	if err := atomicWrite(h.config.managedConfig, []byte(config), 0o640); err != nil {
		t.Fatal(err)
	}
	// The running embedded kernel's endpoint is already occupied by the real AAR
	// in some integration environments; the fake control is sufficient to verify
	// preflight treats its configured listeners as self-owned.
	report, err := h.preflight(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if report.EffectiveMode != "managed" || !report.ManagedRunning {
		t.Fatalf("embedded 内核运行应报告 managed，实际 mode=%s running=%v", report.EffectiveMode, report.ManagedRunning)
	}
	for _, conflict := range report.Conflicts {
		if conflict.Key == "controller" || conflict.Key == "mixed" {
			t.Fatalf("embedded 内核自有监听不应报告端口冲突: %+v", conflict)
		}
	}
}

func TestPreflightDecisionForExternalCore(t *testing.T) {
	report := &preflightReport{
		Conflicts: []preflightListener{{
			Key: "controller", Port: 9090, Status: "occupied",
			Occupant: &preflightOccupant{PID: 1234, Kind: "previous-client", Terminatable: true},
		}},
		ExternalController: &preflightProcess{PID: 1234, Kind: "previous-client", Controller: "http://127.0.0.1:9090"},
	}
	// 独立部署（Windows 桌面 / Linux / Docker）不能 attach-external，
	// 否则 UI 会渲染一个必然 409 的按钮。
	options, recommended, _ := preflightDecision(report, true)
	for _, option := range options {
		if option == "attach-external" {
			t.Fatalf("独立部署不应提供 attach-external，实际选项 %v", options)
		}
	}
	if recommended != "managed" {
		t.Fatalf("独立部署且已识别外部内核时应推荐 managed（先退出原程序后重试），实际 %s", recommended)
	}
	if !containsString(options, "managed") {
		t.Fatalf("独立部署选项应含 managed，实际 %v", options)
	}

	// fnOS 原生应用保留只读连接外部内核。
	options, recommended, _ = preflightDecision(report, false)
	if recommended != "attach-external" || !containsString(options, "attach-external") {
		t.Fatalf("非独立部署旧客户端占用时应推荐 attach-external，实际 %v / %s", options, recommended)
	}
}

func containsString(items []string, target string) bool {
	for _, item := range items {
		if item == target {
			return true
		}
	}
	return false
}

// 独立部署对外部内核选择 external 时，helper 必须稳定返回 409，
// 与 preflightDecision(standalone=true) 不提供该选项保持一致。
func TestStandaloneExternalModeRejected(t *testing.T) {
	h := newTestServer(t, platform.Windows, nil, nil)
	if _, err := h.applyPreflightStrategy(context.Background(), map[string]any{"strategy": "attach-external"}); err == nil {
		t.Fatal("独立部署 attach-external 应被拒绝")
	} else if !strings.Contains(err.Error(), "独立部署") {
		t.Fatalf("应返回独立部署说明，实际 %v", err)
	}
}

func TestAllocateReplacementPort(t *testing.T) {
	forbidden := map[int]bool{9091: true, 7891: true, 10000: true, 17890: true, 17891: true}
	port, err := allocateReplacementPort([]int{9091, 7891}, forbidden, true, nil)
	if err != nil {
		t.Fatal(err)
	}
	if forbidden[port] || port == 17890 || port == 17891 {
		t.Fatalf("分配到禁用端口 %d", port)
	}
	if isListenerBound(networkListener{network: "tcp", address: net.JoinHostPort("0.0.0.0", strconv.Itoa(port))}) {
		t.Fatalf("分配到已占用端口 %d", port)
	}
}
