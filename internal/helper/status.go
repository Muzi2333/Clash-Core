package helper

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/Muzi2333/clash-core/internal/configyaml"
)

var (
	unsafePathPrefixes = []string{"/proc/", "/sys/", "/dev/"}
	versionPattern     = regexp.MustCompile(`v?\d+\.\d+\.\d+`)
)

// safeSystemConfigs 是允许 helper 读取的系统级 Mihomo 配置白名单（PathGuard）。
var safeSystemConfigs = map[string]bool{
	"/etc/mihomo/config.yaml":           true,
	"/etc/clash/config.yaml":            true,
	"/usr/local/etc/mihomo/config.yaml": true,
	"/usr/local/etc/clash/config.yaml":  true,
	"/opt/mihomo/config.yaml":           true,
	"/var/lib/mihomo/config.yaml":       true,
	"/root/.config/mihomo/config.yaml":  true,
	"/root/.config/clash/config.yaml":   true,
}

func (h *Server) allowedPath(input string) (string, error) {
	path := filepath.Clean(strings.TrimSpace(input))
	if !filepath.IsAbs(path) {
		return "", fail(400, "配置路径不安全")
	}
	for _, prefix := range unsafePathPrefixes {
		if strings.HasPrefix(path, prefix) {
			return "", fail(400, "配置路径不安全")
		}
	}
	proc := h.primary()
	if path == h.config.managedConfig || safeSystemConfigs[path] || (proc != nil && path == proc.ConfigPath) {
		return path, nil
	}
	return "", fail(403, "不允许读取该系统路径")
}

func (h *Server) inspectPath(input string) (map[string]any, error) {
	path, err := h.allowedPath(input)
	if err != nil {
		return nil, err
	}
	stat, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return map[string]any{"exists": false, "readable": false, "permissionDenied": false}, nil
	}
	if err != nil {
		return map[string]any{"exists": true, "readable": false, "permissionDenied": errors.Is(err, os.ErrPermission)}, nil
	}
	real, _ := filepath.EvalSymlinks(path)
	return map[string]any{"exists": stat.Mode().IsRegular(), "readable": stat.Mode().IsRegular(), "permissionDenied": false, "size": stat.Size(), "mtime": stat.ModTime().UnixMilli(), "realPath": real, "dev": 0, "ino": 0}, nil
}

func (h *Server) readPath(input string) (map[string]any, error) {
	path, err := h.allowedPath(input)
	if err != nil {
		return nil, err
	}
	body, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if len(body) > maxBody {
		return nil, fail(413, "配置文件过大")
	}
	return map[string]any{"content": string(body), "path": path}, nil
}

func (h *Server) activeRaw() (map[string]any, error) {
	return readProcessConfig(h.primary())
}

func readProcessConfig(proc *processInfo) (map[string]any, error) {
	if proc == nil || proc.ConfigPath == "" || proc.ConfigPath == "." {
		return nil, fail(409, "无法定位 Mihomo 启动配置")
	}
	info, err := os.Stat(proc.ConfigPath)
	if err != nil {
		return nil, fmt.Errorf("无法读取 Mihomo 启动配置 %s: %w", proc.ConfigPath, err)
	}
	if !info.Mode().IsRegular() {
		return nil, fail(409, "Mihomo 启动配置路径不是普通文件，请检查外部 Core 的启动参数")
	}
	body, err := os.ReadFile(proc.ConfigPath)
	if err != nil {
		return nil, err
	}
	mode := "external"
	if proc.Managed {
		mode = "managed"
	}
	return map[string]any{"content": string(body), "path": proc.ConfigPath, "pid": proc.PID, "mode": mode}, nil
}

func (h *Server) proxyGroupOrder() (map[string]any, error) {
	active, err := h.activeRaw()
	if err != nil {
		return map[string]any{"configPath": nil, "order": []string{}}, nil
	}
	raw, _ := active["content"].(string)
	order := configyaml.ProxyGroupOrder(raw)
	return map[string]any{"ok": true, "configPath": active["path"], "order": order}, nil
}

func parseController(raw string) (string, string, int) {
	controller := "127.0.0.1:9090"
	secret := ""
	mixed := 7890
	for _, line := range strings.Split(raw, "\n") {
		trim := strings.TrimSpace(line)
		if strings.HasPrefix(trim, "external-controller:") {
			controller = strings.Trim(strings.TrimSpace(strings.TrimPrefix(trim, "external-controller:")), "\"'")
			if strings.HasPrefix(controller, ":") {
				controller = "127.0.0.1" + controller
			}
		}
		if strings.HasPrefix(trim, "secret:") {
			secret = strings.Trim(strings.TrimSpace(strings.TrimPrefix(trim, "secret:")), "\"'")
		}
		if strings.HasPrefix(trim, "mixed-port:") {
			mixed, _ = strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(trim, "mixed-port:")))
		}
	}
	return controller, secret, mixed
}

