//go:build linux

// Package linux 是 Clash-Core 在 Linux 上的平台适配实现。
//
// 数据目录约定（01 设计文档 §7）：
//   - ConfigDir  ~/.config/clash-core
//   - StateDir   ~/.local/share/clash-core
//   - RuntimeDir $XDG_RUNTIME_DIR/clash-core，其次 /run/clash-core（root），
//     否则 <tmp>/clash-core-runtime
//
// 均可通过 CORE_CONFIG_DIR / CORE_STATE_DIR / CORE_RUNTIME_DIR 覆盖。
package linux

import (
	"os"
	"path/filepath"

	"github.com/Muzi2333/clash-core/internal/platform"
	"github.com/Muzi2333/clash-core/pkg/api"
)

func init() {
	platform.Register(&adapter{})
}

type adapter struct{}

func (a *adapter) ID() platform.PlatformID { return platform.Linux }

// Capabilities 按能力矩阵（01 设计文档 §5.3）声明。
func (a *adapter) Capabilities() api.Capabilities {
	return api.Capabilities{
		Tun:                  true,
		HostProxyEnvironment: true,
		BypassRouter:         true,
		AppUpdates:           true,
		ExternalCore:         true,
		AutoStart:            true,
		DeepLink:             true,
		ProxyAuth:            true,
		UILanguage:           true,
	}
}

func (a *adapter) CoreBinaryName() string { return "mihomo" }

// Elevation 目前仅判断进程是否以 root 运行；精细特权检测在 W3（C2）接入。
func (a *adapter) Elevation() platform.Elevation {
	return platform.Elevation{
		Level:    platform.ElevationOptional,
		Elevated: os.Geteuid() == 0,
	}
}

func (a *adapter) Paths() platform.PathLayout {
	home := platform.UserHomeDir()
	runtimeDir := platform.EnvOr(platform.EnvRuntimeDir, "")
	if runtimeDir == "" {
		switch {
		case os.Getenv("XDG_RUNTIME_DIR") != "":
			runtimeDir = filepath.Join(os.Getenv("XDG_RUNTIME_DIR"), "clash-core")
		case os.Geteuid() == 0:
			runtimeDir = "/run/clash-core"
		default:
			runtimeDir = filepath.Join(os.TempDir(), "clash-core-runtime")
		}
	}
	return platform.PathLayout{
		ConfigDir:  platform.EnvOr(platform.EnvConfigDir, filepath.Join(home, ".config", "clash-core")),
		StateDir:   platform.EnvOr(platform.EnvStateDir, filepath.Join(home, ".local", "share", "clash-core")),
		RuntimeDir: runtimeDir,
	}
}
