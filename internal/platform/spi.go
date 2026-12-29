package platform

import (
	"context"
	"errors"
	"syscall"
)

// ErrUnsupported 表示当前平台不支持该 SPI 能力（对应能力矩阵中为 false 的项，
// 或在目标平台尚未实现）。调用方应把它翻译成 409/501，而不是内部错误。
var ErrUnsupported = errors.New("platform: 当前平台不支持该能力")

// ---------------------------------------------------------------------------
// 进程与内核（Process）
// ---------------------------------------------------------------------------

// Signal 是平台无关的进程操作集合。
//
// 对齐 01 设计文档 §6.3：调用方只表达「探测 / 优雅终止 / 强制终止」，
// 不感知 Unix 信号与 Windows 控制台事件的差异。
type Signal int

const (
	// SignalProbe 探测进程是否存活（Unix: kill(pid, 0)；Windows: OpenProcess + GetExitCodeProcess）。
	SignalProbe Signal = iota
	// SignalTerm 请求优雅终止（Unix: SIGTERM；Windows: CTRL_BREAK_EVENT）。
	SignalTerm
	// SignalKill 强制终止（Unix: SIGKILL；Windows: TerminateProcess）。
	SignalKill
)

// ProcessInfo 描述一个被发现的 Mihomo / Clash 内核进程。
type ProcessInfo struct {
	PID        int    `json:"pid"`
	Executable string `json:"executable"`
	ConfigPath string `json:"configPath,omitempty"`
	ConfigDir  string `json:"configDir,omitempty"`
	// Managed 表示该进程的可执行文件与托管内核一致（属于本应用）；
	// 外部内核（如 Clash Verge）只发现、不终止。
	Managed bool `json:"managed"`
}

// ProcessManager 抽象内核进程的发现与生命周期操作。
type ProcessManager interface {
	// List 枚举本机疑似内核进程（含外部内核）。
	List(ctx context.Context) ([]ProcessInfo, error)
	// Signal 执行探测/优雅终止/强制终止。
	Signal(pid int, sig Signal) error
	// ExecutablePath 返回 pid 的可执行文件路径（用于确认进程身份，避免误杀）。
	ExecutablePath(pid int) (string, error)
	// DetachAttr 返回让被托管内核运行在独立进程组所需的 SysProcAttr
	// （Unix: Setpgid；Windows: CREATE_NEW_PROCESS_GROUP）。返回值可直接赋给
	// exec.Cmd.SysProcAttr。
	DetachAttr() *syscall.SysProcAttr
}

// PortOwner 描述监听某个本地地址的进程身份；由可选的 PortInspector 提供。
type PortOwner struct {
	PID  int    `json:"pid"`
	Exe  string `json:"exe,omitempty"`
	Name string `json:"name,omitempty"`
}

// PortInspector 是可选的平台能力：按 "tcp/127.0.0.1:9090" 形式的键返回监听者。
// 未实现该能力的平台退化为「只知道端口被占、不知道占用者」，不影响核心功能。
type PortInspector interface {
	PortOwners(ctx context.Context) (map[string]PortOwner, error)
}

// ---------------------------------------------------------------------------
// 文件系统访问（Fs）
// ---------------------------------------------------------------------------

// FsAdapter 抽象与平台相关的文件系统判定。
type FsAdapter interface {
	// Writable 报告当前进程能否写入 path（目录或文件）。
	// Unix 用 access(2)；Windows 用试写探针（无 syscall.Access）。
	Writable(path string) bool
}

// ---------------------------------------------------------------------------
// TUN（Tun）
// ---------------------------------------------------------------------------

// TunState 是只读的 TUN 接口检查结果（不分配适配器、不改路由）。
type TunState struct {
	Name    string `json:"name"`
	Checked bool   `json:"checked"`
	Exists  bool   `json:"exists"`
	Up      bool   `json:"up"`
	TUN     bool   `json:"tun"`
	Reason  string `json:"reason,omitempty"`
}

// TunProbe 是 TUN 运行条件探测结果。
type TunProbe struct {
	// Driver 表示驱动/组件可用（Windows: wintun.dll；Linux: /dev/net/tun 或内核模块）。
	Driver bool `json:"driver"`
	// Device 表示设备节点可用（Linux: /dev/net/tun；Windows 与 Driver 同义）。
	Device bool   `json:"device"`
	Usable bool   `json:"usable"`
	Error  string `json:"error,omitempty"`
}

