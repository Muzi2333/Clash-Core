package helper

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/Muzi2333/clash-core/internal/platform"
)

// processInfo 描述一个内核进程（旧 helper 的同名结构，新增平台 SPI 映射）。
type processInfo struct {
	PID                        int
	Exe, ConfigPath, ConfigDir string
	Managed                    bool
}

func optionalConfigDir(path string) string {
	if path == "" {
		return ""
	}
	return filepath.Dir(path)
}

func cleanOptionalPath(path string) string {
	if strings.TrimSpace(path) == "" {
		return ""
	}
	return filepath.Clean(path)
}

// managedExecutable 判断进程可执行文件是否就是托管内核路径。
// Linux 在可执行文件被原子替换后 /proc/PID/exe 会带 " (deleted)" 后缀；
// Windows 路径大小写不敏感。
func (h *Server) managedExecutable(exe, managedPath string) bool {
	if exe == "" || managedPath == "" {
		return false
	}
	exe = strings.TrimSuffix(exe, " (deleted)")
	if h.isWindows() {
		return strings.EqualFold(filepath.Clean(exe), filepath.Clean(managedPath))
	}
	return filepath.Clean(exe) == filepath.Clean(managedPath)
}

// signalProcess 通过平台 SPI 执行探测 / 优雅终止 / 强制终止。
func (h *Server) signalProcess(pid int, sig platform.Signal) error {
	if h.process == nil {
		return errors.New("当前平台不支持进程管理")
	}
	return h.process.Signal(pid, sig)
}

// processes 枚举本机疑似内核进程并映射为内部结构。
func (h *Server) processes() []processInfo {
	if h.process == nil {
		return nil
	}
	items, err := h.process.List(context.Background())
	if err != nil {
		return nil
	}
	out := make([]processInfo, 0, len(items))
	for _, item := range items {
		info := processInfo{
			PID:        item.PID,
			Exe:        item.Executable,
			ConfigPath: cleanOptionalPath(item.ConfigPath),
			ConfigDir:  cleanOptionalPath(item.ConfigDir),
			Managed:    item.Managed,
		}
		if item.Managed {
			// Windows 的 SPI List 不填配置路径；托管内核约定使用托管配置。
			if info.ConfigPath == "" {
				info.ConfigPath = h.config.managedConfig
			}
			if info.ConfigDir == "" {
				info.ConfigDir = h.config.managedConfigDir
			}
			info.Exe = h.config.managedCore
		}
		out = append(out, info)
	}
	if h.isWindows() {
		// Linux 的 /proc cmdline 能拿到外部内核的配置路径；Windows 的旧实现
		// 同样只对托管进程补全，这里保持一致。
		for index := range out {
			if out[index].Managed {
				continue
			}
			out[index].ConfigPath = ""
			out[index].ConfigDir = ""
		}
	}
	return out
}

// managedProcess 依据 PID 文件与可执行路径确认托管内核仍在运行。
func (h *Server) managedProcess() *processInfo {
	body, err := os.ReadFile(h.config.managedPID)
	if err != nil {
		return nil
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(body)))
	if err != nil || pid <= 0 {
		return nil
	}
	if err := h.signalProcess(pid, platform.SignalProbe); err != nil && !permissionError(err) {
		return nil
	}
	exe := ""
	if h.process != nil {
		if path, err := h.process.ExecutablePath(pid); err == nil {
			exe = path
		}
	}
	if !h.managedExecutable(exe, h.config.managedCore) {
		return nil
	}
	return &processInfo{PID: pid, Exe: h.config.managedCore, ConfigPath: h.config.managedConfig, ConfigDir: h.config.managedConfigDir, Managed: true}
}

// primary 返回当前模式下的主内核进程（优先托管内核，其次外部内核）。
func (h *Server) primary() *processInfo {
	mode := h.readMode()
	if mode != "external" {
		if managed := h.managedProcess(); managed != nil {
			return managed
		}
	}
	return selectProcess(h.processes(), mode)
}

