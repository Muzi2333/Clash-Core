//go:build linux

package linux

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"unsafe"

	"github.com/Muzi2333/clash-core/internal/platform"
)

// ---------------------------------------------------------------------------
// TUN
// ---------------------------------------------------------------------------

type tunAdapter struct{}

func newTunAdapter() platform.TunAdapter { return &tunAdapter{} }

func validInterfaceName(name string) bool {
	if name == "" || len(name) > 15 || name == "." || name == ".." {
		return false
	}
	return !strings.ContainsAny(name, "/\\\x00\r\n")
}

// Inspect 读取 /sys/class/net/<name>/{tun_flags,flags} 判断接口类型与状态。
// 只读，不分配设备、不改路由；不同网络命名空间的 TUN 不视为当前内核的设备。
func (t *tunAdapter) Inspect(name string) platform.TunState {
	s := platform.TunState{Name: name}
	if !validInterfaceName(name) {
		s.Reason = "invalid-interface-name"
		return s
	}
	s.Checked = true
	root := "/sys/class/net"
	dir := filepath.Join(root, name)
	if _, err := os.Stat(dir); err != nil {
		if os.IsNotExist(err) {
			s.Reason = "interface-not-found"
		} else {
			s.Checked = false
			s.Reason = err.Error()
		}
		return s
	}
	s.Exists = true
	flagsRaw, err := os.ReadFile(filepath.Join(dir, "tun_flags"))
	if os.IsNotExist(err) {
		s.Reason = "not-a-tun-interface"
		return s
	}
	if err != nil {
		s.Checked = false
		s.Reason = err.Error()
		return s
	}
	tunFlags, err := strconv.ParseUint(strings.TrimSpace(string(flagsRaw)), 0, 32)
	if err != nil {
		s.Checked = false
		s.Reason = "invalid-tun-flags"
		return s
	}
	s.TUN = tunFlags&1 != 0
	operRaw, err := os.ReadFile(filepath.Join(dir, "flags"))
	if err != nil {
		s.Checked = false
		s.Reason = err.Error()
		return s
	}
	operFlags, err := strconv.ParseUint(strings.TrimSpace(string(operRaw)), 0, 32)
	if err != nil {
		s.Checked = false
		s.Reason = "invalid-interface-flags"
		return s
	}
	s.Up = operFlags&uint64(net.FlagUp) != 0
	return s
}

// probeTunDevice 检查 /dev/net/tun 是否为预期的字符设备并能响应 TUNGETFEATURES。
func probeTunDevice() error {
	fd, err := syscall.Open("/dev/net/tun", syscall.O_RDWR|syscall.O_CLOEXEC|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return err
	}
	defer syscall.Close(fd)
	var stat syscall.Stat_t
	if err := syscall.Fstat(fd, &stat); err != nil {
		return err
	}
	if stat.Mode&syscall.S_IFMT != syscall.S_IFCHR || stat.Rdev != 10<<8|200 {
		return errors.New("unexpected TUN device number")
	}
	var features uint32
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), 0x800454cf, uintptr(unsafe.Pointer(&features))) // TUNGETFEATURES
	if errno != 0 {
		return errno
	}
	return nil
}

// Probe 探测 /dev/net/tun 可用性。
func (t *tunAdapter) Probe() platform.TunProbe {
	p := platform.TunProbe{}
	info, err := os.Stat("/dev/net/tun")
	exists := err == nil && !info.IsDir()
	if exists {
		p.Device = true
		p.Driver = true
	} else if err == nil {
		p.Error = "/dev/net/tun 不是设备节点"
	} else {
		p.Error = err.Error()
	}
	if exists {
		if probeErr := probeTunDevice(); probeErr != nil {
			p.Device = false
			p.Driver = false
			p.Error = probeErr.Error()
		}
	}
	p.Usable = p.Driver && p.Device
	return p
}

