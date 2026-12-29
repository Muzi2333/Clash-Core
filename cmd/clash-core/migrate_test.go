package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/Muzi2333/clash-core/internal/platform"
)

func writeTestFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func makeLegacyFixture(t *testing.T) string {
	t.Helper()
	from := t.TempDir()
	writeTestFile(t, filepath.Join(from, "etc", "settings.json"), `{"mixed-port":7890}`)
	writeTestFile(t, filepath.Join(from, "etc", "config.yaml"), "port: 7890\n")
	writeTestFile(t, filepath.Join(from, "etc", "profiles", "sub-1.yaml"), "proxies: []\n")
	writeTestFile(t, filepath.Join(from, "etc", "backups", "2026-12-01.yaml"), "port: 7890\n")
	writeTestFile(t, filepath.Join(from, "var", "traffic-totals.json"), `{"up":1}`)
	// 运行时缓存与内核产物必须被排除
	writeTestFile(t, filepath.Join(from, "var", "managed-core", "mihomo.exe"), "binary")
	writeTestFile(t, filepath.Join(from, "var", "core-stage", "pending.zip"), "zip")
	writeTestFile(t, filepath.Join(from, "var", "mihomo.log"), "old logs")
	return from
}

func TestMigrateDryRun(t *testing.T) {
	from := makeLegacyFixture(t)
	to := filepath.Join(t.TempDir(), "new-root")

	var out, errOut bytes.Buffer
	code := run(context.Background(), []string{"migrate", "--from", from, "--to", to, "--dry-run", "--json"}, &out, &errOut)
	if code != 0 {
		t.Fatalf("dry-run 应返回 0，实际 %d，stderr=%s", code, errOut.String())
	}
	var report migrateReport
	if err := json.Unmarshal(out.Bytes(), &report); err != nil {
		t.Fatalf("解析 dry-run 报告失败: %v，输出=%s", err, out.String())
	}
	if !report.DryRun || report.Copied != 5 || report.Skipped != 0 {
		t.Fatalf("dry-run 报告异常: %+v", report)
	}
	want := []string{
		"etc/backups/2026-12-01.yaml",
		"etc/config.yaml",
		"etc/profiles/sub-1.yaml",
		"etc/settings.json",
		"var/traffic-totals.json",
	}
	got := make([]string, 0, len(report.Files))
	for _, f := range report.Files {
		got = append(got, f.Path)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("迁移清单不符: got %v, want %v", got, want)
	}
	if _, err := os.Stat(to); !os.IsNotExist(err) {
		t.Fatalf("dry-run 不应创建目标目录 %s", to)
	}
}

func TestMigrateCopiesAndSkipsConflicts(t *testing.T) {
	from := makeLegacyFixture(t)
	to := t.TempDir()
	writeTestFile(t, filepath.Join(to, "etc", "settings.json"), `{"mixed-port":9090}`)

	var out, errOut bytes.Buffer
	code := run(context.Background(), []string{"migrate", "--from", from, "--to", to}, &out, &errOut)
	if code != 0 {
		t.Fatalf("migrate 应返回 0，实际 %d，stderr=%s", code, errOut.String())
	}
	body, err := os.ReadFile(filepath.Join(to, "etc", "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != `{"mixed-port":9090}` {
		t.Fatalf("冲突文件不应被覆盖，实际 %q", body)
	}
	body, err = os.ReadFile(filepath.Join(to, "etc", "profiles", "sub-1.yaml"))
	if err != nil || string(body) != "proxies: []\n" {
		t.Fatalf("配置文件未正确迁移: body=%q err=%v", body, err)
	}
	body, err = os.ReadFile(filepath.Join(to, "var", "traffic-totals.json"))
	if err != nil || string(body) != `{"up":1}` {
		t.Fatalf("状态文件未正确迁移: body=%q err=%v", body, err)
	}
	for _, excluded := range []string{
		filepath.Join(to, "var", "managed-core", "mihomo.exe"),
		filepath.Join(to, "var", "core-stage", "pending.zip"),
		filepath.Join(to, "var", "mihomo.log"),
	} {
		if _, err := os.Lstat(excluded); !os.IsNotExist(err) {
			t.Fatalf("运行时产物不应被迁移: %s", excluded)
		}
	}

	raw, err := os.ReadFile(filepath.Join(to, "etc", migrateReportName))
	if err != nil {
		t.Fatalf("迁移报告缺失: %v", err)
	}
	var report migrateReport
	if err := json.Unmarshal(raw, &report); err != nil {
		t.Fatalf("解析迁移报告失败: %v", err)
	}
	if report.Copied != 4 || report.Skipped != 1 {
		t.Fatalf("报告计数异常: %+v", report)
	}
	var skipped []string
	for _, f := range report.Files {
		if f.Status == "skipped" {
			skipped = append(skipped, f.Path)
		}
	}
	if !reflect.DeepEqual(skipped, []string{"etc/settings.json"}) {
		t.Fatalf("跳过清单异常: %v", skipped)
	}
}

func TestMigrateRejectsUnsafeSourceWithoutTouchingTarget(t *testing.T) {
	from := makeLegacyFixture(t)
	to := t.TempDir()
	link := filepath.Join(from, "etc", "profiles", "link.yaml")
	if err := os.Symlink(filepath.Join(from, "etc", "settings.json"), link); err != nil {
		t.Skipf("当前环境无法创建符号链接: %v", err)
	}
	var out, errOut bytes.Buffer
	code := run(context.Background(), []string{"migrate", "--from", from, "--to", to}, &out, &errOut)
	if code != 1 || !strings.Contains(errOut.String(), "符号链接") {
		t.Fatalf("应拒绝符号链接并返回 1，code=%d stderr=%s", code, errOut.String())
	}
	entries, err := os.ReadDir(to)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("失败时目标目录应为空，实际 %d 项", len(entries))
	}
}

func TestMigrateMissingFrom(t *testing.T) {
	var out, errOut bytes.Buffer
	code := run(context.Background(), []string{"migrate", "--from", filepath.Join(t.TempDir(), "missing"), "--to", t.TempDir()}, &out, &errOut)
	if code != 1 {
		t.Fatalf("缺失旧目录应返回 1，实际 %d", code)
	}
}

func TestDefaultLegacyDir(t *testing.T) {
	t.Setenv("APPDATA", `C:\Users\test\AppData\Roaming`)
	if got := defaultLegacyDir(platform.Windows); got != filepath.Join(`C:\Users\test\AppData\Roaming`, "com.clashmanager.desktop") {
		t.Fatalf("Windows 旧目录推导异常: %s", got)
	}
	if got := defaultLegacyDir(platform.FnOS); got != "/var/apps/clash-for-fnos" {
		t.Fatalf("FnOS 旧目录推导异常: %s", got)
	}
	if got := defaultLegacyDir(platform.Android); got != "" {
		t.Fatalf("未知平台不应有默认旧目录: %s", got)
	}
}
