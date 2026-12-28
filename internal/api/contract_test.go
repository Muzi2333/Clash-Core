package api

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// TestRoutesMatchOpenAPISpec 确保 /api/v1 路由表与 pkg/api/openapi.yaml 的 paths 完全一致：
// 规范里有的操作必须已实现，路由表里有的操作也必须写进规范。
func TestRoutesMatchOpenAPISpec(t *testing.T) {
	specPath := filepath.Join("..", "..", "pkg", "api", "openapi.yaml")
	data, err := os.ReadFile(specPath)
	if err != nil {
		t.Fatalf("读取 OpenAPI 规范失败: %v", err)
	}

	specOps := parseSpecOperations(string(data))
	if len(specOps) == 0 {
		t.Fatal("未能从 openapi.yaml 解析出任何操作，请检查规范格式")
	}

	s := New(Deps{Platform: fakeAdapter{}})
	var routeOps []string
	for _, rt := range s.Routes() {
		routeOps = append(routeOps, rt.Method+" "+rt.Path)
	}

	sort.Strings(specOps)
	sort.Strings(routeOps)
	if strings.Join(specOps, "\n") != strings.Join(routeOps, "\n") {
		t.Fatalf("OpenAPI 规范与路由表不一致：\n规范:\n%s\n路由:\n%s",
			strings.Join(specOps, "\n"), strings.Join(routeOps, "\n"))
	}
}

// parseSpecOperations 从 openapi.yaml 的 paths 段提取 "METHOD /path"。
// 采用最小缩进解析（不引入 YAML 依赖）：paths: 下缩进 2 的 "/..." 为路径，
// 缩进 4 的 get/post/... 为方法；顶级节点（indent 0）出现即结束 paths 段。
func parseSpecOperations(content string) []string {
	var ops []string
	inPaths := false
	curPath := ""
	for _, raw := range strings.Split(content, "\n") {
		line := strings.TrimRight(raw, "\r")
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		indent := len(line) - len(strings.TrimLeft(line, " "))
		if indent == 0 {
			inPaths = trimmed == "paths:"
			curPath = ""
			continue
		}
		if !inPaths {
			continue
		}
		switch {
		case indent == 2 && strings.HasPrefix(trimmed, "/") && strings.HasSuffix(trimmed, ":"):
			curPath = strings.TrimSuffix(trimmed, ":")
		case indent == 4 && curPath != "":
			key := strings.TrimSuffix(trimmed, ":")
			switch key {
			case "get", "post", "put", "patch", "delete", "head", "options":
				ops = append(ops, strings.ToUpper(key)+" "+curPath)
			}
		}
	}
	return ops
}
