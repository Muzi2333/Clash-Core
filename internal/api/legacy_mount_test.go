package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	coreapi "github.com/Muzi2333/clash-core/pkg/api"
)

// legacyStub 记录被转发的请求路径，用于验证兼容层挂载顺序。
type legacyStub struct {
	paths []string
}

func (l *legacyStub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	l.paths = append(l.paths, r.URL.Path)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(`{"ok":true,"app":"legacy"}`))
}

func TestLegacyFallbackServesOldAPI(t *testing.T) {
	stub := &legacyStub{}
	h := New(Deps{
		Platform:    fakeAdapter{},
		Version:     "9.9.9-test",
		DisplayName: "Clash",
		Legacy:      stub,
	}).Handler()

	// 旧 /api/* 交给兼容层。
	rec := doRequest(h, http.MethodGet, "/api/health")
	if rec.Code != http.StatusOK {
		t.Fatalf("旧 /api/health 应返回 200，实际 %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), `"legacy"`) {
		t.Fatalf("响应应来自兼容层，实际 %s", rec.Body.String())
	}
	// 静态资源与根路径同样交给兼容层（由它决定 404 或 SPA）。
	for _, p := range []string{"/", "/assets/app.js"} {
		stub.paths = nil
		rec := doRequest(h, http.MethodGet, p)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s 应转发给兼容层，实际 %d", p, rec.Code)
		}
		if len(stub.paths) != 1 || stub.paths[0] != p {
			t.Fatalf("%s 未被兼容层处理，记录=%v", p, stub.paths)
		}
	}
}

func TestNewContractTakesPriorityOverLegacy(t *testing.T) {
	stub := &legacyStub{}
	h := New(Deps{
		Platform:    fakeAdapter{},
		Version:     "9.9.9-test",
		DisplayName: "Clash",
		Legacy:      stub,
	}).Handler()

	rec := doRequest(h, http.MethodGet, "/api/v1/health")
	if rec.Code != http.StatusOK {
		t.Fatalf("/api/v1/health 应返回 200，实际 %d", rec.Code)
	}
	var got coreapi.Envelope[coreapi.HealthData]
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("解析 health 失败: %v，body=%s", err, rec.Body.String())
	}
	if got.Data.Status != coreapi.HealthStatusOK {
		t.Fatalf("health 未由新契约处理：%+v", got.Data)
	}
	if len(stub.paths) != 0 {
		t.Fatalf("/api/v1/* 不应落到兼容层，实际转发=%v", stub.paths)
	}

	// /api/v1 下的未知路径仍由新契约返回统一错误体，不被旧网关吞掉。
	rec = doRequest(h, http.MethodGet, "/api/v1/nope")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("/api/v1/nope 应返回 404，实际 %d", rec.Code)
	}
	var errBody coreapi.ErrorResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &errBody); err != nil {
		t.Fatalf("解析错误体失败: %v，body=%s", err, rec.Body.String())
	}
	if errBody.Error.Code != coreapi.CodeNotFound {
		t.Fatalf("错误码应为 not_found，实际 %q", errBody.Error.Code)
	}
	if len(stub.paths) != 0 {
		t.Fatalf("/api/v1/nope 不应落到兼容层，实际转发=%v", stub.paths)
	}
}

// 未注入兼容层时保持 W1 行为：根路径 404 为 JSON 错误体。
func TestNoLegacyKeepsJSON404(t *testing.T) {
	h := newTestHandler(t)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("无兼容层时 / 应返回 404，实际 %d", rec.Code)
	}
}
