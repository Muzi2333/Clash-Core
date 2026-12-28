package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Muzi2333/clash-core/internal/version"
	coreapi "github.com/Muzi2333/clash-core/pkg/api"
)

func TestRunUnknownCommand(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := run(context.Background(), []string{"nope"}, &out, &errOut); code != 2 {
		t.Fatalf("未知子命令应返回 2，实际 %d", code)
	}
	if !strings.Contains(errOut.String(), "未知子命令") {
		t.Fatalf("stderr 应提示未知子命令，实际: %q", errOut.String())
	}
}

func TestRunHelp(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := run(context.Background(), []string{"help"}, &out, &errOut); code != 0 {
		t.Fatalf("help 应返回 0，实际 %d", code)
	}
	if !strings.Contains(out.String(), "用法: clash-core") {
		t.Fatalf("stdout 应包含用法说明，实际: %q", out.String())
	}
}

func TestVersionCommandJSON(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := run(context.Background(), []string{"version", "--json"}, &out, &errOut); code != 0 {
		t.Fatalf("version --json 应返回 0，实际 %d，stderr=%s", code, errOut.String())
	}
	var info version.Info
	if err := json.Unmarshal(out.Bytes(), &info); err != nil {
		t.Fatalf("解析 version 输出失败: %v，输出=%s", err, out.String())
	}
	if info.Version == "" || info.GOOS == "" || info.GOARCH == "" {
		t.Fatalf("版本信息不完整：%+v", info)
	}
}

func TestServeHelperRoleNotImplemented(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := run(context.Background(), []string{"serve", "--role=helper"}, &out, &errOut); code != 1 {
		t.Fatalf("helper 角色未实现应返回 1，实际 %d", code)
	}
	if !strings.Contains(errOut.String(), "helper") {
		t.Fatalf("stderr 应说明 helper 角色状态，实际: %q", errOut.String())
	}
}

func TestServeUnknownRole(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := run(context.Background(), []string{"serve", "--role=bogus"}, &out, &errOut); code != 2 {
		t.Fatalf("未知角色应返回 2，实际 %d", code)
	}
}

func TestServeWebEndToEnd(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	t.Setenv("CORE_CONFIG_DIR", t.TempDir())
	t.Setenv("CORE_STATE_DIR", t.TempDir())
	t.Setenv("CORE_RUNTIME_DIR", t.TempDir())
	t.Setenv("CORE_PUBLIC_DIR", "")
	t.Setenv("PUBLIC_DIR", "")
	t.Setenv("APP_DIR", "")
	// 让测试在任意平台（CI 为 linux）都把本机回环视为受信入口。
	t.Setenv("CORE_LOCAL_TRUSTED", "1")

	ready := make(chan string, 1)
	var out, errOut bytes.Buffer
	done := make(chan int, 1)
	go func() {
		done <- runWeb(ctx, serveOptions{
			role:    "web",
			listen:  "127.0.0.1:0",
			onReady: func(addr string) { ready <- addr },
		}, &out, &errOut)
	}()

	var addr string
	select {
	case addr = <-ready:
	case <-time.After(5 * time.Second):
		t.Fatal("web 服务未在 5 秒内就绪")
	}

	resp, err := http.Get("http://" + addr + "/api/v1/health")
	if err != nil {
		t.Fatalf("请求 /api/v1/health 失败: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("health 状态码应为 200，实际 %d", resp.StatusCode)
	}
	var health coreapi.Envelope[coreapi.HealthData]
	if err := json.NewDecoder(resp.Body).Decode(&health); err != nil {
		t.Fatalf("解析 health 响应失败: %v", err)
	}
	if health.Data.Status != coreapi.HealthStatusOK || health.Data.Version == "" {
		t.Fatalf("health 响应不符：%+v", health.Data)
	}

	resp2, err := http.Get("http://" + addr + "/api/v1/runtime")
	if err != nil {
		t.Fatalf("请求 /api/v1/runtime 失败: %v", err)
	}
	defer resp2.Body.Close()
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("runtime 状态码应为 200，实际 %d", resp2.StatusCode)
	}
	var runtimeInfo coreapi.Envelope[coreapi.RuntimeInfo]
	if err := json.NewDecoder(resp2.Body).Decode(&runtimeInfo); err != nil {
		t.Fatalf("解析 runtime 响应失败: %v", err)
	}
	if runtimeInfo.Data.Platform == "" || runtimeInfo.Data.Version == "" || runtimeInfo.Data.DisplayName == "" {
		t.Fatalf("runtime 响应不完整：%+v", runtimeInfo.Data)
	}

	// W2b：旧 /api/* 兼容路径仍由 legacy 网关提供（与 /api/v1 契约共存）。
	legacyResp, err := http.Get("http://" + addr + "/api/health")
	if err != nil {
		t.Fatalf("请求旧 /api/health 失败: %v", err)
	}
	defer legacyResp.Body.Close()
	if legacyResp.StatusCode != http.StatusOK {
		t.Fatalf("旧 /api/health 状态码应为 200，实际 %d", legacyResp.StatusCode)
	}
	var legacyHealth struct {
		OK      bool   `json:"ok"`
		App     string `json:"app"`
		Version string `json:"version"`
	}
	if err := json.NewDecoder(legacyResp.Body).Decode(&legacyHealth); err != nil {
		t.Fatalf("解析旧 /api/health 失败: %v", err)
	}
	if !legacyHealth.OK || legacyHealth.App == "" || legacyHealth.Version == "" {
		t.Fatalf("旧 /api/health 响应不符：%+v", legacyHealth)
	}

	// 旧 /api/config/raw：Windows 本地受信入口免登录，应返回 200（无配置时为占位 YAML）。
	rawResp, err := http.Get("http://" + addr + "/api/config/raw")
	if err != nil {
		t.Fatalf("请求旧 /api/config/raw 失败: %v", err)
	}
	defer rawResp.Body.Close()
	if rawResp.StatusCode != http.StatusOK {
		t.Fatalf("旧 /api/config/raw 在本地受信入口应返回 200，实际 %d", rawResp.StatusCode)
	}

	cancel()
	select {
	case code := <-done:
		if code != 0 {
			t.Fatalf("优雅停止应返回 0，实际 %d，stderr=%s", code, errOut.String())
		}
	case <-time.After(5 * time.Second):
		t.Fatal("web 服务未在 5 秒内退出")
	}
}

func TestDoctorCommand(t *testing.T) {
	t.Setenv("CORE_CONFIG_DIR", t.TempDir())
	t.Setenv("CORE_STATE_DIR", t.TempDir())
	t.Setenv("CORE_RUNTIME_DIR", t.TempDir())

	var out, errOut bytes.Buffer
	if code := run(context.Background(), []string{"doctor"}, &out, &errOut); code != 0 {
		t.Fatalf("doctor 应返回 0，实际 %d，输出=%s stderr=%s", code, out.String(), errOut.String())
	}
	var report doctorReport
	if err := json.Unmarshal(out.Bytes(), &report); err != nil {
		t.Fatalf("解析 doctor 输出失败: %v，输出=%s", err, out.String())
	}
	if report.Platform == "" || report.CoreBinary == "" {
		t.Fatalf("doctor 报告缺少平台信息：%+v", report)
	}
	if len(report.Checks) != 3 {
		t.Fatalf("doctor 应有 3 个目录检查项，实际 %d", len(report.Checks))
	}
	for _, c := range report.Checks {
		if !c.OK {
			t.Fatalf("检查项 %s 未通过: %s", c.Name, c.Message)
		}
	}
}
