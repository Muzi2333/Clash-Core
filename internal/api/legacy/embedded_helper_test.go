package legacy

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"syscall"
	"testing"

	"github.com/Muzi2333/clash-core/internal/helper"
	"github.com/Muzi2333/clash-core/internal/platform"
	"github.com/Muzi2333/clash-core/pkg/api"
)

// embeddedTestAdapter 是最小 platform.Adapter 桩（Windows/Linux 宿主均可运行），
// 用于在单测中实例化嵌入式 helper，不触碰真实系统目录。
type embeddedTestAdapter struct {
	paths platform.PathLayout
}

func (a *embeddedTestAdapter) ID() platform.PlatformID { return platform.Linux }

func (a *embeddedTestAdapter) Capabilities() api.Capabilities {
	return api.Capabilities{UILanguage: true}
}

func (a *embeddedTestAdapter) CoreBinaryName() string { return "mihomo" }

func (a *embeddedTestAdapter) Elevation() platform.Elevation {
	return platform.Elevation{Level: platform.ElevationNone, Elevated: false}
}

func (a *embeddedTestAdapter) Paths() platform.PathLayout { return a.paths }

func (a *embeddedTestAdapter) Process() platform.ProcessManager { return embeddedTestProcess{} }
func (a *embeddedTestAdapter) Fs() platform.FsAdapter           { return embeddedTestFs{} }
func (a *embeddedTestAdapter) Tun() platform.TunAdapter         { return embeddedTestTun{} }
func (a *embeddedTestAdapter) Proxy() platform.ProxyAdapter     { return embeddedTestProxy{} }

type embeddedTestProcess struct{}

func (embeddedTestProcess) List(context.Context) ([]platform.ProcessInfo, error) {
	return []platform.ProcessInfo{}, nil
}
func (embeddedTestProcess) Signal(int, platform.Signal) error         { return platform.ErrUnsupported }
func (embeddedTestProcess) ExecutablePath(int) (string, error)        { return "", platform.ErrUnsupported }
func (embeddedTestProcess) DetachAttr() *syscall.SysProcAttr          { return nil }

type embeddedTestFs struct{}

func (embeddedTestFs) Writable(string) bool { return true }

type embeddedTestTun struct{}

func (embeddedTestTun) Inspect(name string) platform.TunState { return platform.TunState{Name: name} }
func (embeddedTestTun) Probe() platform.TunProbe {
	return platform.TunProbe{Error: "测试桩：无 TUN"}
}
func (embeddedTestTun) Repair() error { return platform.ErrUnsupported }

type embeddedTestProxy struct{}

func (embeddedTestProxy) Supported() bool { return false }
func (embeddedTestProxy) Apply(platform.ProxySettings, platform.ProxyApplyOptions) ([]string, error) {
	return nil, platform.ErrUnsupported
}
func (embeddedTestProxy) Status() (platform.ProxyStatus, error) {
	return platform.ProxyStatus{}, platform.ErrUnsupported
}

// TestEmbeddedHelperServesEndpointsInProcess 验证嵌入模式（Android）：
// legacy 网关配置 EmbeddedHelper 后，所有 privileged 调用在进程内完成，
// 不再尝试连接 Unix socket（旧行为报 "dial unix: missing address"）。
func TestEmbeddedHelperServesEndpointsInProcess(t *testing.T) {
	configDir := t.TempDir()
	stateDir := t.TempDir()
	t.Setenv("CORE_CONFIG_DIR", configDir)
	t.Setenv("CORE_STATE_DIR", stateDir)

	adapter := &embeddedTestAdapter{paths: platform.PathLayout{
		ConfigDir:  configDir,
		StateDir:   stateDir,
		RuntimeDir: stateDir,
		AppDir:     configDir,
	}}
	helperSrv, err := helper.New(adapter, helper.Options{Version: "test"})
	if err != nil {
		t.Fatalf("初始化嵌入式 helper 失败: %v", err)
	}
	t.Cleanup(helperSrv.Close)

	gw := New(Options{
		Platform:         string(adapter.ID()),
		ConfigDir:        configDir,
		StateDir:         stateDir,
		ListenAddr:       "127.0.0.1:17890",
		AuthUser:         "admin",
		LocalTrusted:     true,
		PrivilegedSocket: "",
		EmbeddedHelper:   helperSrv,
	})

	do := func(method, path string) (int, map[string]any) {
		req := httptest.NewRequest(method, path, nil)
		req.RemoteAddr = "127.0.0.1:54321"
		rec := httptest.NewRecorder()
		gw.Handler().ServeHTTP(rec, req)
		var body map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &body)
		return rec.Code, body
	}

	assertNoSocketError := func(t *testing.T, body map[string]any) {
		t.Helper()
		message, _ := body["error"].(string)
		for _, forbidden := range []string{"dial unix", "请求特权助手失败", "helper.internal"} {
			if strings.Contains(message, forbidden) {
				t.Fatalf("嵌入式模式不应出现 socket 拨号错误: %s", message)
			}
		}
	}

	t.Run("bootstrap/status 在进程内返回 200", func(t *testing.T) {
		status, body := do(http.MethodGet, "/api/core/bootstrap/status")
		if status != http.StatusOK {
			t.Fatalf("期望 200，得到 %d: %v", status, body)
		}
		if _, ok := body["state"]; !ok {
			t.Fatalf("响应缺少 state 字段: %v", body)
		}
	})

	t.Run("logs/core 读取走进程内 helper", func(t *testing.T) {
		status, body := do(http.MethodGet, "/api/logs/core")
		if status != http.StatusOK {
			t.Fatalf("期望 200，得到 %d: %v", status, body)
		}
		assertNoSocketError(t, body)
	})

	t.Run("config/active-raw 走进程内 helper", func(t *testing.T) {
		status, body := do(http.MethodGet, "/api/config/active-raw")
		// 尚无 config.yaml 时允许业务 4xx，但绝不能是 socket 拨号错误。
		assertNoSocketError(t, body)
		if status == http.StatusOK {
			if _, ok := body["content"]; !ok && body["raw"] == nil {
				t.Logf("active-raw 200 但未见 content/raw 字段: %v", body)
			}
		}
	})

	t.Run("未配置 EmbeddedHelper 时无法在嵌入环境完成调用", func(t *testing.T) {
		gwPlain := New(Options{
			Platform:         string(adapter.ID()),
			ConfigDir:        configDir,
			StateDir:         stateDir,
			ListenAddr:       "127.0.0.1:17890",
			AuthUser:         "admin",
			LocalTrusted:     true,
			PrivilegedSocket: "",
		})
		req := httptest.NewRequest(http.MethodGet, "/api/core/bootstrap/status", nil)
		req.RemoteAddr = "127.0.0.1:54321"
		rec := httptest.NewRecorder()
		gwPlain.Handler().ServeHTTP(rec, req)
		var body map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &body)
		if rec.Code == http.StatusOK {
			t.Fatalf("无 EmbeddedHelper 时期望调用失败（socket 不可达或被宿主 helper 拒绝），得到 200: %v", body)
		}
	})
}