func selectProcess(items []processInfo, mode string) *processInfo {
	for index := range items {
		item := items[index]
		if mode == "managed" && item.Managed {
			return &item
		}
		if mode == "external" && !item.Managed {
			return &item
		}
	}
	return nil
}

// externalInstallation 在未发现外部内核进程时，按已知路径静态探测外部安装。
func (h *Server) externalInstallation() *processInfo {
	for _, proc := range h.processes() {
		if !proc.Managed {
			copy := proc
			return &copy
		}
	}
	if h.isWindows() {
		return nil
	}
	for _, binary := range []string{"/usr/local/bin/mihomo", "/usr/bin/mihomo", "/opt/mihomo/mihomo", "/usr/local/bin/clash-meta", "/usr/bin/clash-meta"} {
		if stat, err := os.Stat(binary); err == nil && stat.Mode().IsRegular() {
			configs := []string{"/etc/mihomo/config.yaml", "/etc/clash/config.yaml", "/usr/local/etc/mihomo/config.yaml", "/opt/mihomo/config.yaml"}
			configPath := ""
			for _, candidate := range configs {
				if fileExists(candidate) {
					configPath = candidate
					break
				}
			}
			return &processInfo{Exe: binary, ConfigPath: configPath, ConfigDir: optionalConfigDir(configPath)}
		}
	}
	return nil
}

func (h *Server) readMode() string {
	var data struct {
		Mode string `json:"mode"`
	}
	body, _ := os.ReadFile(h.config.coreModeFile)
	_ = json.Unmarshal(body, &data)
	if data.Mode == "external" || data.Mode == "managed" {
		return data.Mode
	}
	return "managed"
}

func (h *Server) writeMode(mode string) error {
	body, _ := json.MarshalIndent(map[string]any{"mode": mode, "updatedAt": time.Now().UnixMilli()}, "", "  ")
	return atomicWrite(h.config.coreModeFile, body, 0o600)
}

// ensureManagedConfig 在托管配置缺失时生成最小可用配置（随机 secret）。
func (h *Server) ensureManagedConfig() error {
	if _, err := os.Stat(h.config.managedConfig); err == nil {
		return nil
	}
	secret := randomID()
	content := fmt.Sprintf("mixed-port: 7890\nallow-lan: false\nmode: rule\nlog-level: info\nexternal-controller: 127.0.0.1:9090\nsecret: %q\n", secret)
	// standalone 部署（Windows/Linux 桌面）附带 TUN 段；auto-redirect 仅在
	// 桌面 Unix 生效，Windows 关闭以免走 nftables/iptables 路径；Android 为
	// VpnService fd 注入模式（AutoRoute=false），auto-redirect 必须关闭，否则
	// sing_tun.New 报 "`auto-route` is required by `auto-redirect`"。
	autoRedirect := "true"
	if h.isWindows() || h.adapter.ID() == platform.Android {
		autoRedirect = "false"
	}
	content += "tun:\n  enable: false\n  stack: mixed\n  auto-route: true\n  auto-redirect: " + autoRedirect + "\n  auto-detect-interface: true\n"
	return atomicWrite(h.config.managedConfig, []byte(content), 0o640)
}

// isAddrInUse 识别各平台端口占用错误。Windows 的 WSAEADDRINUSE(10048)
// 与 syscall.EADDRINUSE 并不等价，需按错误文本兜底，否则 Windows 上会误报为权限问题。
func isAddrInUse(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, syscall.EADDRINUSE) {
		return true
	}
	text := strings.ToLower(err.Error())
	return strings.Contains(text, "only one usage of each socket address") ||
		strings.Contains(text, "address already in use") ||
		strings.Contains(text, "eaddrinuse")
}

// checkManagedPorts 预检托管配置声明的监听端口是否可用。
func (h *Server) checkManagedPorts() error {
	return h.checkManagedPortsFor(h.config.managedConfig)
}

