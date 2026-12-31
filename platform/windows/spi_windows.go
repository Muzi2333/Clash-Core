//go:build windows

// Windows 平台的 SPI 实现：进程、文件访问、TUN、系统代理。
//
// 这些实现从 Clash-Win 的 cmd/clash-for-fnos-helper/{platform_windows,
// processes_windows,proxy_windows,tun_interface_windows,tun_platform_windows}
// 与 cmd/clash-for-fnos-web/fsaccess_windows 归位而来（W3 C2 SPI 化）。
package windows

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"github.com/Muzi2333/clash-core/internal/platform"
)

// ---------------------------------------------------------------------------
// Process
// ---------------------------------------------------------------------------

// stillActive 是进程仍在运行时 GetExitCodeProcess 返回的 STILL_ACTIVE。
const stillActive = 259

type processManager struct {
	coreName string
	managed  string
}

func newProcessManager(p platform.PathLayout, coreName string) platform.ProcessManager {
	return &processManager{
		coreName: coreName,
		managed:  filepath.Clean(filepath.Join(p.StateDir, "managed-core", coreName)),
	}
}

// DetachAttr 让被托管内核运行在独立进程组，使 CTRL_BREAK_EVENT 只作用于内核。
func (m *processManager) DetachAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP}
}

// ExecutablePath 解析 pid 的完整可执行路径（Windows 无 /proc，用查询接口）。
func (m *processManager) ExecutablePath(pid int) (string, error) {
	if pid <= 0 {
		return "", errors.New("pid 无效")
	}
	handle, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return "", err
	}
	defer windows.CloseHandle(handle)
	buf := make([]uint16, 32768)
	size := uint32(len(buf))
	if err = windows.QueryFullProcessImageName(handle, 0, &buf[0], &size); err != nil {
		return "", err
	}
	return windows.UTF16ToString(buf[:size]), nil
}

// Signal 实现探测 / 优雅终止 / 强制终止。
func (m *processManager) Signal(pid int, sig platform.Signal) error {
	if pid <= 0 {
		return windows.ERROR_INVALID_PARAMETER
	}
	switch sig {
	case platform.SignalProbe:
		handle, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
		if err != nil {
			return err
		}
		defer windows.CloseHandle(handle)
		var code uint32
		if err = windows.GetExitCodeProcess(handle, &code); err != nil {
			return err
		}
		if code == stillActive {
			return nil
		}
		return fmt.Errorf("进程 %d 已退出（代码 %d）", pid, code)
	case platform.SignalTerm:
		// 需要 helper 与内核共享控制台且内核在独立进程组（DetachAttr 已设置）。
		return windows.GenerateConsoleCtrlEvent(windows.CTRL_BREAK_EVENT, uint32(pid))
	case platform.SignalKill:
		handle, err := windows.OpenProcess(windows.PROCESS_TERMINATE, false, uint32(pid))
		if err != nil {
			return err
		}
		defer windows.CloseHandle(handle)
		return windows.TerminateProcess(handle, 1)
	}
	return nil
}

func isCoreExecutable(exe string) bool {
	base := strings.ToLower(filepath.Base(exe))
	return strings.Contains(base, "mihomo") || strings.Contains(base, "clash-meta")
}

// List 通过 Toolhelp32 快照枚举本机疑似内核进程。
func (m *processManager) List(_ context.Context) ([]platform.ProcessInfo, error) {
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil, err
	}
	defer windows.CloseHandle(snapshot)
	var entry windows.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	if err = windows.Process32First(snapshot, &entry); err != nil {
		return nil, err
	}
	items := []platform.ProcessInfo{}
	for {
		pid := int(entry.ProcessID)
		if pid > 4 {
			if exe, err := m.ExecutablePath(pid); err == nil && isCoreExecutable(exe) {
				managed := strings.EqualFold(filepath.Clean(exe), m.managed)
				info := platform.ProcessInfo{PID: pid, Executable: exe, Managed: managed}
				if managed {
					info.Executable = m.managed
				}
				items = append(items, info)
			}
		}
		if err = windows.Process32Next(snapshot, &entry); err != nil {
			break
		}
	}
	sort.Slice(items, func(i, j int) bool { return items[i].PID < items[j].PID })
	return items, nil
}

// ---------------------------------------------------------------------------
// Fs
// ---------------------------------------------------------------------------

type fsAdapter struct{}

// Writable 用试写探针判断可写（Windows 无 syscall.Access）。
func (fsAdapter) Writable(path string) bool {
	info, err := os.Stat(path)
	if err != nil {
		return false
	}
	if info.IsDir() {
		f, err := os.CreateTemp(path, ".clash-core-probe-*")
		if err != nil {
			return false
		}
		name := f.Name()
		_ = f.Close()
		_ = os.Remove(name)
		return true
	}
	f, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		return false
	}
	_ = f.Close()
	return true
}

// ---------------------------------------------------------------------------
// TUN
// ---------------------------------------------------------------------------

const (
	windowsIfOperStatusUp    = 1
	windowsIfTypePropVirtual = 53
	windowsIfTypeTunnel      = 131
)

