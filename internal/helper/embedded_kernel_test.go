package helper

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Muzi2333/clash-core/internal/platform"
	"github.com/Muzi2333/clash-core/pkg/api"
)

// fakeKernelControl 记录启停调用，验证嵌入式内核分流不触碰外部进程 exec。
type fakeKernelControl struct {
	starts int
	stops  int
	running bool
	startErr error
}

func (f *fakeKernelControl) Start(_ context.Context, configPath string) error {
	if f.startErr != nil {
		return f.startErr
	}
	f.starts++
	f.running = true
	return nil
}

func (f *fakeKernelControl) Stop(_ context.Context) error {
	f.stops++
	f.running = false
	return nil
}

func (f *fakeKernelControl) Running() bool { return f.running }

func (f *fakeKernelControl) Validate(_ context.Context, configPath string) error {
	return nil
}

func newEmbeddedKernelServer(t *testing.T, kernel *fakeKernelControl) *Server {
	t.Helper()
	dir := t.TempDir()
	srv, err := New(&embeddedKernelTestAdapter{paths: platform.PathLayout{
		ConfigDir:  dir,
		StateDir:   dir,
		RuntimeDir: dir,
		AppDir:     dir,
	}}, Options{Version: "test", EmbeddedKernel: kernel})
	if err != nil {
		t.Fatalf("构造 helper 失败: %v", err)
	}
	t.Cleanup(srv.Close)
	return srv
}

func doHelperRequest(t *testing.T, srv *Server, method, path string) (int, map[string]any) {
	t.Helper()
	var bodyReader *strings.Reader
	if method == http.MethodPost {
		bodyReader = strings.NewReader("{}")
	}
	req := httptest.NewRequest(method, path, bodyReader)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	var body map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	return rec.Code, body
}

func TestEmbeddedKernelControlRoutes(t *testing.T) {
	kernel := &fakeKernelControl{}
	srv := newEmbeddedKernelServer(t, kernel)

	t.Run("start-managed 走嵌入式启动", func(t *testing.T) {
		status, body := doHelperRequest(t, srv, http.MethodPost, "/core/start-managed")
		if status != http.StatusOK {
			t.Fatalf("期望 200，得到 %d: %v", status, body)
		}
		if kernel.starts != 1 {
			t.Fatalf("期望 Start 调用 1 次，得到 %d", kernel.starts)
		}
		if mode, _ := body["mode"].(string); mode != "embedded" {
			t.Fatalf("期望 mode=embedded，得到 %v", body)
		}
	})

	t.Run("重复启动幂等", func(t *testing.T) {
		status, _ := doHelperRequest(t, srv, http.MethodPost, "/core/start-managed")
		if status != http.StatusOK {
			t.Fatalf("期望 200，得到 %d", status)
		}
		if kernel.starts != 2 {
			t.Fatalf("期望 Start 再调 1 次，得到 %d", kernel.starts)
		}
	})

	t.Run("stop-managed 走嵌入式停止", func(t *testing.T) {
		status, body := doHelperRequest(t, srv, http.MethodPost, "/core/stop-managed")
		if status != http.StatusOK {
			t.Fatalf("期望 200，得到 %d: %v", status, body)
		}
		if kernel.stops != 1 {
			t.Fatalf("期望 Stop 调用 1 次，得到 %d", kernel.stops)
		}
		if state, _ := body["state"].(string); state != "stopped" {
			t.Fatalf("期望 state=stopped，得到 %v", body)
		}
	})

	t.Run("start 失败透传错误", func(t *testing.T) {
		kernel.startErr = errors.New("VpnService 尚未连接")
		status, body := doHelperRequest(t, srv, http.MethodPost, "/core/start-managed")
		if status == http.StatusOK {
			t.Fatalf("期望非 200，得到 200")
		}
		if message, _ := body["error"].(string); message == "" {
			t.Fatalf("期望错误信息，得到 %v", body)
		}
		kernel.startErr = nil
	})

	t.Run("reconcile 不覆盖嵌入式状态", func(t *testing.T) {
		doHelperRequest(t, srv, http.MethodPost, "/core/start-managed")
		srv.reconcileOnce()
		snapshot := srv.bootstrapSnapshot()
		if state, _ := snapshot["state"].(string); state != "ready" {
			t.Fatalf("reconcile 后期望 state=ready，得到 %v", snapshot)
		}
	})
}

type embeddedKernelTestAdapter struct{ paths platform.PathLayout }

func (a *embeddedKernelTestAdapter) ID() platform.PlatformID { return platform.Linux }
func (a *embeddedKernelTestAdapter) Capabilities() api.Capabilities {
	return api.Capabilities{UILanguage: true}
}
func (a *embeddedKernelTestAdapter) CoreBinaryName() string { return "mihomo" }
func (a *embeddedKernelTestAdapter) Elevation() platform.Elevation {
	return platform.Elevation{Level: platform.ElevationNone, Elevated: false}
}
func (a *embeddedKernelTestAdapter) Paths() platform.PathLayout       { return a.paths }
func (a *embeddedKernelTestAdapter) Process() platform.ProcessManager { return nil }
func (a *embeddedKernelTestAdapter) Fs() platform.FsAdapter           { return nil }
func (a *embeddedKernelTestAdapter) Tun() platform.TunAdapter         { return nil }
func (a *embeddedKernelTestAdapter) Proxy() platform.ProxyAdapter     { return nil }
