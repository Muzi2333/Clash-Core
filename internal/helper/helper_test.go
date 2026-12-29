package helper

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Muzi2333/clash-core/internal/platform"
	coreapi "github.com/Muzi2333/clash-core/pkg/api"
)

// fakeAdapter 是最小 platform.Adapter 桩，用于 helper 单测（不触碰真实系统目录）。
type fakeAdapter struct {
	id      platform.PlatformID
	paths   platform.PathLayout
	elev    bool
	tun     platform.TunAdapter
	proxy   platform.ProxyAdapter
	process platform.ProcessManager
}

func (a *fakeAdapter) ID() platform.PlatformID            { return a.id }
func (a *fakeAdapter) Capabilities() coreapi.Capabilities { return coreapi.Capabilities{} }
func (a *fakeAdapter) Paths() platform.PathLayout         { return a.paths }
func (a *fakeAdapter) Elevation() platform.Elevation {
	return platform.Elevation{Level: platform.ElevationOptional, Elevated: a.elev}
}
func (a *fakeAdapter) CoreBinaryName() string {
	if a.id == platform.Windows {
		return "mihomo.exe"
	}
	return "mihomo"
}
func (a *fakeAdapter) Process() platform.ProcessManager { return a.process }
func (a *fakeAdapter) Fs() platform.FsAdapter           { return nil }
func (a *fakeAdapter) Tun() platform.TunAdapter         { return a.tun }
func (a *fakeAdapter) Proxy() platform.ProxyAdapter     { return a.proxy }

type fakeTun struct {
	state platform.TunState
	probe platform.TunProbe
}

func (t fakeTun) Inspect(name string) platform.TunState {
	state := t.state
	state.Name = name
	return state
}
func (t fakeTun) Probe() platform.TunProbe { return t.probe }
func (t fakeTun) Repair() error            { return nil }

type fakeProxy struct {
	status  platform.ProxyStatus
	applied []platform.ProxySettings
}

func (p *fakeProxy) Supported() bool { return true }
func (p *fakeProxy) Apply(settings platform.ProxySettings, _ platform.ProxyApplyOptions) ([]string, error) {
	p.applied = append(p.applied, settings)
	return []string{"fake-target"}, nil
}
func (p *fakeProxy) Status() (platform.ProxyStatus, error) { return p.status, nil }

func newTestServer(t *testing.T, id platform.PlatformID, tun platform.TunAdapter, proxy platform.ProxyAdapter) *Server {
	t.Helper()
	root := t.TempDir()
	adapter := &fakeAdapter{
		id: id,
		paths: platform.PathLayout{
			ConfigDir:  filepath.Join(root, "etc"),
			StateDir:   filepath.Join(root, "var"),
			RuntimeDir: filepath.Join(root, "run"),
			AppDir:     filepath.Join(root, "app"),
		},
		tun:   tun,
		proxy: proxy,
	}
	h, err := New(adapter, Options{Version: "test", Token: "secret"})
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func TestHelperAuthAndFnOSEndpoints(t *testing.T) {
	h := newTestServer(t, platform.Windows, nil, nil)

	// 未携带 token → 401
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/status", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("无 token 应返回 401，实际 %d", rec.Code)
	}

	request := func(path string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Authorization", "Bearer secret")
		h.ServeHTTP(rec, req)
		return rec
	}
	if rec := request("/status"); rec.Code != http.StatusOK {
		t.Fatalf("/status 应返回 200，实际 %d body=%s", rec.Code, rec.Body.String())
	}
	for _, path := range []string{"/app/icon/status", "/app/update/status", "/system/installed-apps", "/network/bypass"} {
		if rec := request(path); rec.Code != http.StatusConflict {
			t.Fatalf("%s 在非 fnOS 平台应返回 409，实际 %d", path, rec.Code)
		}
	}
	// 未知路由 → 404
	rec = httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/command", strings.NewReader(`{}`))
	req.Header.Set("Authorization", "Bearer secret")
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("未知路由应返回 404，实际 %d", rec.Code)
	}
}