// checkManagedPortsFor 按指定配置文件路径检测端口（临时端口模式下传临时配置）。
func (h *Server) checkManagedPortsFor(configPath string) error {
	raw, err := os.ReadFile(configPath)
	if err != nil {
		return err
	}
	probe := func(network, address, label string) error {
		if address == "" {
			return nil
		}
		var closeListener func() error
		if network == "udp" {
			listener, e := net.ListenPacket(network, address)
			err = e
			if e == nil {
				closeListener = listener.Close
			}
		} else {
			listener, e := net.Listen(network, address)
			err = e
			if e == nil {
				closeListener = listener.Close
			}
		}
		if err != nil {
			if isAddrInUse(err) {
				return fmt.Errorf("托管 Core 端口占用：%s (%s %s): %w", label, network, address, err)
			}
			return fmt.Errorf("托管 Core 无法监听 %s (%s %s)，请检查监听地址或权限: %w", label, network, address, err)
		}
		return closeListener()
	}
	controller, _, _ := parseController(string(raw))
	if err := probe("tcp", controller, "Controller"); err != nil {
		return err
	}
	host := "127.0.0.1"
	if yamlBoolean(string(raw), "allow-lan", false) {
		host = "0.0.0.0"
		if bind, ok := yamlScalarValue(string(raw), "bind-address"); ok && bind != "" && bind != "*" {
			host = strings.TrimSuffix(strings.TrimPrefix(bind, "["), "]")
		}
	}
	for _, key := range []string{"mixed-port", "port", "socks-port", "redir-port", "tproxy-port"} {
		value, _ := yamlScalarValue(string(raw), key)
		port, _ := strconv.Atoi(value)
		if port <= 0 {
			continue
		}
		address := net.JoinHostPort(host, strconv.Itoa(port))
		if err := probe("tcp", address, key); err != nil {
			return err
		}
		if key == "mixed-port" || key == "socks-port" || key == "tproxy-port" {
			if err := probe("udp", address, key); err != nil {
				return err
			}
		}
	}
	return nil
}

