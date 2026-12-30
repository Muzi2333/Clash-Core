package helper

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Muzi2333/clash-core/internal/platform"
)

// ---------- 强制顶替护栏 ----------

func replaceReport(occupants ...*preflightOccupant) *preflightReport {
	report := &preflightReport{}
	for index, occupant := range occupants {
		report.Conflicts = append(report.Conflicts, preflightListener{
			Key: "controller", Port: 9090 + index, Network: "tcp", Status: "occupied", Occupant: occupant,
		})
	}
	return report
}

func TestValidateReplaceTargetsRejectsNonTerminatable(t *testing.T) {
	cases := []struct {
		name     string
		occupant *preflightOccupant
		wantErr  string
	}{
		{"system-service", &preflightOccupant{PID: 10, Name: "svchost.exe", Kind: "system-service", Terminatable: false}, "禁止强制顶替"},
		{"unrelated", &preflightOccupant{PID: 11, Name: "nginx", Kind: "unrelated", Terminatable: false}, "禁止强制顶替"},
		{"managed", &preflightOccupant{PID: 12, Name: "mihomo.exe", Kind: "managed", Terminatable: false}, "禁止强制顶替"},
		{"unknown", nil, "无法识别占用进程"},
	}
	for _, tc := range cases {
		_, _, err := validateReplaceTargets(replaceReport(tc.occupant))
		if err == nil {
			t.Fatalf("%s: 期望拒绝", tc.name)
		}
		if !strings.Contains(err.Error(), tc.wantErr) {
			t.Fatalf("%s: 错误信息不含 %q，实际 %v", tc.name, tc.wantErr, err)
		}
	}
}

func TestValidateReplaceTargetsAllowsProxyClients(t *testing.T) {
	report := replaceReport(
		&preflightOccupant{PID: 100, Name: "mihomo.exe", Kind: "previous-client", Terminatable: true, Exe: `C:\old\mihomo.exe`},
		&preflightOccupant{PID: 101, Name: "mihomo.exe", Kind: "third-party", Terminatable: true, Exe: `C:\verge\mihomo.exe`},
		&preflightOccupant{PID: 100, Name: "mihomo.exe", Kind: "previous-client", Terminatable: true, Exe: `C:\old\mihomo.exe`},
	)
	targets, ports, err := validateReplaceTargets(report)
	if err != nil {
		t.Fatal(err)
	}
	if len(targets) != 2 {
		t.Fatalf("去重后应有 2 个目标，实际 %+v", targets)
	}
	if len(ports) != 3 {
		t.Fatalf("应覆盖 3 个冲突端口，实际 %v", ports)
	}
}

func TestReplaceRequiresConfirmation(t *testing.T) {
	h := newTestServer(t, platform.Windows, nil, nil)
	defer h.Close()
	_, err := h.applyPreflightStrategy(context.Background(), map[string]any{"strategy": "replace"})
	if err == nil || !strings.Contains(err.Error(), "二次确认") {
		t.Fatalf("缺少 confirm 必须拒绝，实际 %v", err)
	}
}

// ---------- 决策记忆 ----------

func TestPreflightPreferencesRoundTrip(t *testing.T) {
	h := newTestServer(t, platform.Windows, nil, nil)
	defer h.Close()

	view, err := h.savePreflightPreferencesFromBody(map[string]any{"strategy": "replace", "ports": map[string]any{"controller": float64(9091)}})
	if err != nil {
		t.Fatal(err)
	}
	if view["rememberedStrategy"] != "replace" {
		t.Fatalf("未记住策略: %+v", view)
	}
	if ports, ok := view["portMap"].(map[string]int); !ok || ports["controller"] != 9091 {
		t.Fatalf("portMap 未保存: %+v", view["portMap"])
	}
	if _, err := os.Stat(h.config.preflightPrefsFile); err != nil {
		t.Fatalf("记忆文件未写入: %v", err)
	}

	// 再次读取应一致
	reloaded := h.loadPreflightPreferences()
	if reloaded.RememberedStrategy != "replace" || reloaded.PortMap["controller"] != 9091 {
		t.Fatalf("记忆读取不一致: %+v", reloaded)
	}

	// 清除
	cleared, err := h.savePreflightPreferencesFromBody(map[string]any{"clear": true})
	if err != nil {
		t.Fatal(err)
	}
	if cleared["rememberedStrategy"] != "" {
		t.Fatalf("清除后仍有记忆: %+v", cleared)
	}
	if _, err := h.savePreflightPreferencesFromBody(map[string]any{"strategy": "bogus"}); err == nil {
		t.Fatal("不支持的策略应拒绝")
	}
}

// ---------- 临时端口 ----------

