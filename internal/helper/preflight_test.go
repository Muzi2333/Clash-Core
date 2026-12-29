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

func TestPreflightDecisionForExternalCore(t *testing.T) {
	report := &preflightReport{
		Conflicts: []preflightListener{{
			Key: "controller", Port: 9090, Status: "occupied",
			Occupant: &preflightOccupant{PID: 1234, Kind: "previous-client", Terminatable: true},
		}},
		ExternalController: &preflightProcess{PID: 1234, Kind: "previous-client", Controller: "http://127.0.0.1:9090"},
	}
	_, recommended, _ := preflightDecision(report)
	if recommended != "attach-external" {
		t.Fatalf("旧客户端占用时应推荐 attach-external，实际 %s", recommended)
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