type tunAdapter struct{ paths platform.PathLayout }

func newTunAdapter(p platform.PathLayout) platform.TunAdapter { return &tunAdapter{paths: p} }

func validInterfaceName(name string) bool {
	if name == "" || len(name) > 15 || name == "." || name == ".." {
		return false
	}
	return !strings.ContainsAny(name, "/\\\x00\r\n")
}

// Inspect 通过 IP Helper API 只读检查 Wintun 适配器（不分配适配器、不改路由）。
func (t *tunAdapter) Inspect(name string) platform.TunState {
	s := platform.TunState{Name: name}
	if !validInterfaceName(name) {
		s.Reason = "invalid-interface-name"
		return s
	}
	s.Checked = true
	size := uint32(16 * 1024)
	for attempt := 0; attempt < 3; attempt++ {
		words := make([]uint64, (int(size)+7)/8)
		addr := (*windows.IpAdapterAddresses)(unsafe.Pointer(&words[0]))
		err := windows.GetAdaptersAddresses(windows.AF_UNSPEC, windows.GAA_FLAG_INCLUDE_ALL_INTERFACES|windows.GAA_FLAG_SKIP_ANYCAST|windows.GAA_FLAG_SKIP_MULTICAST|windows.GAA_FLAG_SKIP_DNS_SERVER, 0, addr, &size)
		if err == windows.ERROR_BUFFER_OVERFLOW {
			continue
		}
		if err != nil {
			s.Checked = false
			s.Reason = err.Error()
			return s
		}
		for cur := addr; cur != nil; cur = cur.Next {
			if !strings.EqualFold(windows.UTF16PtrToString(cur.FriendlyName), name) {
				continue
			}
			s.Exists = true
			s.Up = cur.OperStatus == windowsIfOperStatusUp
			description := strings.ToLower(windows.UTF16PtrToString(cur.Description))
			isVirtual := cur.IfType == windowsIfTypePropVirtual || cur.IfType == windowsIfTypeTunnel
			s.TUN = isVirtual && (strings.Contains(description, "tunnel") || strings.Contains(description, "wintun"))
			if !s.TUN {
				s.Reason = "not-a-tun-interface"
			}
			return s
		}
		s.Reason = "interface-not-found"
		return s
	}
	s.Checked = false
	s.Reason = "adapter-list-buffer-too-small"
	return s
}

// Probe 检查 wintun.dll 是否随内核就位（Windows 无设备节点，驱动即设备）。
func (t *tunAdapter) Probe() platform.TunProbe {
	p := platform.TunProbe{}
	candidates := []string{
		filepath.Join(t.paths.AppDir, "core", "wintun.dll"),
		filepath.Join(t.paths.AppDir, "wintun.dll"),
		filepath.Join(t.paths.AppDir, "binaries", "wintun.dll"),
		filepath.Join(t.paths.StateDir, "managed-core", "wintun.dll"),
	}
	for _, candidate := range candidates {
		if candidate == "" {
			continue
		}
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			p.Driver = true
			break
		}
	}
	p.Device = p.Driver
	p.Usable = p.Driver
	if !p.Driver {
		p.Error = "wintun.dll not found near the Core directory"
	}
	return p
}

// Repair 在 Windows 上无对应操作（wintun 由启动器/内核自带）。
func (t *tunAdapter) Repair() error { return platform.ErrUnsupported }

// ---------------------------------------------------------------------------
// Proxy（注册表 Internet Settings + WinINET 刷新）
// ---------------------------------------------------------------------------

const internetSettingsKey = `Software\Microsoft\Windows\CurrentVersion\Internet Settings`

const (
	internetOptionSettingsChanged = 39 // INTERNET_OPTION_SETTINGS_CHANGED
	internetOptionRefresh         = 37 // INTERNET_OPTION_REFRESH
)

var (
	wininetMod            = syscall.NewLazyDLL("wininet.dll")
	internetSetOptionProc = wininetMod.NewProc("InternetSetOptionW")
)

type proxyAdapter struct{}

func newProxyAdapter() platform.ProxyAdapter { return proxyAdapter{} }

func (proxyAdapter) Supported() bool { return true }

func notifyProxyChange() {
	_, _, _ = internetSetOptionProc.Call(0, uintptr(internetOptionSettingsChanged), 0, 0)
	_, _, _ = internetSetOptionProc.Call(0, uintptr(internetOptionRefresh), 0, 0)
}

// windowsProxyOverride 把逗号分隔的 NO_PROXY 转成 Windows 需要的分号格式，
// 并始终保留 <local> 让内网地址绕过代理。
func windowsProxyOverride(noProxy string) string {
	parts := []string{"<local>"}
	for _, item := range strings.Split(noProxy, ",") {
		item = strings.TrimSpace(item)
		if item != "" && item != "<local>" {
			parts = append(parts, item)
		}
	}
	return strings.Join(parts, ";")
}