// Repair 在 /dev/net 下补建 /dev/net/tun 字符设备节点（需 root）。
func (t *tunAdapter) Repair() error {
	if err := os.MkdirAll("/dev/net", 0o755); err != nil && !os.IsExist(err) {
		return err
	}
	info, err := os.Lstat("/dev/net")
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return errors.New("/dev/net 不是目录")
	}
	if err := syscall.Mknod("/dev/net/tun", syscall.S_IFCHR|0o600, 10<<8|200); err != nil {
		if errors.Is(err, syscall.EEXIST) {
			return nil
		}
		return err
	}
	return nil
}

// ---------------------------------------------------------------------------
// Proxy（/etc/environment、/etc/profile、/etc/bash.bashrc 的托管块）
// ---------------------------------------------------------------------------

const (
	proxyBegin       = "# BEGIN CLASH-CORE MANAGED PROXY"
	proxyEnd         = "# END CLASH-CORE MANAGED PROXY"
	legacyProxyBegin = "# BEGIN CLASH-FOR-FNOS MANAGED PROXY"
	legacyProxyEnd   = "# END CLASH-FOR-FNOS MANAGED PROXY"
)

type proxyTarget struct {
	key   string
	path  string
	shell bool
}

var proxyTargets = []proxyTarget{
	{"environment", "/etc/environment", false},
	{"profile", "/etc/profile", true},
	{"bashrc", "/etc/bash.bashrc", true},
}

type proxyAdapter struct{}

func newProxyAdapter() platform.ProxyAdapter { return proxyAdapter{} }

func (proxyAdapter) Supported() bool { return true }

func selectedTarget(settings platform.ProxySettings, key string) bool {
	switch key {
	case "environment":
		return settings.Targets.Environment
	case "profile":
		return settings.Targets.Profile
	case "bashrc":
		return settings.Targets.Bashrc
	}
	return false
}

func proxyBlock(settings platform.ProxySettings, shell bool) string {
	httpURL := fmt.Sprintf("http://127.0.0.1:%d", settings.Port)
	socksURL := fmt.Sprintf("socks5h://127.0.0.1:%d", settings.Port)
	pairs := [][2]string{
		{"HTTP_PROXY", httpURL}, {"HTTPS_PROXY", httpURL}, {"ALL_PROXY", socksURL}, {"NO_PROXY", settings.NoProxy},
		{"http_proxy", httpURL}, {"https_proxy", httpURL}, {"all_proxy", socksURL}, {"no_proxy", settings.NoProxy},
	}
	lines := []string{proxyBegin}
	for _, pair := range pairs {
		if shell {
			lines = append(lines, fmt.Sprintf("export %s=%q", pair[0], pair[1]))
		} else {
			lines = append(lines, fmt.Sprintf("%s=%q", pair[0], pair[1]))
		}
	}
	return strings.Join(append(lines, proxyEnd), "\n")
}

// stripProxyBlock 移除托管块（含旧版标记），遇到嵌套块拒绝覆盖。
func stripProxyBlock(raw string) (string, error) {
	markerEnds := map[string]string{proxyBegin: proxyEnd, legacyProxyBegin: legacyProxyEnd}
	knownEnds := map[string]bool{proxyEnd: true, legacyProxyEnd: true}
	activeEnd := ""
	kept := strings.Builder{}
	for _, chunk := range strings.SplitAfter(raw, "\n") {
		marker := strings.TrimSpace(strings.TrimSuffix(chunk, "\n"))
		if end, isBegin := markerEnds[marker]; isBegin {
			if activeEnd != "" {
				return "", errors.New("检测到嵌套的系统代理管理块，拒绝自动覆盖")
			}
			activeEnd = end
			continue
		}
		if activeEnd != "" {
			if knownEnds[marker] {
				if marker != activeEnd {
					return "", errors.New("系统代理管理块标记不匹配，拒绝自动覆盖")
				}
				activeEnd = ""
			}
			continue
		}
		kept.WriteString(chunk)
	}
	if activeEnd != "" {
		return "", errors.New("系统代理管理块未闭合，拒绝自动覆盖")
	}
	return kept.String(), nil
}

