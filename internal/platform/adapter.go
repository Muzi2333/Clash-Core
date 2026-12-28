// Package platform 定义平台适配 SPI：接口、类型、注册表与通用辅助函数。
//
// 具体平台实现位于顶层 platform/<os> 包（按 build tag 隔离），在 init() 中
// 调用 Register 注册。internal/core 等业务包只依赖本接口，不得出现平台分支
// （如 runtime.GOOS 或 if platform == "windows"）。
package platform

import coreapi "github.com/Muzi2333/clash-core/pkg/api"

// PlatformID 是平台标识。
type PlatformID string

// 平台标识常量（与 pkg/api 中的契约常量保持同值）。
const (
	Windows PlatformID = coreapi.PlatformWindows
	Linux   PlatformID = coreapi.PlatformLinux
	FnOS    PlatformID = coreapi.PlatformFnOS
	Docker  PlatformID = coreapi.PlatformDocker
	Android PlatformID = coreapi.PlatformAndroid
	MacOS   PlatformID = coreapi.PlatformMacOS
	IOS     PlatformID = coreapi.PlatformIOS
)

// Capabilities 与 /api/v1/runtime 契约共用同一份类型定义。
type Capabilities = coreapi.Capabilities

// PathLayout 是平台数据目录布局（约定见 01 设计文档 §7）。
type PathLayout struct {
	ConfigDir  string `json:"configDir"`
	StateDir   string `json:"stateDir"`
	RuntimeDir string `json:"runtimeDir"`
	AppDir     string `json:"appDir,omitempty"`
}

// ElevationLevel 描述平台特权需求等级。
type ElevationLevel string

const (
	ElevationRequired ElevationLevel = "required"
	ElevationOptional ElevationLevel = "optional"
	ElevationNone     ElevationLevel = "none"
)

// Elevation 描述特权需求等级及当前是否已提权。
type Elevation struct {
	Level    ElevationLevel `json:"level"`
	Elevated bool           `json:"elevated"`
}

// Adapter 是平台适配 SPI。
//
// W1（C0 骨架）收敛了身份、能力、路径与内核二进制名；W3（C2 SPI 化）补齐
// Process / Fs / Tun / Proxy 四组子接口。Firewall / InstalledApps / Notify /
// Update / DeepLink 等能力随对应平台阶段（P3 FnOS、P4 Linux 等）按需扩展，
// 扩展前由 Capabilities 声明为 false，业务侧不得假定其存在。
// 平台实现只依赖标准库（必要时 golang.org/x/sys），不得反向依赖 internal/core。
type Adapter interface {
	// ID 返回平台标识（如 windows / linux / macos）。
	ID() PlatformID
	// Capabilities 返回该平台的能力矩阵（见 01 设计文档 §5.3）。
	Capabilities() Capabilities
	// Paths 返回该平台的数据目录布局。
	Paths() PathLayout
	// Elevation 返回特权需求等级与当前提权状态。
	Elevation() Elevation
	// CoreBinaryName 返回该平台托管的 Mihomo 内核文件名（mihomo.exe / mihomo）。
	CoreBinaryName() string

	// Process 返回内核进程管理实现（W3 起）。
	Process() ProcessManager
	// Fs 返回平台文件系统判定实现（W3 起）。
	Fs() FsAdapter
	// Tun 返回 TUN 适配实现（W3 起）；平台不支持时返回 nil。
	Tun() TunAdapter
	// Proxy 返回系统代理实现（W3 起）；平台不支持时返回 nil。
	Proxy() ProxyAdapter
}
