//go:build !windows

// Linux /proc 端口监听者探测；非 Linux 的 Unix 平台退化为不报告占用者身份。
package platformunix

import (
	"context"
	"encoding/hex"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/Muzi2333/clash-core/internal/platform"
)

// PortOwners 实现可选的 platform.PortInspector。
func (m *ProcessManager) PortOwners(ctx context.Context) (map[string]platform.PortOwner, error) {
	owners := map[string]platform.PortOwner{}
	if runtime.GOOS != "linux" {
		return owners, nil
	}
	inodes := map[string]string{} // "tcp/127.0.0.1:9090" -> inode
	for _, item := range []struct{ file, network, ipVersion string }{
		{"/proc/net/tcp", "tcp", "4"}, {"/proc/net/tcp6", "tcp", "6"},
		{"/proc/net/udp", "udp", "4"}, {"/proc/net/udp6", "udp", "6"},
	} {
		body, err := os.ReadFile(item.file)
		if err != nil {
			continue
		}
		for index, line := range strings.Split(string(body), "\n") {
			if index == 0 {
				continue
			}
			fields := strings.Fields(line)
			if len(fields) < 10 {
				continue
			}
			if item.network == "tcp" && fields[3] != "0A" {
				continue
			}
			addr, port, ok := parseProcAddress(fields[1], item.ipVersion)
			if !ok {
				continue
			}
			inodes[item.network+"/"+net.JoinHostPort(addr, port)] = fields[9]
		}
	}
	if len(inodes) == 0 {
		return owners, nil
	}
	inodeToAddr := map[string][]string{}
	for addr, inode := range inodes {
		inodeToAddr[inode] = append(inodeToAddr[inode], addr)
	}
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return owners, nil
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		pid, err := strconv.Atoi(entry.Name())
		if err != nil || pid <= 0 {
			continue
		}
		if ctx.Err() != nil {
			break
		}
		fds, err := os.ReadDir(filepath.Join("/proc", entry.Name(), "fd"))
		if err != nil {
			continue
		}
		owner := platform.PortOwner{PID: pid}
		if exe, err := os.Readlink(filepath.Join("/proc", entry.Name(), "exe")); err == nil {
			owner.Exe = strings.TrimSuffix(exe, " (deleted)")
			owner.Name = filepath.Base(owner.Exe)
		}
		for _, fd := range fds {
			target, err := os.Readlink(filepath.Join("/proc", entry.Name(), "fd", fd.Name()))
			if err != nil {
				continue
			}
			inode := strings.TrimPrefix(strings.TrimSuffix(target, "]"), "socket:[")
			if inode == target {
				continue
			}
			for _, addr := range inodeToAddr[inode] {
				owners[addr] = owner
			}
		}
	}
	return owners, nil
}

func parseProcAddress(raw, ipVersion string) (string, string, bool) {
	parts := strings.Split(raw, ":")
	if len(parts) != 2 {
		return "", "", false
	}
	port, err := strconv.ParseUint(parts[1], 16, 16)
	if err != nil || port == 0 {
		return "", "", false
	}
	rawIP, err := hex.DecodeString(parts[0])
	if err != nil {
		return "", "", false
	}
	var ip net.IP
	if ipVersion == "6" && len(rawIP) == 16 {
		ip = net.IP(rawIP)
	} else if ipVersion == "4" && len(rawIP) == 4 {
		ip = net.IP(rawIP)
	} else {
		return "", "", false
	}
	return ip.String(), strconv.FormatUint(port, 10), true
}
