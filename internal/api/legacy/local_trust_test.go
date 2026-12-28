package legacy

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func newTrustTestGateway(t *testing.T, trusted bool, platformName string) *Gateway {
	t.Helper()
	dir := t.TempDir()
	return New(Options{
		Platform:     platformName,
		ConfigDir:    dir,
		StateDir:     dir,
		ListenAddr:   "127.0.0.1:17890",
		LocalTrusted: trusted,
	})
}

func TestLocalTrustedLoopbackBypassesAuth(t *testing.T) {
	gw := newTrustTestGateway(t, true, "windows")

	// 回环来源：免登录，且 /api/auth/session 报告 required=false。
	req := httptest.NewRequest(http.MethodGet, "/api/auth/session", nil)
	req.RemoteAddr = "127.0.0.1:54321"
	rec := httptest.NewRecorder()
	gw.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("session 状态码应为 200，实际 %d，body=%s", rec.Code, rec.Body.String())
	}
	var session struct {
		Required      bool `json:"required"`
		Authenticated bool `json:"authenticated"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &session); err != nil {
		t.Fatalf("解析 session 失败: %v，body=%s", err, rec.Body.String())
	}
	if session.Required || !session.Authenticated {
		t.Fatalf("本地受信入口应 required=false authenticated=true，实际 %+v", session)
	}

	// 业务接口同样免登录：/api/config/raw 在无配置时返回占位 YAML。
	raw := httptest.NewRequest(http.MethodGet, "/api/config/raw", nil)
	raw.RemoteAddr = "127.0.0.1:54321"
	rawRec := httptest.NewRecorder()
	gw.Handler().ServeHTTP(rawRec, raw)
	if rawRec.Code != http.StatusOK {
		t.Fatalf("/api/config/raw 应返回 200，实际 %d，body=%s", rawRec.Code, rawRec.Body.String())
	}
	if ct := rawRec.Header().Get("Content-Type"); !strings.Contains(ct, "yaml") {
		t.Fatalf("/api/config/raw Content-Type 应含 yaml，实际 %q", ct)
	}
}

func TestLocalTrustedRejectsNonLoopback(t *testing.T) {
	gw := newTrustTestGateway(t, true, "windows")

	req := httptest.NewRequest(http.MethodGet, "/api/config/raw", nil)
	req.RemoteAddr = "192.168.1.20:54321"
	rec := httptest.NewRecorder()
	gw.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("非回环来源不应免登录，实际 %d，body=%s", rec.Code, rec.Body.String())
	}

	sessionReq := httptest.NewRequest(http.MethodGet, "/api/auth/session", nil)
	sessionReq.RemoteAddr = "192.168.1.20:54321"
	sessionRec := httptest.NewRecorder()
	gw.Handler().ServeHTTP(sessionRec, sessionReq)
	var session struct {
		Required      bool `json:"required"`
		Authenticated bool `json:"authenticated"`
	}
	if err := json.Unmarshal(sessionRec.Body.Bytes(), &session); err != nil {
		t.Fatalf("解析 session 失败: %v", err)
	}
	if !session.Required || session.Authenticated {
		t.Fatalf("非回环来源应 required=true authenticated=false，实际 %+v", session)
	}
}

func TestUntrustedWindowsRequiresAuth(t *testing.T) {
	gw := newTrustTestGateway(t, false, "windows")
	req := httptest.NewRequest(http.MethodGet, "/api/config/raw", nil)
	req.RemoteAddr = "127.0.0.1:54321"
	rec := httptest.NewRecorder()
	gw.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("未启用 LocalTrusted 时应要求鉴权，实际 %d，body=%s", rec.Code, rec.Body.String())
	}
}