func TestTemporaryPortsOverrideWithoutWritingConfig(t *testing.T) {
	h := newTestServer(t, platform.Windows, nil, nil)
	defer h.Close()
	original := "mixed-port: 7890\nexternal-controller: 127.0.0.1:9090\nsecret: \"s\"\n"
	if err := os.WriteFile(h.config.managedConfig, []byte(original), 0o640); err != nil {
		t.Fatal(err)
	}

	h.saveTempPorts(map[string]int{"controller": 19090, "mixed": 17891})
	path, err := h.effectiveManagedConfig()
	if err != nil {
		t.Fatal(err)
	}
	if path == h.config.managedConfig {
		t.Fatal("有临时覆盖时应返回临时配置文件")
	}
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), "19090") || !strings.Contains(string(body), "17891") {
		t.Fatalf("临时配置未包含覆盖端口: %s", body)
	}
	// 用户原配置必须保持不变
	after, _ := os.ReadFile(h.config.managedConfig)
	if string(after) != original {
		t.Fatalf("临时端口不应修改 managedConfig: %s", after)
	}
	// 撤销后回到原配置
	h.clearTempPorts()
	path, err = h.effectiveManagedConfig()
	if err != nil {
		t.Fatal(err)
	}
	if path != h.config.managedConfig {
		t.Fatalf("撤销临时端口后应回到 managedConfig，实际 %s", path)
	}
}

func TestTemporaryReassignFailsCleanlyWithoutCore(t *testing.T) {
	h := newTestServer(t, platform.Windows, nil, nil)
	defer h.Close()
	// 配置中端口被占：让 preflight 认为有冲突 → 临时重分配 → 但托管内核不存在，ensureBootstrap 失败
	if err := os.WriteFile(h.config.managedConfig, []byte("mixed-port: 7890\nexternal-controller: 127.0.0.1:9090\nsecret: \"s\"\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	_, err = h.applyPreflightStrategy(context.Background(), map[string]any{"strategy": "reassign", "temporary": true})
	if err == nil {
		t.Fatal("托管内核不存在时临时重分配应失败")
	}
	if leftover := h.loadTempPorts(); len(leftover) != 0 {
		t.Fatalf("失败后不应残留临时端口覆盖: %v", leftover)
	}
}

// ---------- 持续 reconcile ----------

func TestReconcileOnceConvergesStaleSnapshot(t *testing.T) {
	h := newTestServer(t, platform.Windows, nil, nil)
	defer h.Close()
	h.setBootstrap(map[string]any{"state": "ready", "mode": "managed", "message": "Manager 托管 Mihomo Core 已运行", "progress": 100, "pid": 4242})
	h.reconcileOnce()
	snapshot := h.bootstrapSnapshot()
	if snapshot["state"] != "error" {
		t.Fatalf("reconcile 后陈旧快照应变成 error，实际 %v", snapshot["state"])
	}
	info := h.lastReconcileInfo()
	if info == nil || info["state"] != "error" {
		t.Fatalf("lastReconcile 未记录: %+v", info)
	}

	// 后台定时 reconcile 可启动/停止且不阻塞
	h.startReconcile(50 * time.Millisecond)
	h.stopReconcile()
}

func TestReconcileEndpointAndPreferencesEndpoint(t *testing.T) {
	h := newTestServer(t, platform.Windows, nil, nil)
	defer h.Close()
	do := func(method, path string, body any) *httptest.ResponseRecorder {
		var reader io.Reader
		if body != nil {
			encoded, _ := json.Marshal(body)
			reader = bytes.NewReader(encoded)
		}
		req := httptest.NewRequest(method, path, reader)
		req.Header.Set("Authorization", "Bearer secret")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	for _, path := range []string{"/reconcile", "/preflight/preferences"} {
		rec := do("GET", path, nil)
		if rec.Code != 200 {
			t.Fatalf("%s 应返回 200，实际 %d %s", path, rec.Code, rec.Body.String())
		}
	}
	rec := do("POST", "/preflight/preferences", map[string]any{"strategy": "managed"})
	if rec.Code != 200 {
		t.Fatalf("保存记忆应返回 200，实际 %d %s", rec.Code, rec.Body.String())
	}
}

// ---------- 辅助 ----------

func TestHelperRuntimeStatusIncludesReconcile(t *testing.T) {
	h := newTestServer(t, platform.Windows, nil, nil)
	defer h.Close()
	h.reconcileOnce()
	status, err := h.systemStatus(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if status["managedRunning"] != false {
		t.Fatalf("无托管进程时 managedRunning 应为 false: %v", status["managedRunning"])
	}
	// 端口应空闲（未启动任何内核），systemStatus 不应报 portConflict
	if status["portConflict"] != nil {
		t.Fatalf("空闲端口不应报冲突: %v", status["portConflict"])
	}
}