func readVersion(binary string) string {
	if binary == "" {
		return ""
	}
	out, _ := exec.Command(binary, "-v").CombinedOutput()
	return versionPattern.FindString(string(out))
}

// managedPortConflict 检查托管内核声明的端口是否被其他程序占用。
// 仅返回 EADDRINUSE 类冲突；配置读取失败或端口空闲时返回 nil。
//
// 托管内核仍在运行时端口必然被它自己监听，checkManagedPorts 的试绑必然返回
// EADDRINUSE；此时冲突检测无意义，会把自己误报成「端口被占用」。因此只有
// 托管进程不存在（未启动或已退出）时才做该探测。
func (h *Server) managedPortConflict() error {
	if h.readMode() == "external" {
		return nil
	}
	if proc := h.managedProcess(); proc != nil {
		return nil
	}
	err := h.checkManagedPorts()
	if err == nil || !strings.Contains(err.Error(), "端口占用") {
		return nil
	}
	return err
}

// reconcileBootstrap 让 bootstrap 快照与真实托管内核进程一致。
// 托管内核在启动后异常退出（例如旧版客户端抢占 9090/7890）时，内存快照
// 仍可能停留在 "ready"：UI 会一边显示"已运行"，一边显示"Core 已停止"。
func (h *Server) reconcileBootstrap(managedProc *processInfo, mode string) map[string]any {
	snapshot := h.bootstrapSnapshot()
	if snapshot == nil {
		snapshot = map[string]any{}
	}
	state, _ := snapshot["state"].(string)
	if state != "ready" || mode == "external" || managedProc != nil {
		return snapshot
	}
	message := "托管 Mihomo Core 已退出，请点击「重新检测并启用」"
	detail := message
	if conflict := h.managedPortConflict(); conflict != nil {
		message = "托管内核无法运行：端口被其他程序占用，请退出旧版客户端或点击「修改端口」后重试"
		detail = conflict.Error()
	}
	snapshot["state"] = "error"
	snapshot["message"] = message
	snapshot["error"] = detail
	snapshot["progress"] = 0
	delete(snapshot, "pid")
	return snapshot
}

func (h *Server) systemStatus(ctx context.Context) (map[string]any, error) {
	proc := h.primary()
	managedProc := h.managedProcess()
	mode := h.readMode()
	elevated := false
	if elevation := h.adapter.Elevation(); elevation.Elevated {
		elevated = true
	}
	bootstrap := h.reconcileBootstrap(managedProc, mode)
	result := map[string]any{
		"privileged": elevated, "available": true, "mode": mode, "coreMode": mode,
		"effectiveMode": h.effectiveMode(),
		"bootstrap":     bootstrap, "canRestartService": managedProc != nil, "managedMixedPort": 7890,
		"running": proc != nil, "managedRunning": managedProc != nil,
	}
	if run, err := h.loadRunIntent(); err == nil {
		result["coreRunIntent"] = run
	}
	if conflict := h.managedPortConflict(); conflict != nil {
		result["portConflict"] = conflict.Error()
	}
	if proc != nil {
		result["pid"], result["binaryPath"], result["configPath"], result["binaryVersion"] = proc.PID, proc.Exe, proc.ConfigPath, readVersion(proc.Exe)
	}
	if proc != nil && !proc.Managed && proc.ConfigPath != "" && proc.ConfigPath != "." {
		if raw, err := os.ReadFile(proc.ConfigPath); err == nil {
			controller, secret, _ := parseController(string(raw))
			host, port, splitErr := net.SplitHostPort(controller)
			if splitErr == nil && (host == "0.0.0.0" || host == "::" || host == "") {
				controller = net.JoinHostPort("127.0.0.1", port)
			}
			result["detectedController"], result["detectedSecret"], result["detectedSecretPresent"] = "http://"+controller, secret, true
		}
	}
	if raw, err := os.ReadFile(h.config.managedConfig); err == nil {
		controller, secret, mixed := parseController(string(raw))
		result["managedController"], result["managedSecret"], result["managedMixedPort"] = "http://"+controller, secret, mixed
	}
	return result, nil
}