// Apply 写入或清除托管代理块；opts.BackupDir 非空时先备份原文件。
func (proxyAdapter) Apply(settings platform.ProxySettings, opts platform.ProxyApplyOptions) ([]string, error) {
	changed := []string{}
	for _, target := range proxyTargets {
		rawBytes, err := os.ReadFile(target.path)
		if errors.Is(err, os.ErrNotExist) {
			rawBytes = nil
		} else if err != nil {
			return changed, err
		}
		raw := string(rawBytes)
		var next string
		if settings.Enabled && selectedTarget(settings, target.key) {
			cleaned, stripErr := stripProxyBlock(raw)
			if stripErr != nil {
				return changed, stripErr
			}
			next = cleaned
			if next != "" && !strings.HasSuffix(next, "\n") {
				next += "\n"
			}
			next += proxyBlock(settings, target.shell) + "\n"
		} else {
			next, err = stripProxyBlock(raw)
			if err != nil {
				return changed, err
			}
		}
		if next == raw {
			continue
		}
		if opts.BackupDir != "" && len(rawBytes) > 0 {
			backup := filepath.Join(opts.BackupDir, "proxy-environment",
				strings.TrimPrefix(strings.ReplaceAll(target.path, "/", "_"), "_"))
			if err := os.MkdirAll(filepath.Dir(backup), 0o700); err == nil {
				_ = os.WriteFile(backup, rawBytes, 0o600)
			}
		}
		mode := os.FileMode(0o644)
		if stat, statErr := os.Stat(target.path); statErr == nil {
			mode = stat.Mode().Perm()
		}
		if err = atomicWriteFile(target.path, []byte(next), mode); err != nil {
			return changed, err
		}
		changed = append(changed, target.path)
	}
	return changed, nil
}

// Status 读取 /etc 下三个目标文件中的代理变量。
func (proxyAdapter) Status() (platform.ProxyStatus, error) {
	files := []platform.ProxyFile{}
	active := false
	for _, target := range proxyTargets {
		body, err := os.ReadFile(target.path)
		file := platform.ProxyFile{Path: target.path, Exists: err == nil, Readable: err == nil, Variables: []platform.ProxyVariable{}}
		if err == nil {
			file.Variables = parseEnvLines(string(body))
			if strings.Contains(string(body), proxyBegin) || strings.Contains(string(body), legacyProxyBegin) {
				active = true
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			file.Error = err.Error()
		}
		files = append(files, file)
	}
	return platform.ProxyStatus{Files: files, Active: active}, nil
}

func parseEnvLines(raw string) []platform.ProxyVariable {
	out := []platform.ProxyVariable{}
	for index, line := range strings.Split(raw, "\n") {
		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(trimmed, "export ") && !strings.Contains(trimmed, "=") {
			continue
		}
		trimmed = strings.TrimPrefix(trimmed, "export ")
		parts := strings.SplitN(trimmed, "=", 2)
		if len(parts) != 2 {
			continue
		}
		key := strings.TrimSpace(parts[0])
		lower := strings.ToLower(key)
		if lower != "http_proxy" && lower != "https_proxy" && lower != "all_proxy" && lower != "no_proxy" {
			continue
		}
		value := strings.Trim(strings.TrimSpace(parts[1]), "\"'")
		out = append(out, platform.ProxyVariable{Key: key, Value: value, Line: index + 1})
	}
	return out
}

// atomicWriteFile 以临时文件 + rename 原子替换目标文件。
func atomicWriteFile(path string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	f, err := os.CreateTemp(dir, ".clash-core-proxy-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	if _, err = f.Write(data); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err = f.Chmod(mode); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err = f.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err = os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}
