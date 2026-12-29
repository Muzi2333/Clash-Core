package platform

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestCapabilityMatrixMatchesDesignDoc 校验 01 设计文档 §5.3 能力矩阵表与
// CapabilityMatrix 逐项一致：改文档或改矩阵任一方漏改另一方都会被 CI 拦下。
//
// 表约定：表头为「| 能力 | windows | linux | fnos | docker | android | macos | ios |」，
// 行首为反引号包裹的能力字段名（与 api.Capabilities 的 json tag 一致），
// 单元格以 ✅ 表示 true、❌ 表示 false；✅/❌ 后的说明文字忽略。
func TestCapabilityMatrixMatchesDesignDoc(t *testing.T) {
	docPath := filepath.Join("..", "..", "docs", "01-Clash-Core-设计文档.md")
	body, err := os.ReadFile(docPath)
	if err != nil {
		t.Fatalf("读取设计文档失败: %v", err)
	}
	rows, columns := parseCapabilityTable(t, string(body))
	if len(rows) == 0 {
		t.Fatal("未能从 01 设计文档 §5.3 解析出能力矩阵")
	}
	wantColumns := []PlatformID{Windows, Linux, FnOS, Docker, Android, MacOS, IOS}
	if strings.Join(columns, ",") != strings.Join(platformNames(wantColumns), ",") {
		t.Fatalf("能力矩阵表头平台列不符：得 %v", columns)
	}
	// 文档字段名与结构体 json tag 的映射。
	fieldByJSON := map[string]func(Capabilities) bool{
		"appIcons":                  func(c Capabilities) bool { return c.AppIcons },
		"appUpdates":                func(c Capabilities) bool { return c.AppUpdates },
		"hostProxyEnvironment":      func(c Capabilities) bool { return c.HostProxyEnvironment },
		"nativeFolderAuthorization": func(c Capabilities) bool { return c.FolderAuth },
		"externalCore":              func(c Capabilities) bool { return c.ExternalCore },
		"tun":                       func(c Capabilities) bool { return c.Tun },
		"bypassRouter":              func(c Capabilities) bool { return c.BypassRouter },
		"installedApps":             func(c Capabilities) bool { return c.InstalledApps },
		"foreground":                func(c Capabilities) bool { return c.Foreground },
		"autoStart":                 func(c Capabilities) bool { return c.AutoStart },
		"deepLink":                  func(c Capabilities) bool { return c.DeepLink },
		"proxyAuth":                 func(c Capabilities) bool { return c.ProxyAuth },
		"uiLanguage":                func(c Capabilities) bool { return c.UILanguage },
	}
	seen := map[string]bool{}
	for _, row := range rows {
		field, ok := fieldByJSON[row.name]
		if !ok {
			t.Fatalf("文档能力 %q 未在 api.Capabilities 中定义", row.name)
		}
		seen[row.name] = true
		for index, id := range wantColumns {
			got := field(CapabilityMatrix[id])
			if got != row.values[index] {
				t.Errorf("能力 %s 在 %s 上文档=%v 矩阵=%v，请同步 01 §5.3 与 CapabilityMatrix", row.name, id, row.values[index], got)
			}
		}
	}
	for name := range fieldByJSON {
		if !seen[name] {
			t.Errorf("api.Capabilities 字段 %s 未出现在 01 §5.3 能力矩阵表", name)
		}
	}
}

type capabilityRow struct {
	name   string
	values []bool
}

func platformNames(ids []PlatformID) []string {
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		out = append(out, strings.ToLower(string(id)))
	}
	return out
}

func parseCapabilityTable(t *testing.T, doc string) ([]capabilityRow, []string) {
	t.Helper()
	lines := strings.Split(doc, "\n")
	var (
		columns []string
		rows    []capabilityRow
		inTable bool
	)
	for _, raw := range lines {
		line := strings.TrimSpace(strings.TrimRight(raw, "\r"))
		if !strings.HasPrefix(line, "|") {
			if inTable {
				break
			}
			continue
		}
		cells := splitTableRow(line)
		if len(cells) == 0 {
			continue
		}
		if cells[0] == "能力" {
			columns = cells[1:]
			inTable = true
			continue
		}
		if !inTable {
			continue
		}
		if strings.HasPrefix(cells[0], "---") || strings.Contains(cells[0], "—") && len(cells) > 1 && strings.Trim(cells[0], "-: ") == "" {
			continue
		}
		name := strings.Trim(strings.TrimSpace(cells[0]), "`")
		if name == "" || strings.HasPrefix(name, "---") {
			continue
		}
		values := make([]bool, 0, len(cells)-1)
		for _, cell := range cells[1:] {
			cell = strings.TrimSpace(cell)
			switch {
			case strings.HasPrefix(cell, "✅"):
				values = append(values, true)
			case strings.HasPrefix(cell, "❌"):
				values = append(values, false)
			default:
				t.Fatalf("能力 %s 的单元格 %q 无法识别（应为 ✅ 或 ❌ 开头）", name, cell)
			}
		}
		if len(values) != len(columns) {
			t.Fatalf("能力 %s 的列数 %d 与表头 %d 不一致", name, len(values), len(columns))
		}
		rows = append(rows, capabilityRow{name: name, values: values})
	}
	return rows, columns
}

func splitTableRow(line string) []string {
	line = strings.TrimPrefix(line, "|")
	line = strings.TrimSuffix(line, "|")
	parts := strings.Split(line, "|")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		out = append(out, strings.TrimSpace(part))
	}
	return out
}
