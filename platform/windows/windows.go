//go:build windows

// Package windows 是 Clash-Core 在 Windows 上的平台适配实现。
//
// 数据目录约定（01 设计文档 §7）：
//   - ConfigDir  %APPDATA%\Clash\etc
//   - StateDir   %APPDATA%\Clash\var
//   - RuntimeDir %LOCALAPPDATA%\Clash\runtime
//   - AppDir     %APPDATA%\Clash（bundled core 与 wintun.dll 的根）
//
// 均可通过 CORE_CONFIG_DIR / CORE_STATE_DIR / CORE_RUNTIME_DIR / CORE_APP_DIR 覆盖。
package windows

import (
	"path/filepath"

	"golang.org/x/sys/windows"

	"github.com/Muzi2333/clash-core/internal/platform"
	"github.com/Muzi2333/clash-core/pkg/api"
)

func init() {
	platform.Register(&adapter{})
}

type adapter struct{}

func (a *adapter) ID() platform.PlatformID { return platform.Windows }

// Capabilities 按能力矩阵（01 设计文档 §5.3）声明。
func (a *adapter) Capabilities() api.Capabilities {
	return api.Capabilities{
		Tun:                  true,
		HostProxyEnvironment: true,
		ExternalCore:         true,
		AutoStart:            true,
		DeepLink:             true,
		ProxyAuth:            true,
		UILanguage:           true,
	}
}

func (a *adapter) CoreBinaryName() string { return "mihomo.exe" }

// Elevation 返回 UAC 提权状态（真实检测，来自当前进程令牌）。
func (a *adapter) Elevation() platform.Elevation {
	return platform.Elevation{
		Level:    platform.ElevationOptional,
		Elevated: windows.GetCurrentProcessToken().IsElevated(),
	}
}

// Process 返回 Windows 进程管理实现。
func (a *adapter) Process() platform.ProcessManager {
	return newProcessManager(a.Paths(), a.CoreBinaryName())
}

// Fs 返回 Windows 文件系统判定实现。
func (a *adapter) Fs() platform.FsAdapter { return fsAdapter{} }

// Tun 返回 Windows TUN 适配实现（Wintun）。
func (a *adapter) Tun() platform.TunAdapter { return newTunAdapter(a.Paths()) }

// Proxy 返回 Windows 系统代理实现（注册表 Internet Settings）。
func (a *adapter) Proxy() platform.ProxyAdapter { return newProxyAdapter() }

func (a *adapter) Paths() platform.PathLayout {
	home := platform.UserHomeDir()
	appData := platform.EnvOr("APPDATA", filepath.Join(home, "AppData", "Roaming"))
	localAppData := platform.EnvOr("LOCALAPPDATA", filepath.Join(home, "AppData", "Local"))
	base := filepath.Join(appData, "Clash")
	return platform.PathLayout{
		ConfigDir:  platform.EnvOr(platform.EnvConfigDir, filepath.Join(base, "etc")),
		StateDir:   platform.EnvOr(platform.EnvStateDir, filepath.Join(base, "var")),
		RuntimeDir: platform.EnvOr(platform.EnvRuntimeDir, filepath.Join(localAppData, "Clash", "runtime")),
		AppDir:     platform.EnvOr(platform.EnvAppDir, base),
	}
}
