package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Muzi2333/clash-core/internal/platform"
	coreapi "github.com/Muzi2333/clash-core/pkg/api"
)

type fakeAdapter struct{}

func (fakeAdapter) ID() platform.PlatformID { return platform.Windows }

func (fakeAdapter) Capabilities() coreapi.Capabilities {
	return coreapi.Capabilities{Tun: true, ExternalCore: true, DeepLink: true}
}

func (fakeAdapter) Paths() platform.PathLayout { return platform.PathLayout{} }

func (fakeAdapter) Elevation() platform.Elevation {
	return platform.Elevation{Level: platform.ElevationOptional}
}

func (fakeAdapter) CoreBinaryName() string { return "mihomo.exe" }

func (fakeAdapter) Process() platform.ProcessManager { return nil }
func (fakeAdapter) Fs() platform.FsAdapter           { return nil }
func (fakeAdapter) Tun() platform.TunAdapter         { return nil }
func (fakeAdapter) Proxy() platform.ProxyAdapter     { return nil }

func newTestHandler(t *testing.T) http.Handler {
	t.Helper()
	return New(Deps{
		Platform:    fakeAdapter{},
		Version:     "9.9.9-test",
		Commit:      "deadbeef",
		DisplayName: "Clash",
	}).Handler()
}

func doRequest(h http.Handler, method, path string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestHealthEndpoint(t *testing.T) {
	rec := doRequest(newTestHandler(t), http.MethodGet, "/api/v1/health")

	if rec.Code != http.StatusOK {
		t.Fatalf("health 状态码应为 200，实际 %d，body=%s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "application/json") {
		t.Fatalf("Content-Type 应为 application/json，实际 %q", ct)
	}

	var got coreapi.Envelope[coreapi.HealthData]
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("解析 health 响应失败: %v，body=%s", err, rec.Body.String())
	}
	if got.Data.Status != coreapi.HealthStatusOK {
		t.Fatalf("status 应为 ok，实际 %q", got.Data.Status)
	}
	if got.Data.Version != "9.9.9-test" {
		t.Fatalf("version 应为 9.9.9-test，实际 %q", got.Data.Version)
	}
}

func TestRuntimeEndpoint(t *testing.T) {
	rec := doRequest(newTestHandler(t), http.MethodGet, "/api/v1/runtime")

	if rec.Code != http.StatusOK {
		t.Fatalf("runtime 状态码应为 200，实际 %d，body=%s", rec.Code, rec.Body.String())
	}
	var got coreapi.Envelope[coreapi.RuntimeInfo]
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("解析 runtime 响应失败: %v，body=%s", err, rec.Body.String())
	}
	if got.Data.Platform != coreapi.PlatformWindows {
		t.Fatalf("platform 应为 windows，实际 %q", got.Data.Platform)
	}
	if got.Data.Version != "9.9.9-test" || got.Data.DisplayName != "Clash" {
		t.Fatalf("version/displayName 不符：%+v", got.Data)
	}
	if !got.Data.Capabilities.Tun || !got.Data.Capabilities.DeepLink || got.Data.Capabilities.BypassRouter {
		t.Fatalf("capabilities 与假适配器声明不一致：%+v", got.Data.Capabilities)
	}
}

func TestRuntimeDisplayNameFromEnv(t *testing.T) {
	t.Setenv("CORE_DISPLAY_NAME", "Clash Dev")
	h := New(Deps{Platform: fakeAdapter{}}).Handler()

	rec := doRequest(h, http.MethodGet, "/api/v1/runtime")
	var got coreapi.Envelope[coreapi.RuntimeInfo]
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("解析 runtime 响应失败: %v", err)
	}
	if got.Data.DisplayName != "Clash Dev" {
		t.Fatalf("displayName 应读取 CORE_DISPLAY_NAME，实际 %q", got.Data.DisplayName)
	}
}

func TestRuntimeWithoutPlatform(t *testing.T) {
	// 本测试二进制不引入任何 platform/<os> 包，注册表为空。
	h := New(Deps{Version: "test"}).Handler()
	rec := doRequest(h, http.MethodGet, "/api/v1/runtime")

	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("未注册平台适配器时应返回 503，实际 %d", rec.Code)
	}
	var got coreapi.ErrorResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("解析错误响应失败: %v", err)
	}
	if got.Error.Code != coreapi.CodePlatformUnavailable {
		t.Fatalf("错误码应为 %s，实际 %q", coreapi.CodePlatformUnavailable, got.Error.Code)
	}
}

func TestMethodNotAllowed(t *testing.T) {
	h := newTestHandler(t)
	cases := []struct{ method, path string }{
		{http.MethodPost, "/api/v1/health"},
		{http.MethodDelete, "/api/v1/runtime"},
	}
	for _, tc := range cases {
		rec := doRequest(h, tc.method, tc.path)
		if rec.Code != http.StatusMethodNotAllowed {
			t.Fatalf("%s %s 应返回 405，实际 %d", tc.method, tc.path, rec.Code)
		}
		var got coreapi.ErrorResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatalf("解析错误响应失败: %v", err)
		}
		if got.Error.Code != coreapi.CodeMethodNotAllowed || got.Error.Retryable {
			t.Fatalf("405 错误体不符：%+v", got.Error)
		}
	}
}

func TestNotFoundReturnsJSONError(t *testing.T) {
	h := newTestHandler(t)
	for _, path := range []string{"/api/v1/nope", "/", "/api/v2/health"} {
		rec := doRequest(h, http.MethodGet, path)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("%s 应返回 404，实际 %d", path, rec.Code)
		}
		var got coreapi.ErrorResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatalf("解析错误响应失败: %v，body=%s", err, rec.Body.String())
		}
		if got.Error.Code != coreapi.CodeNotFound {
			t.Fatalf("%s 错误码应为 not_found，实际 %q", path, got.Error.Code)
		}
	}
}
