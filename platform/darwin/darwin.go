//go:build darwin

// Package darwin 是 Clash-Core 在 macOS 上的平台适配实现（本阶段仅保留最小实现，
// macOS 交付暂缓，见 docs/05 §2）。
//
// 数据目录约定：
//   - ConfigDir  ~/Library/Application Support/Clash/etc
//   - StateDir   ~/Library/Application Support/Clash/var
//   - RuntimeDir ~/Library/Caches/Clash/runtime
//
// 均可通过 CORE_CONFIG_DIR / CORE_STATE_DIR / CORE_RUNTIME_DIR 覆盖。
package darwin

import (
	"path/filepath"

	"github.com/Muzi2333/clash-core/internal/platform"
	"github.com/Muzi2333/clash-core/internal/platform/platformunix"
	"github.com/Muzi2333/clash-core/pkg/api"
)

func init() {
	platform.Register(&adapter{})
}

type adapter struct{}

func (a *adapter) ID() platform.PlatformID { return platform.MacOS }

// Capabilities 按能力矩阵（01 设计文档 §5.3）声明；bypassRouter 为可选能力，默认关闭。
func (a *adapter) Capabilities() api.Capabilities {
	return api.Capabilities{
		Tun:                  true,
		HostProxyEnvironment: true,
		InstalledApps:        true,
		AppUpdates:           true,
		ExternalCore:         true,
		AutoStart:            true,
		DeepLink:             true,
		ProxyAuth:            true,
		UILanguage:           true,
	}
}

func (a *adapter) CoreBinaryName() string { return "mihomo" }

// Elevation 返回当前进程是否以 root 运行。
func (a *adapter) Elevation() platform.Elevation {
	return platform.Elevation{
		Level:    platform.ElevationOptional,
		Elevated: platformunix.Elevated(),
	}
}

// Process 返回 macOS 进程管理实现（Unix 共用，无 /proc 时退化 pgrep）。
func (a *adapter) Process() platform.ProcessManager {
	return platformunix.NewProcessManager(a.Paths(), a.CoreBinaryName())
}

// Fs 返回基于 access(2) 的文件可写性判定。
func (a *adapter) Fs() platform.FsAdapter { return platformunix.FsAdapter{} }

// Tun 返回 macOS 最小占位实现（交付暂缓）。
func (a *adapter) Tun() platform.TunAdapter { return newTunAdapter() }

// Proxy 返回 macOS 最小占位实现（交付暂缓）。
func (a *adapter) Proxy() platform.ProxyAdapter { return newProxyAdapter() }

func (a *adapter) Paths() platform.PathLayout {
	home := platform.UserHomeDir()
	support := filepath.Join(home, "Library", "Application Support", "Clash")
	return platform.PathLayout{
		ConfigDir:  platform.EnvOr(platform.EnvConfigDir, filepath.Join(support, "etc")),
		StateDir:   platform.EnvOr(platform.EnvStateDir, filepath.Join(support, "var")),
		RuntimeDir: platform.EnvOr(platform.EnvRuntimeDir, filepath.Join(home, "Library", "Caches", "Clash", "runtime")),
	}
}