// startManaged 以托管模式启动内核并等待 Controller 就绪。
func (h *Server) startManaged() (*processInfo, error) {
	if proc := h.primary(); proc != nil && proc.Managed {
		return proc, nil
	}
	if err := h.ensureManagedConfig(); err != nil {
		return nil, err
	}
	if _, err := os.Stat(h.config.managedCore); err != nil {
		return nil, err
	}
	configPath, err := h.effectiveManagedConfig()
	if err != nil {
		return nil, err
	}
	if err := h.checkManagedPortsFor(configPath); err != nil {
		return nil, err
	}
	if err := h.refreshLogPolicy(); err != nil {
		log.Printf("Core log policy could not be applied: %v", err)
	}
	cmd := exec.Command(h.config.managedCore, "-d", h.config.managedConfigDir, "-f", configPath)
	cmd.Stdout, cmd.Stderr = h.coreLogs, h.coreLogs
	if h.process != nil {
		cmd.SysProcAttr = h.process.DetachAttr()
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	h.managed = cmd.Process
	_ = atomicWrite(h.config.managedPID, []byte(strconv.Itoa(cmd.Process.Pid)+"\n"), 0o600)
	exited := make(chan error, 1)
	go func() {
		err := cmd.Wait()
		// 先唤醒等待启动结果的调用方，避免它在持有 h.mu 时等待超时。
		exited <- err
		// 只有仍属于当前托管进程的退出才视为异常退出；重启/停止时旧进程
		// 的 watcher 退出不得覆盖新进程的 bootstrap 状态，也不得删除新 PID 文件。
		h.mu.Lock()
		stillCurrent := h.managed == cmd.Process
		if stillCurrent {
			h.managed = nil
		}
		h.mu.Unlock()
		if !stillCurrent {
			return
		}
		// 较旧进程不得删除替代者的 PID 文件。
		if body, readErr := os.ReadFile(h.config.managedPID); readErr == nil && strings.TrimSpace(string(body)) == strconv.Itoa(cmd.Process.Pid) {
			_ = os.Remove(h.config.managedPID)
		}
		// 托管内核在运行中退出时同步纠正 bootstrap 快照，避免 UI 继续显示"已运行"。
		if snap := h.bootstrapSnapshot(); snap["state"] == "ready" && snap["pid"] == cmd.Process.Pid {
			h.setBootstrap(map[string]any{
				"state": "error", "mode": "managed", "progress": 0,
				"message": "托管 Mihomo Core 已退出，请点击「重新检测并启用」",
				"error":   fmt.Sprintf("托管内核进程 %d 已退出：%v", cmd.Process.Pid, err),
			})
		}
	}()
	raw, _ := os.ReadFile(configPath)
	controller, secret, _ := parseController(string(raw))
	host, port, splitErr := net.SplitHostPort(controller)
	if splitErr == nil && (host == "" || host == "0.0.0.0" || host == "::") {
		controller = net.JoinHostPort("127.0.0.1", port)
	}
	transport := &http.Transport{Proxy: nil}
	defer transport.CloseIdleConnections()
	client := &http.Client{Timeout: 500 * time.Millisecond, Transport: transport}
	deadline := time.Now().Add(8 * time.Second)
	for {
		select {
		case err := <-exited:
			return nil, fmt.Errorf("托管 Mihomo 启动后退出 (%v)，请检查端口占用、配置及日志 %s", err, h.config.managedLog)
		default:
		}
		request, err := http.NewRequest(http.MethodGet, "http://"+controller+"/version", nil)
		if err == nil {
			request.Header.Set("Authorization", "Bearer "+secret)
			response, err := client.Do(request)
			if err == nil {
				response.Body.Close()
				if response.StatusCode == http.StatusOK {
					break
				}
			}
		}
		if time.Now().After(deadline) {
			h.terminateManagedPID(cmd.Process.Pid, time.Second)
			return nil, fmt.Errorf("托管 Core 已启动，但 Controller 在 8 秒内未就绪，请检查监听地址、端口及日志 %s", h.config.managedLog)
		}
		time.Sleep(100 * time.Millisecond)
	}
	return &processInfo{PID: cmd.Process.Pid, Exe: h.config.managedCore, ConfigPath: configPath, ConfigDir: h.config.managedConfigDir, Managed: true}, nil
}

func (h *Server) processRunning(pid int) bool {
	if pid <= 1 {
		return false
	}
	err := h.signalProcess(pid, platform.SignalProbe)
	return err == nil || permissionError(err)
}

func (h *Server) terminateManagedPID(pid int, gracefulTimeout time.Duration) {
	if !h.processRunning(pid) {
		return
	}
	_ = h.signalProcess(pid, platform.SignalTerm)
	deadline := time.Now().Add(gracefulTimeout)
	for h.processRunning(pid) && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	if h.processRunning(pid) {
		_ = h.signalProcess(pid, platform.SignalKill)
	}
}

// StopManaged 停止托管内核（退出流程调用）。
func (h *Server) StopManaged() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.stopManagedLocked()
}

func (h *Server) stopManagedLocked() {
	h.stopManagedLockedWithGrace(3 * time.Second)
}

// stopManagedLockedWithGrace 允许调用方为关机/退出/安装前清理指定更短的优雅退出时限，
// 避免系统关机或安装器等待过久；超时后仍会强制结束托管内核。
func (h *Server) stopManagedLockedWithGrace(grace time.Duration) {
	// 停止托管内核时撤销临时端口覆盖（重启后回到原端口）。
	h.clearTempPorts()
	// 绝不通过过期 PID 文件误杀无关进程：只终止 ExecutablePath 与托管路径一致的进程。
	if proc := h.managedProcess(); proc != nil {
		h.terminateManagedPID(proc.PID, grace)
	}
	// 回收旧 helper 遗留的托管进程（按托管可执行文件精确匹配）。
	for _, proc := range h.processes() {
		if proc.Managed {
			h.terminateManagedPID(proc.PID, grace)
		}
	}
	h.managed = nil
	_ = os.Remove(h.config.managedPID)
}

