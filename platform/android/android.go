//go:build android

// Package android 是 Clash-Core 在 Android 上的平台适配实现（P2 / S-A1 起）。
//
// 数据目录约定（01 设计文档 §7、09 Android 适配规划 §4.2）：
//   - ConfigDir  <filesDir>/etc
//   - StateDir   <filesDir>/var
//   - RuntimeDir <filesDir>/run
//   - AppDir     <filesDir>
//
// 可通过 CORE_CONFIG_DIR / CORE_STATE_DIR / CORE_RUNTIME_DIR / CORE_APP_DIR
// 覆盖；未设置时以 CORE_FILES_DIR 或 Android 默认私有目录 /data/user/0/<pkg>/files
// 为根。Core 以库形态嵌入应用进程，不启动外部内核进程；TUN 由 Kotlin
// VpnService 建立 fd 后通过 SetVpnFd 注入 Mihomo。
package android

import (
	"context"
	"os"
	"path/filepath"
	"syscall"

	"github.com/Muzi2333/clash-core/internal/platform"
	"github.com/Muzi2333/clash-core/pkg/api"
)

const defaultFilesDir = "/data/user/0/com.muzixy.clash/files"

var adapterInstance = &adapter{}

func init() {
	platform.Register(adapterInstance)
}

// Current 返回已注册的 Android 适配器，供移动端桥接层查询能力与路径。
func Current() platform.Adapter { return adapterInstance }

type adapter struct{}

func (a *adapter) ID() platform.PlatformID { return platform.Android }

// Capabilities 严格对齐 01 设计文档 §5.3 与 internal/platform/spi.go 的 CapabilityMatrix。
func (a *adapter) Capabilities() api.Capabilities {
	return api.Capabilities{
		Tun:            true,
		InstalledApps:  true,
		AppIcons:       true,
		AppUpdates:     true,
		Foreground:     true,
		AutoStart:      true,
		DeepLink:       true,
		ProxyAuth:      true,
		UILanguage:     true,
	}
}

func (a *adapter) CoreBinaryName() string { return "mihomo" }

func (a *adapter) Elevation() platform.Elevation {
	return platform.Elevation{Level: platform.ElevationNone, Elevated: false}
}

func (a *adapter) Paths() platform.PathLayout {
	filesDir := platform.EnvOr("CORE_FILES_DIR", defaultFilesDir)
	return platform.PathLayout{
		ConfigDir:  platform.EnvOr(platform.EnvConfigDir, filepath.Join(filesDir, "etc")),
		StateDir:   platform.EnvOr(platform.EnvStateDir, filepath.Join(filesDir, "var")),
		RuntimeDir: platform.EnvOr(platform.EnvRuntimeDir, filepath.Join(filesDir, "run")),
		AppDir:     platform.EnvOr(platform.EnvAppDir, filesDir),
	}
}

func (a *adapter) Process() platform.ProcessManager { return embeddedProcessManager{} }
func (a *adapter) Fs() platform.FsAdapter           { return fsAdapter{} }
func (a *adapter) Tun() platform.TunAdapter         { return tunAdapterInstance }
func (a *adapter) Proxy() platform.ProxyAdapter     { return unsupportedProxyAdapter{} }

// embeddedProcessManager：Android 上 Core 嵌入应用进程，不存在可枚举/可终止的
// 独立内核子进程；返回空列表并把信号操作标记为不支持，避免误杀宿主进程。
type embeddedProcessManager struct{}

func (embeddedProcessManager) List(context.Context) ([]platform.ProcessInfo, error) {
	return []platform.ProcessInfo{}, nil
}

func (embeddedProcessManager) Signal(int, platform.Signal) error {
	return platform.ErrUnsupported
}

func (embeddedProcessManager) ExecutablePath(int) (string, error) {
	return "", platform.ErrUnsupported
}

func (embeddedProcessManager) DetachAttr() *syscall.SysProcAttr { return nil }

type fsAdapter struct{}

func (fsAdapter) Writable(path string) bool {
	info, err := os.Stat(path)
	if err == nil && info.IsDir() {
		file, err := os.CreateTemp(path, ".clash-writable-*")
		if err != nil {
			return false
		}
		name := file.Name()
		_ = file.Close()
		_ = os.Remove(name)
		return true
	}
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		return false
	}
	_ = file.Close()
	return true
}

// unsupportedProxyAdapter：Android 不使用环境变量/注册表系统代理，
// 网络接管统一走 VpnService（对应 hostProxyEnvironment=false）。
type unsupportedProxyAdapter struct{}

func (unsupportedProxyAdapter) Supported() bool { return false }

func (unsupportedProxyAdapter) Apply(platform.ProxySettings, platform.ProxyApplyOptions) ([]string, error) {
	return nil, platform.ErrUnsupported
}

func (unsupportedProxyAdapter) Status() (platform.ProxyStatus, error) {
	return platform.ProxyStatus{}, platform.ErrUnsupported
}
