package privileged

import (
	"context"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

// listenTestHelper 按平台启动一个本地 helper（Unix socket / Windows 回环 TCP），
// 返回客户端应配置的 SocketPath 与关闭函数。
func listenTestHelper(t *testing.T, handler http.Handler) (string, func()) {
	t.Helper()
	var (
		listener net.Listener
		err      error
		address  string
	)
	if runtime.GOOS == "windows" {
		listener, err = net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		address = listener.Addr().String()
	} else {
		directory := t.TempDir()
		address = filepath.Join(directory, "helper.sock")
		listener, err = net.Listen("unix", address)
		if err != nil {
			t.Fatal(err)
		}
	}
	server := &http.Server{Handler: handler}
	go server.Serve(listener)
	return address, func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = server.Shutdown(ctx)
	}
}

func TestGetJSONOverUnixSocket(t *testing.T) {
	address, stop := listenTestHelper(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/config/proxy-group-order" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`{"order":["A"]}`))
	}))
	defer stop()
	var payload struct {
		Order []string `json:"order"`
	}
	if err := (Client{SocketPath: address}).GetJSON(context.Background(), "/config/proxy-group-order", &payload); err != nil {
		t.Fatal(err)
	}
	if len(payload.Order) != 1 || payload.Order[0] != "A" {
		t.Fatalf("unexpected payload: %#v", payload)
	}
}

func TestClientSendsBearerToken(t *testing.T) {
	const token = "test-helper-token"
	var got string
	address, stop := listenTestHelper(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Get("Authorization")
		if !CheckAuth(got, token) {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":"unauthorized"}`))
			return
		}
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer stop()

	// 显式 Token 字段。
	var payload map[string]any
	if err := (Client{SocketPath: address, Token: token}).GetJSON(context.Background(), "/status", &payload); err != nil {
		t.Fatalf("带正确 token 应成功: %v", err)
	}
	if got != "Bearer "+token {
		t.Fatalf("Authorization 头应为 Bearer token，实际 %q", got)
	}

	// 错误的 token → 返回服务端错误信息。
	if err := (Client{SocketPath: address, Token: "wrong"}).GetJSON(context.Background(), "/status", nil); err == nil {
		t.Fatal("错误 token 应失败")
	}

	// 未显式设置时回退环境变量。
	t.Setenv(TokenEnv, token)
	if err := (Client{SocketPath: address}).GetJSON(context.Background(), "/status", nil); err != nil {
		t.Fatalf("环境变量 token 应生效: %v", err)
	}
}

func TestCheckAuth(t *testing.T) {
	if !CheckAuth("", "") {
		t.Fatal("空 token 应放行")
	}
	if !CheckAuth("Bearer abc", "abc") {
		t.Fatal("匹配的 Bearer token 应通过")
	}
	if CheckAuth("Bearer abc", "xyz") || CheckAuth("", "xyz") || CheckAuth("Basic abc", "abc") {
		t.Fatal("不匹配或不规范的 Authorization 应被拒绝")
	}
}

func TestHelperTCPAddressWindows(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("仅 Windows 使用回环 TCP 拨号")
	}
	cases := map[string]string{
		"":                    DefaultHelperAddr,
		`\\\\.\\pipe\\helper`: DefaultHelperAddr,
		"127.0.0.1:18000":     "127.0.0.1:18000",
		"[::1]:18000":         "[::1]:18000",
		"/tmp/legacy.sock":    DefaultHelperAddr,
	}
	for input, want := range cases {
		if got := HelperTCPAddress(input); got != want {
			t.Fatalf("HelperTCPAddress(%q)=%q，期望 %q", input, got, want)
		}
	}
}

var _ = os.Getenv