// Apply 写入当前用户的 Internet Settings 注册表并刷新 WinINET。
func (proxyAdapter) Apply(settings platform.ProxySettings, _ platform.ProxyApplyOptions) ([]string, error) {
	key, _, err := registry.CreateKey(registry.CURRENT_USER, internetSettingsKey, registry.SET_VALUE)
	if err != nil {
		return nil, fmt.Errorf("打开系统代理注册表失败: %w", err)
	}
	defer key.Close()
	if settings.Enabled {
		server := fmt.Sprintf("127.0.0.1:%d", settings.Port)
		if err = key.SetStringValue("ProxyServer", server); err != nil {
			return nil, err
		}
		if err = key.SetStringValue("ProxyOverride", windowsProxyOverride(settings.NoProxy)); err != nil {
			return nil, err
		}
		if err = key.SetDWordValue("ProxyEnable", 1); err != nil {
			return nil, err
		}
	} else {
		// 保留 ProxyServer/ProxyOverride，仅关闭开关（Windows 惯例）。
		if err = key.SetDWordValue("ProxyEnable", 0); err != nil {
			return nil, err
		}
	}
	notifyProxyChange()
	return []string{"HKCU\\" + internetSettingsKey}, nil
}

// Status 读取当前注册表里的代理状态。
func (proxyAdapter) Status() (platform.ProxyStatus, error) {
	server, override, enabled := "", "", uint32(0)
	key, err := registry.OpenKey(registry.CURRENT_USER, internetSettingsKey, registry.QUERY_VALUE)
	exists := err == nil
	if exists {
		server, _, _ = key.GetStringValue("ProxyServer")
		override, _, _ = key.GetStringValue("ProxyOverride")
		raw, _, _ := key.GetIntegerValue("ProxyEnable")
		enabled = uint32(raw)
		key.Close()
	}
	variables := []platform.ProxyVariable{}
	if server != "" {
		variables = append(variables, platform.ProxyVariable{Key: "ProxyServer", Value: server, Line: 1})
	}
	if override != "" {
		variables = append(variables, platform.ProxyVariable{Key: "ProxyOverride", Value: override, Line: 2})
	}
	variables = append(variables, platform.ProxyVariable{Key: "ProxyEnable", Value: enabled, Line: 3})
	file := platform.ProxyFile{
		Path:      "HKCU\\" + internetSettingsKey,
		Exists:    exists,
		Readable:  exists,
		Variables: variables,
	}
	if !exists && err != nil {
		file.Error = err.Error()
	}
	return platform.ProxyStatus{
		Files:  []platform.ProxyFile{file},
		Active: enabled == 1,
		Note:   "Windows 使用注册表 Internet Settings（当前用户）",
	}, nil
}

// 供调试/后续扩展使用：把注册表 DWORD 转成字符串便于日志。
func formatRegistryValue(v uint32) string { return strconv.FormatUint(uint64(v), 10) }

// PortOwners 通过 netstat -ano 读取本机 TCP LISTENING / UDP 监听者，
// 供启动预检识别端口占用进程。不需要额外依赖或提权。
func (m *processManager) PortOwners(ctx context.Context) (map[string]platform.PortOwner, error) {
	owners := map[string]platform.PortOwner{}
	for _, proto := range []string{"TCP", "UDP"} {
		cmd := exec.CommandContext(ctx, "netstat", "-ano", "-p", proto)
		cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
		output, err := cmd.Output()
		if err != nil {
			continue
		}
		network := strings.ToLower(proto)
		for _, line := range strings.Split(string(output), "\n") {
			fields := strings.Fields(line)
			if len(fields) < 4 || !strings.EqualFold(fields[0], proto) {
				continue
			}
			if network == "tcp" && len(fields) >= 5 && !strings.EqualFold(fields[3], "LISTENING") {
				continue
			}
			pid, err := strconv.Atoi(fields[len(fields)-1])
			if err != nil || pid <= 0 {
				continue
			}
			local := fields[1]
			host, port, err := netSplitHostPort(local)
			if err != nil {
				continue
			}
			owner := platform.PortOwner{PID: pid}
			if path, err := m.ExecutablePath(pid); err == nil {
				owner.Exe = path
				owner.Name = filepath.Base(path)
			}
			for _, alias := range wildcardHosts(host) {
				owners[network+"/"+netJoinHostPort(alias, port)] = owner
			}
		}
	}
	return owners, nil
}

func netSplitHostPort(address string) (string, string, error) {
	if strings.HasPrefix(address, "[") {
		end := strings.LastIndex(address, "]")
		if end < 0 || end+1 >= len(address) || address[end+1] != ':' {
			return "", "", errors.New("invalid address")
		}
		return address[1:end], address[end+2:], nil
	}
	idx := strings.LastIndex(address, ":")
	if idx < 0 {
		return "", "", errors.New("invalid address")
	}
	return address[:idx], address[idx+1:], nil
}

func netJoinHostPort(host, port string) string {
	if strings.Contains(host, ":") {
		return "[" + host + "]:" + port
	}
	return host + ":" + port
}

func wildcardHosts(host string) []string {
	switch host {
	case "0.0.0.0", "::", "*", "":
		return []string{"0.0.0.0", "::", "127.0.0.1", "::1"}
	default:
		return []string{host}
	}
}