// TunAdapter 抽象 TUN 相关能力。
type TunAdapter interface {
	// Inspect 只读检查指定名称的 TUN 接口状态。
	Inspect(name string) TunState
	// Probe 探测 TUN 运行条件（驱动/设备节点）。
	Probe() TunProbe
	// Repair 尝试修复 TUN 运行条件（如创建 /dev/net/tun）；平台不支持时返回 ErrUnsupported。
	Repair() error
}

// ---------------------------------------------------------------------------
// 系统代理（Proxy）
// ---------------------------------------------------------------------------

// ProxyTargets 是 Unix 环境变量写入目标的选择开关（Windows 忽略）。
type ProxyTargets struct {
	Environment bool `json:"environment"`
	Profile     bool `json:"profile"`
	Bashrc      bool `json:"bashrc"`
}

// ProxySettings 是系统代理设置（与旧 helper 的 proxy-environment.json 同构）。
type ProxySettings struct {
	Enabled         bool         `json:"enabled"`
	Explicit        bool         `json:"explicit,omitempty"`
	FollowMixedPort bool         `json:"followMixedPort,omitempty"`
	Port            int          `json:"port"`
	NoProxy         string       `json:"noProxy,omitempty"`
	Targets         ProxyTargets `json:"targets,omitempty"`
}

// ProxyVariable 是代理状态中的一个变量（注册表值或环境变量行）。
type ProxyVariable struct {
	Key   string `json:"key"`
	Value any    `json:"value"`
	Line  int    `json:"line,omitempty"`
}

// ProxyFile 是代理状态中的一个写入目标（注册表键或配置文件）。
type ProxyFile struct {
	Path      string          `json:"path"`
	Exists    bool            `json:"exists"`
	Readable  bool            `json:"readable"`
	Variables []ProxyVariable `json:"variables"`
	Error     string          `json:"error,omitempty"`
}

// ProxyStatus 是系统代理的当前状态。
type ProxyStatus struct {
	Files  []ProxyFile `json:"files"`
	Active bool        `json:"active"`
	Note   string      `json:"note,omitempty"`
}

// ProxyApplyOptions 是写入系统代理时的附加选项。
type ProxyApplyOptions struct {
	// BackupDir 非空时，Unix 在修改目标文件前把原文件备份到该目录。
	// Windows 注册表不产生文件备份，忽略此项。
	BackupDir string
}

// ProxyAdapter 抽象系统代理的写入、清除与状态读取。
type ProxyAdapter interface {
	// Supported 报告本平台是否支持系统代理（对应能力 hostProxyEnvironment）。
	Supported() bool
	// Apply 按设置应用（或清除）系统代理，返回被修改位置的人类可读标识。
	Apply(settings ProxySettings, opts ProxyApplyOptions) (changed []string, err error)
	// Status 读取当前系统代理状态。
	Status() (ProxyStatus, error)
}

// ---------------------------------------------------------------------------
// 兼容矩阵校验辅助
// ---------------------------------------------------------------------------

// CapabilityMatrix 是 01 设计文档 §5.3 的机器可读版本，供平台实现的自测
// 与文档一致性检查使用（新增平台或调整能力时一并修改）。
var CapabilityMatrix = map[PlatformID]Capabilities{
	Windows: {Tun: true, HostProxyEnvironment: true, ExternalCore: true, AutoStart: true, DeepLink: true, ProxyAuth: true, UILanguage: true},
	Linux:   {Tun: true, HostProxyEnvironment: true, BypassRouter: true, AppUpdates: true, ExternalCore: true, AutoStart: true, DeepLink: true, ProxyAuth: true, UILanguage: true},
	FnOS:    {Tun: true, HostProxyEnvironment: true, BypassRouter: true, InstalledApps: true, AppIcons: true, AppUpdates: true, ExternalCore: true, AutoStart: true, DeepLink: true, FolderAuth: true, ProxyAuth: true, UILanguage: true},
	Docker:  {Tun: true, ExternalCore: true},
	Android: {Tun: true, InstalledApps: true, AppIcons: true, AppUpdates: true, Foreground: true, AutoStart: true, DeepLink: true, ProxyAuth: true, UILanguage: true},
	MacOS:   {Tun: true, HostProxyEnvironment: true, InstalledApps: true, AppUpdates: true, ExternalCore: true, AutoStart: true, DeepLink: true, ProxyAuth: true, UILanguage: true},
	IOS:     {Tun: true, AppUpdates: true, DeepLink: true, ProxyAuth: true, UILanguage: true},
}