func (h *Server) startCore(ctx context.Context) (map[string]any, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.kernel != nil {
		// 嵌入式内核（Android）：不 exec 外部二进制，直接以库形态启动。
		if err := h.kernel.Start(ctx, h.config.managedConfig); err != nil {
			return nil, err
		}
		h.setBootstrap(map[string]any{"state": "ready", "mode": "embedded", "message": "嵌入式内核已启动", "progress": 100})
		return map[string]any{"ok": true, "mode": "embedded", "state": "running"}, nil
	}
	if h.readMode() != "managed" {
		return nil, fail(409, "外部 Core 请通过原有服务启动")
	}
	return h.ensureBootstrapLocked(ctx, true, "managed")
}

func (h *Server) stopCore(ctx context.Context) (map[string]any, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.kernel != nil {
		if err := h.kernel.Stop(ctx); err != nil {
			return nil, err
		}
		h.setBootstrap(map[string]any{"state": "stopped", "mode": "embedded", "message": "嵌入式内核已停止", "progress": 0})
		return map[string]any{"ok": true, "mode": "embedded", "state": "stopped"}, nil
	}
	if h.readMode() != "managed" {
		return nil, fail(409, "外部 Core 请通过原有服务停止")
	}
	if err := h.saveRunIntent(false); err != nil {
		return nil, err
	}
	proc := h.primary()
	h.stopManagedLocked()
	if proc != nil {
		deadline := time.Now().Add(time.Second)
		for h.processRunning(proc.PID) {
			if time.Now().After(deadline) {
				return nil, fail(409, "托管 Core 尚未退出，请稍后刷新状态")
			}
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(50 * time.Millisecond):
			}
		}
	}
	h.setBootstrap(map[string]any{"state": "stopped", "mode": "managed", "message": "托管 Core 已停止，可点击启动内核或重新检测恢复", "progress": 0})
	return map[string]any{"ok": true, "mode": "managed", "state": "stopped"}, nil
}

func (h *Server) restartManaged(ctx context.Context) (map[string]any, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.kernel != nil {
		if err := h.kernel.Stop(ctx); err != nil {
			return nil, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
		if err := h.kernel.Start(ctx, h.config.managedConfig); err != nil {
			return nil, err
		}
		h.setBootstrap(map[string]any{"state": "ready", "mode": "embedded", "message": "嵌入式内核已重启", "progress": 100})
		return map[string]any{"ok": true, "mode": "embedded", "state": "running"}, nil
	}
	proc := h.primary()
	if proc != nil && !proc.Managed {
		return nil, fail(409, "当前不是 Manager 托管的 Mihomo Core，不能自动重启")
	}
	if proc == nil && h.readMode() != "managed" {
		return nil, fail(409, "当前没有可重启的 Manager 托管 Mihomo Core")
	}
	if err := h.saveRunIntent(true); err != nil {
		return nil, err
	}
	if proc != nil {
		h.stopManagedLocked()
		deadline := time.Now().Add(1500 * time.Millisecond)
		for h.signalProcess(proc.PID, platform.SignalProbe) == nil {
			if time.Now().After(deadline) {
				return nil, fmt.Errorf("旧 Mihomo Core 进程 %d 未及时退出", proc.PID)
			}
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(50 * time.Millisecond):
			}
		}
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(100 * time.Millisecond):
	}
	restarted, err := h.startManaged()
	if err != nil {
		return nil, fmt.Errorf("重启 Manager 托管 Mihomo Core 失败: %w", err)
	}
	delivery := "bundled"
	if snap := h.bootstrapSnapshot(); snap["delivery"] != nil {
		if value, ok := snap["delivery"].(string); ok && value != "" {
			delivery = value
		}
	}
	h.setBootstrap(map[string]any{
		"state": "ready", "mode": "managed", "message": "Manager 托管 Mihomo Core 已运行", "progress": 100,
		"pid": restarted.PID, "binaryPath": h.config.managedCore, "configPath": h.config.managedConfig, "delivery": delivery,
	})
	return map[string]any{"ok": true, "mode": "managed", "pid": restarted.PID}, nil
}
