//go:build !windows

// Unix（Linux / macOS / fnOS）共用的 SPI 基础实现：进程管理基于 /proc（无 /proc 的
// 系统退化为 pgrep/ps 不可用时的空列表）、文件可写性基于 access(2)、提权基于 euid。
//
// Linux 的 TUN（/dev/net/tun、/sys/class/net）与系统代理（/etc/environment 等）
// 在 spi_linux.go；macOS 的对应实现为最小占位（macOS 交付暂缓，见 docs/05 §2）。
package platformunix

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"syscall"

	"github.com/Muzi2333/clash-core/internal/platform"
)

// ---------------------------------------------------------------------------
// Process
// ---------------------------------------------------------------------------

type ProcessManager struct {
	CoreBinaryName string
	ManagedCore    string
}

func NewProcessManager(p platform.PathLayout, coreName string) *ProcessManager {
	return &ProcessManager{
		CoreBinaryName: coreName,
		ManagedCore:    filepath.Clean(filepath.Join(p.StateDir, "managed-core", coreName)),
	}
}

// DetachAttr 让被托管内核运行在独立进程组（Unix）。
func (m *ProcessManager) DetachAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Setpgid: true}
}

// ExecutablePath 读取 /proc/<pid>/exe；无 /proc 时用 lsof/ps 不可用则报错。
func (m *ProcessManager) ExecutablePath(pid int) (string, error) {
	if pid <= 0 {
		return "", errors.New("pid 无效")
	}
	if runtime.GOOS == "linux" {
		return os.Readlink(fmt.Sprintf("/proc/%d/exe", pid))
	}
	// macOS 无 /proc：用 ps -o comm= 取得可执行路径（尽力而为）。
	out, err := exec.Command("ps", "-o", "comm=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return "", err
	}
	value := strings.TrimSpace(string(out))
	if value == "" {
		return "", fmt.Errorf("无法解析进程 %d 的可执行路径", pid)
	}
	return value, nil
}

// Signal 实现探测 / 优雅终止 / 强制终止。
func (m *ProcessManager) Signal(pid int, sig platform.Signal) error {
	if pid <= 0 {
		return errors.New("pid 无效")
	}
	switch sig {
	case platform.SignalProbe:
		return syscall.Kill(pid, 0)
	case platform.SignalTerm:
		return syscall.Kill(pid, syscall.SIGTERM)
	case platform.SignalKill:
		return syscall.Kill(pid, syscall.SIGKILL)
	}
	return nil
}

func isCoreExecutable(exe string) bool {
	base := strings.ToLower(filepath.Base(exe))
	return strings.Contains(base, "mihomo") || strings.Contains(base, "clash-meta")
}

// List 枚举 /proc 中的疑似内核进程；macOS 退化为 pgrep 列表（只取 PID/可执行路径）。
func (m *ProcessManager) List(_ context.Context) ([]platform.ProcessInfo, error) {
	if runtime.GOOS != "linux" {
		return m.listWithPGrep()
	}
	return m.listFromProc()
}

func (m *ProcessManager) listFromProc() ([]platform.ProcessInfo, error) {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil, err
	}
	items := []platform.ProcessInfo{}
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil {
			continue
		}
		exe, err := os.Readlink(fmt.Sprintf("/proc/%d/exe", pid))
		if err != nil || !isCoreExecutable(exe) {
			continue
		}
		info := platform.ProcessInfo{PID: pid, Executable: exe}
		args := readCmdline(pid)
		dir := option(args, "-d", "--dir", "--home-dir")
		file := option(args, "-f", "--config", "--config-file", "-config")
		if file == "" && dir != "" {
			file = filepath.Join(dir, "config.yaml")
		}
		if file != "" && !filepath.IsAbs(file) {
			if cwd, err := os.Readlink(fmt.Sprintf("/proc/%d/cwd", pid)); err == nil {
				file = filepath.Join(cwd, file)
			}
		}
		info.ConfigPath = cleanOptional(file)
		info.ConfigDir = cleanOptional(dir)
		info.Managed = filepath.Clean(exe) == m.ManagedCore
		if info.Managed {
			info.Executable = m.ManagedCore
		}
		items = append(items, info)
	}
	sort.Slice(items, func(i, j int) bool { return items[i].PID < items[j].PID })
	return items, nil
}

// listWithPGrep 是 macOS 等无 /proc 系统的退化实现。
func (m *ProcessManager) listWithPGrep() ([]platform.ProcessInfo, error) {
	out, err := exec.Command("pgrep", "-fl", "mihomo").Output()
	if err != nil {
		// pgrep 无匹配时退出码为 1，视为空列表。
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return []platform.ProcessInfo{}, nil
		}
		return nil, err
	}
	items := []platform.ProcessInfo{}
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		fields := strings.SplitN(strings.TrimSpace(line), " ", 2)
		pid, err := strconv.Atoi(fields[0])
		if err != nil {
			continue
		}
		exe, err := m.ExecutablePath(pid)
		if err != nil || !isCoreExecutable(exe) {
			continue
		}
		items = append(items, platform.ProcessInfo{
			PID:        pid,
			Executable: exe,
			Managed:    filepath.Clean(exe) == m.ManagedCore,
		})
	}
	sort.Slice(items, func(i, j int) bool { return items[i].PID < items[j].PID })
	return items, nil
}

func readCmdline(pid int) []string {
	body, err := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid))
	if err != nil {
		return nil
	}
	parts := strings.Split(string(body), "\x00")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		if part != "" {
			out = append(out, part)
		}
	}
	return out
}

func option(args []string, names ...string) string {
	for index, arg := range args {
		for _, name := range names {
			if arg == name && index+1 < len(args) {
				return args[index+1]
			}
			if strings.HasPrefix(arg, name+"=") {
				return strings.TrimPrefix(arg, name+"=")
			}
		}
	}
	return ""
}

func cleanOptional(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return ""
	}
	return filepath.Clean(value)
}

// ---------------------------------------------------------------------------
// Fs
// ---------------------------------------------------------------------------

type FsAdapter struct{}

// Writable 用 access(2) 判断可写。
func (FsAdapter) Writable(path string) bool {
	return syscall.Access(path, 2) == nil
}

// Elevated 报告当前进程是否为 root。
func Elevated() bool { return os.Geteuid() == 0 }