func TestHelperProxyEnvironmentUsesSPI(t *testing.T) {
	proxy := &fakeProxy{status: platform.ProxyStatus{
		Active: true,
		Note:   "fake note",
		Files:  []platform.ProxyFile{{Path: "HKCU\\fake", Exists: true, Readable: true, Variables: []platform.ProxyVariable{{Key: "ProxyEnable", Value: uint32(1)}}}},
	}}
	h := newTestServer(t, platform.Windows, nil, proxy)

	// 既无配置文件、注册表也未启用代理时，启动对账不改写系统代理（使用独立桩验证）
	freshProxy := &fakeProxy{status: platform.ProxyStatus{Active: false}}
	fresh := newTestServer(t, platform.Windows, nil, freshProxy)
	if _, err := fresh.ReconcileProxyEnvironmentOnStartup(); err != nil {
		t.Fatalf("启动对账失败: %v", err)
	}
	if len(freshProxy.applied) != 0 {
		t.Fatalf("全新安装不应改写系统代理: %+v", freshProxy.applied)
	}
	// 有配置文件但未显式开启时，启动对账会关闭隐式启用并清理托管块
	legacy, _ := json.Marshal(proxySettings{Enabled: true, FollowMixedPort: true, Port: 7890, NoProxy: "localhost"})
	if err := os.WriteFile(fresh.config.proxySettingsFile, legacy, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := fresh.ReconcileProxyEnvironmentOnStartup(); err != nil {
		t.Fatalf("启动对账失败: %v", err)
	}
	if len(freshProxy.applied) != 1 || freshProxy.applied[0].Enabled {
		t.Fatalf("隐式启用的代理应被关闭: %+v", freshProxy.applied)
	}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/system/proxy-environment/update", strings.NewReader(`{"enabled":true,"port":7897,"noProxy":"localhost"}`))
	req.Header.Set("Authorization", "Bearer secret")
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("更新代理应返回 200，实际 %d body=%s", rec.Code, rec.Body.String())
	}
	var payload map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	management, _ := payload["management"].(map[string]any)
	if management["active"] != true || management["note"] != "fake note" {
		t.Fatalf("management 字段不符: %+v", management)
	}
	// fake proxy 的 Status().Active 恒为 true 时，读取接口应以 SPI 的实际开关为准
	if len(proxy.applied) == 0 || proxy.applied[len(proxy.applied)-1].Port != 7897 || !proxy.applied[len(proxy.applied)-1].Enabled {
		t.Fatalf("SPI Apply 未收到期望设置: %+v", proxy.applied)
	}
	// 持久化文件保持旧字段（含 explicit / targets）
	body, err := os.ReadFile(h.config.proxySettingsFile)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{`"enabled"`, `"explicit"`, `"followMixedPort"`, `"noProxy"`, `"targets"`} {
		if !strings.Contains(string(body), key) {
			t.Fatalf("proxy-environment.json 缺少字段 %s: %s", key, body)
		}
	}
}

func TestHelperTunDiagnosticsAndInterface(t *testing.T) {
	tun := fakeTun{
		state: platform.TunState{Checked: true, Exists: true, Up: true, TUN: true},
		probe: platform.TunProbe{Driver: true, Device: true, Usable: true},
	}
	h := newTestServer(t, platform.Linux, tun, nil)
	h.adapter.(*fakeAdapter).elev = true
	_ = h

	diag := h.tunDiagnostics()
	capability, _ := diag["capability"].(map[string]any)
	if capability == nil {
		t.Fatalf("缺少 capability: %+v", diag)
	}
	if _, ok := diag["probe"]; !ok {
		t.Fatalf("诊断结果应包含 probe: %+v", diag)
	}
	if diag["platform"] != string(platform.Linux) {
		t.Fatalf("platform 应为 linux，实际 %v", diag["platform"])
	}
	state := h.tunInterface("Mihomo")
	if state.Name != "Mihomo" || !state.TUN || !state.Up {
		t.Fatalf("tunInterface 映射错误: %+v", state)
	}
	// 平台未实现 TUN 时返回 interface-check-unsupported
	h2 := newTestServer(t, platform.Linux, nil, nil)
	if st := h2.tunInterface("Mihomo"); st.Reason != "interface-check-unsupported" {
		t.Fatalf("nil TUN 适配器应返回 interface-check-unsupported，实际 %+v", st)
	}
	if features := tunVersionFeatures("v1.19.32"); features["mips"] != true || features["congestionController"] != true {
		t.Fatalf("1.19.32 特性推断错误: %+v", features)
	}
	if features := tunVersionFeatures("v1.19.15"); features["mips"] != false {
		t.Fatalf("1.19.15 不应支持 mips: %+v", features)
	}
	if hasNetAdmin("Name:\ttest\nCapEff:\t0000000000000000\n") {
		t.Fatalf("无 NET_ADMIN 位时不应判定为 true")
	}
	if !hasNetAdmin("CapEff:\t0000000000001000\n") {
		t.Fatalf("NET_ADMIN 位（bit 12）应判定为 true")
	}
}

func TestHelperNetworkStatusOffline(t *testing.T) {
	h := newTestServer(t, platform.Linux, nil, nil)
	// 托管模式无内核运行时应回退到托管配置（offline=true）
	content := "mixed-port: 7890\nexternal-controller: 127.0.0.1:9090\nsecret: s\nmode: rule\n"
	if err := atomicWrite(h.config.managedConfig, []byte(content), 0o640); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	status, err := h.readNetworkStatus(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	if status["offline"] != true {
		t.Fatalf("应标记 offline: %+v", status)
	}
	settings, _ := status["settings"].(map[string]any)
	if settings == nil || settings["allowLan"] != false {
		t.Fatalf("settings 解析错误: %+v", settings)
	}
	mixed, _ := settings["mixed"].(map[string]any)
	if mixed["port"] != 7890 || mixed["enabled"] != true {
		t.Fatalf("mixed 端口解析错误: %+v", mixed)
	}
}

func TestHelperProxyUnsupportedPlatform(t *testing.T) {
	h := newTestServer(t, platform.MacOS, nil, nil)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/system/proxy-environment", nil)
	req.Header.Set("Authorization", "Bearer secret")
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict {
		t.Fatalf("不支持系统代理的平台应返回 409，实际 %d", rec.Code)
	}
}

var _ = time.Second
