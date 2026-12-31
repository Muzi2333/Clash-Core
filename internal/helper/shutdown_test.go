package helper

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/Muzi2333/clash-core/internal/platform"
)

func TestShutdownCleanupDisablesProxyWithoutChangingSavedIntent(t *testing.T) {
	proxy := &fakeProxy{status: platform.ProxyStatus{Active: true}}
	h := newTestServer(t, platform.Windows, nil, proxy)

	settings := proxySettings{Enabled: true, Explicit: true, FollowMixedPort: true, Port: 7890, NoProxy: "localhost,127.0.0.1,::1"}
	settings.Targets = proxyTargets{Environment: true, Profile: true, Bashrc: true}
	body, _ := json.Marshal(settings)
	if err := os.WriteFile(h.config.proxySettingsFile, body, 0o600); err != nil {
		t.Fatal(err)
	}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/shutdown/cleanup", strings.NewReader(`{}`))
	req.Header.Set("Authorization", "Bearer secret")
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("shutdown/cleanup 应返回 200，实际 %d body=%s", rec.Code, rec.Body.String())
	}
	if len(proxy.applied) == 0 || proxy.applied[len(proxy.applied)-1].Enabled {
		t.Fatalf("清理时应向系统应用关闭代理的状态，实际 %+v", proxy.applied)
	}
	if !strings.Contains(rec.Body.String(), `"proxyDisabled":true`) || !strings.Contains(rec.Body.String(), `"coreStopped":true`) {
		t.Fatalf("响应缺少清理结果字段: %s", rec.Body.String())
	}

	// 持久化设置必须保持 enabled=true，下一次启动对账后恢复代理。
	saved, err := os.ReadFile(h.config.proxySettingsFile)
	if err != nil {
		t.Fatal(err)
	}
	var after proxySettings
	if err := json.Unmarshal(saved, &after); err != nil {
		t.Fatal(err)
	}
	if !after.Enabled || !after.Explicit {
		t.Fatalf("清理不应改写持久化代理意图: %+v", after)
	}
	if _, err := h.ReconcileProxyEnvironmentOnStartup(); err != nil {
		t.Fatalf("重新启动对账失败: %v", err)
	}
	if last := proxy.applied[len(proxy.applied)-1]; !last.Enabled || last.Port != 7890 {
		t.Fatalf("启动对账应按原设置恢复代理，实际 %+v", last)
	}
}
