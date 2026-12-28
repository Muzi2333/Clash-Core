package version

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// TestDefaultVersionMatchesVersionFile 防止代码内默认版本与仓库根 VERSION 漂移。
func TestDefaultVersionMatchesVersionFile(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "VERSION"))
	if err != nil {
		t.Fatalf("读取仓库根 VERSION 失败: %v", err)
	}
	if got := strings.TrimSpace(string(data)); got != DefaultVersion {
		t.Fatalf("VERSION 文件为 %q，与 DefaultVersion %q 不一致，请同步修改", got, DefaultVersion)
	}
}

func resetVersions() {
	curVersion = DefaultVersion
	curCommit = DefaultCommit
}

func TestSetIgnoresEmptyValues(t *testing.T) {
	resetVersions()
	t.Cleanup(resetVersions)

	Set("", "")
	if Get() != DefaultVersion {
		t.Fatalf("空值不应覆盖版本，实际 %q", Get())
	}
	if Current().Commit != DefaultCommit {
		t.Fatalf("空值不应覆盖 commit，实际 %q", Current().Commit)
	}
}

func TestSetOverridesAndTrims(t *testing.T) {
	resetVersions()
	t.Cleanup(resetVersions)

	Set(" 0.2.0 ", " abc123 ")
	info := Current()
	if info.Version != "0.2.0" {
		t.Fatalf("Version 应为 0.2.0，实际 %q", info.Version)
	}
	if info.Commit != "abc123" {
		t.Fatalf("Commit 应为 abc123，实际 %q", info.Commit)
	}
	if Get() != "0.2.0" {
		t.Fatalf("Get 应返回 0.2.0，实际 %q", Get())
	}
	if info.GoVersion != runtime.Version() || info.GOOS != runtime.GOOS || info.GOARCH != runtime.GOARCH {
		t.Fatalf("运行环境信息不符：%+v", info)
	}
}
