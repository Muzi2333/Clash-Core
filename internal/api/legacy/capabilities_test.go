package legacy

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestRuntimeCapabilitiesFromSPI 验证 W3b：注入能力矩阵后 /api/runtime 的能力
// 完全由 SPI 声明输出，不再按平台名推断。
func TestRuntimeCapabilitiesFromSPI(t *testing.T) {
	dir := t.TempDir()
	caps := map[string]bool{
		"tun":                  true,
		"hostProxyEnvironment": true,
		"installedApps":        true,
		"appIcons":             false,
		"externalCore":         true,
	}
	gw := New(Options{
		Platform:     "windows",
		ConfigDir:    dir,
		StateDir:     dir,
		ListenAddr:   "127.0.0.1:17890",
		LocalTrusted: true,
		Capabilities: caps,
	})

	req := httptest.NewRequest(http.MethodGet, "/api/runtime", nil)
	req.RemoteAddr = "127.0.0.1:54321"
	rec := httptest.NewRecorder()
	gw.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("/api/runtime 状态码应为 200，实际 %d，body=%s", rec.Code, rec.Body.String())
	}
	var payload struct {
		Platform     string          `json:"platform"`
		DisplayName  string          `json:"displayName"`
		Capabilities map[string]bool `json:"capabilities"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("解析 runtime 失败: %v，body=%s", err, rec.Body.String())
	}
	if payload.Platform != "windows" {
		t.Fatalf("platform 应为 windows，实际 %q", payload.Platform)
	}
	if len(payload.Capabilities) != len(caps) {
		t.Fatalf("capabilities 应由 SPI 输出（%d 项），实际 %d 项：%v", len(caps), len(payload.Capabilities), payload.Capabilities)
	}
	for key, want := range caps {
		if got := payload.Capabilities[key]; got != want {
			t.Fatalf("capabilities[%q] 应为 %v，实际 %v", key, want, got)
		}
	}
	if strings.Contains(rec.Body.String(), `"appUpdates":true`) {
		t.Fatalf("未声明的能力不应出现：%s", rec.Body.String())
	}
}

// TestCapabilitiesDrivenAuth 验证 W3b：能力驱动入口下，无口令且仅 Unix socket（listenAddr 为空）
// 时本机免登录；一旦以 TCP 对外监听则必须登录。
func TestCapabilitiesDrivenAuth(t *testing.T) {
	dir := t.TempDir()
	base := Options{
		Platform:     "windows",
		ConfigDir:    dir,
		StateDir:     dir,
		LocalTrusted: false,
		Capabilities: map[string]bool{"tun": true},
	}

	// listenAddr=="" 且无口令 → 免登录。
	local := base
	gwLocal := New(local)
	req := httptest.NewRequest(http.MethodGet, "/api/config/raw", nil)
	req.RemoteAddr = "192.168.1.20:54321"
	rec := httptest.NewRecorder()
	gwLocal.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("无口令且仅本机入口应免登录，实际 %d，body=%s", rec.Code, rec.Body.String())
	}

	// listenAddr 非空且无口令 → 必须登录。
	remote := base
	remote.ListenAddr = "127.0.0.1:17890"
	gwRemote := New(remote)
	req = httptest.NewRequest(http.MethodGet, "/api/config/raw", nil)
	req.RemoteAddr = "192.168.1.20:54321"
	rec = httptest.NewRecorder()
	gwRemote.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("TCP 入口且无口令应要求鉴权，实际 %d，body=%s", rec.Code, rec.Body.String())
	}

	// /api/auth/session 在 TCP 入口下 required=true。
	sessionReq := httptest.NewRequest(http.MethodGet, "/api/auth/session", nil)
	sessionReq.RemoteAddr = "127.0.0.1:54321"
	sessionRec := httptest.NewRecorder()
	gwRemote.Handler().ServeHTTP(sessionRec, sessionReq)
	var session struct {
		Required      bool `json:"required"`
		Authenticated bool `json:"authenticated"`
	}
	if err := json.Unmarshal(sessionRec.Body.Bytes(), &session); err != nil {
		t.Fatalf("解析 session 失败: %v，body=%s", err, sessionRec.Body.String())
	}
	if !session.Required || session.Authenticated {
		t.Fatalf("TCP 入口应 required=true authenticated=false，实际 %+v", session)
	}
}

// TestCapabilitiesDrivenAuthWithPassword 验证 W3b：能力驱动入口下设了口令则无论是否监听
// TCP 都要求登录，且 Cookie 会话可访问。
func TestCapabilitiesDrivenAuthWithPassword(t *testing.T) {
	dir := t.TempDir()
	gw := New(Options{
		Platform:     "windows",
		ConfigDir:    dir,
		StateDir:     dir,
		AuthUser:     "admin",
		AuthPassword: "windowspass",
		Capabilities: map[string]bool{"tun": true},
	})

	req := httptest.NewRequest(http.MethodGet, "/api/config/raw", nil)
	req.RemoteAddr = "127.0.0.1:54321"
	rec := httptest.NewRecorder()
	gw.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("设了口令应要求鉴权，实际 %d，body=%s", rec.Code, rec.Body.String())
	}

	sessionReq := httptest.NewRequest(http.MethodGet, "/api/auth/session", nil)
	sessionReq.RemoteAddr = "127.0.0.1:54321"
	sessionRec := httptest.NewRecorder()
	gw.Handler().ServeHTTP(sessionRec, sessionReq)
	var session struct {
		Required      bool `json:"required"`
		Authenticated bool `json:"authenticated"`
	}
	if err := json.Unmarshal(sessionRec.Body.Bytes(), &session); err != nil {
		t.Fatalf("解析 session 失败: %v，body=%s", err, sessionRec.Body.String())
	}
	if !session.Required || session.Authenticated {
		t.Fatalf("设了口令应 required=true authenticated=false，实际 %+v", session)
	}
}
