// Package api 实现 Clash-Core 的 /api/v1 HTTP 接口层。
//
// 路由表是契约的唯一实现位置；契约测试（contract_test.go）会把它与
// pkg/api/openapi.yaml 的 paths 逐条对齐，spec 有而路由缺时测试失败。
package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/Muzi2333/clash-core/internal/platform"
	"github.com/Muzi2333/clash-core/internal/version"
	coreapi "github.com/Muzi2333/clash-core/pkg/api"
)

// Deps 是接口层的依赖项，由入口（cmd/clash-core）注入。
type Deps struct {
	// Platform 是当前平台的 SPI 适配器；为 nil 时尝试取 platform.Current()。
	Platform platform.Adapter
	// Version 为空时取 version.Get()。
	Version string
	// Commit 为空时取 version.Current().Commit。
	Commit string
	// DisplayName 为空时取环境变量 CORE_DISPLAY_NAME，未设置则为 Clash。
	DisplayName string
	// Legacy 是 W2 兼容层（旧 web 网关），挂载在回退路径上：
	// /api/v1/* 仍由本包按新契约处理，其余 /api/* 与静态资源交给 Legacy。
	// W4（UI 迁入）后逐步以 /api/v1 替换旧端点，W3 收敛后移除。
	Legacy http.Handler
}

// RouteInfo 描述一条已注册路由（供契约测试使用）。
type RouteInfo struct {
	Method string
	Path   string
}

type route struct {
	method  string
	path    string
	handler http.HandlerFunc
}

// Server 持有路由表与依赖。
type Server struct {
	deps   Deps
	routes []route
	mux    *http.ServeMux
}

// New 构建接口层，注册全部 /api/v1 路由。
func New(deps Deps) *Server {
	if deps.Platform == nil {
		if a, err := platform.Current(); err == nil {
			deps.Platform = a
		}
	}
	if deps.Version == "" {
		deps.Version = version.Get()
	}
	if deps.Commit == "" {
		deps.Commit = version.Current().Commit
	}
	if deps.DisplayName == "" {
		deps.DisplayName = platform.EnvOr("CORE_DISPLAY_NAME", "Clash")
	}

	s := &Server{deps: deps}
	s.routes = []route{
		{http.MethodGet, coreapi.BasePath + "/health", s.handleHealth},
		{http.MethodGet, coreapi.BasePath + "/runtime", s.handleRuntime},
	}

	s.mux = http.NewServeMux()
	for _, rt := range s.routes {
		rt := rt
		s.mux.HandleFunc(rt.path, func(w http.ResponseWriter, r *http.Request) {
			if r.Method != rt.method {
				writeError(w, http.StatusMethodNotAllowed, coreapi.CodeMethodNotAllowed,
					fmt.Sprintf("端点 %s 仅支持 %s", rt.path, rt.method), false)
				return
			}
			rt.handler(w, r)
		})
	}
	s.mux.HandleFunc(coreapi.BasePath+"/", s.handleNotFound)
	s.mux.HandleFunc("/", s.handleNotFound)
	return s
}

// Handler 返回带 panic 恢复的 HTTP 处理器。
// 路由优先级：/api/v1/*（新契约）> Legacy（旧湖关兼容）> 404。
func (s *Server) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				writeError(w, http.StatusInternalServerError, coreapi.CodeInternalError, "服务内部错误", false)
			}
		}()
		if s.deps.Legacy != nil && !strings.HasPrefix(r.URL.Path, coreapi.BasePath+"/") && r.URL.Path != coreapi.BasePath {
			s.deps.Legacy.ServeHTTP(w, r)
			return
		}
		s.mux.ServeHTTP(w, r)
	})
}

// Routes 返回已注册路由的副本，用于契约对齐测试。
func (s *Server) Routes() []RouteInfo {
	out := make([]RouteInfo, 0, len(s.routes))
	for _, rt := range s.routes {
		out = append(out, RouteInfo{Method: rt.method, Path: rt.path})
	}
	return out
}

func (s *Server) handleHealth(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, coreapi.Envelope[coreapi.HealthData]{
		Data: coreapi.HealthData{Status: coreapi.HealthStatusOK, Version: s.deps.Version},
	})
}

func (s *Server) handleRuntime(w http.ResponseWriter, _ *http.Request) {
	if s.deps.Platform == nil {
		writeError(w, http.StatusServiceUnavailable, coreapi.CodePlatformUnavailable, "未注册平台适配器", false)
		return
	}
	writeJSON(w, http.StatusOK, coreapi.Envelope[coreapi.RuntimeInfo]{
		Data: coreapi.RuntimeInfo{
			Platform:     string(s.deps.Platform.ID()),
			Version:      s.deps.Version,
			DisplayName:  s.deps.DisplayName,
			Capabilities: s.deps.Platform.Capabilities(),
		},
	})
}

func (s *Server) handleNotFound(w http.ResponseWriter, r *http.Request) {
	writeError(w, http.StatusNotFound, coreapi.CodeNotFound, fmt.Sprintf("端点不存在: %s", r.URL.Path), false)
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeError(w http.ResponseWriter, status int, code, message string, retryable bool) {
	writeJSON(w, status, coreapi.ErrorResponse{
		Error: coreapi.ErrorBody{Code: code, Message: message, Retryable: retryable},
	})
}
