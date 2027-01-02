//go:build android

// Android 嵌入式内核（A-C4 第二阶段）：把 Mihomo 以库形态运行在应用进程内。
//
// 与 ClashMetaForAndroid 相同的接入方式：
//   - TUN 通过配置 `tun: file-descriptor: N` 直接消费 VpnService.establish() 的 fd；
//     auto-route / auto-detect-interface 必须关闭（路由由 VpnService 管理）；
//   - 出站 socket 保护通过 `component/dialer.DefaultSocketHook` 回调 Kotlin 的
//     VpnService.protect(fd)，防止内核自身流量被 VPN 回环捕获（防死循环的关键）；
//   - RESTful controller 监听 127.0.0.1:9090（与 helper parseController 的默认值
//     一致），legacy /api/status 等经 internal/mihomo Client 调用它。
package android

import (
	"context"
	"errors"
	"fmt"
	stdlog "log"
	"os"
	"path/filepath"
	"runtime/debug"
	"sync"
	"syscall"
	"time"

	"github.com/metacubex/mihomo/component/dialer"
	"github.com/metacubex/mihomo/constant"
	"github.com/metacubex/mihomo/hub"
	"github.com/metacubex/mihomo/hub/executor"
	"github.com/metacubex/mihomo/tunnel"
)

// SocketProtector 由 Kotlin 侧实现（绑定层生成 Java 接口）：
// Protect(fd) 内部调用 VpnService.protect(fd)，返回是否成功。
type SocketProtector interface {
	Protect(fd int) bool
}

// 空配置兜底：新安装尚未应用任何订阅时，内核仍可启动（仅 DIRECT，无节点）。
const kernelFallbackConfig = "mode: rule\nproxies: []\nproxy-groups: []\nrules:\n  - MATCH,DIRECT\n"

// kernelController 是嵌入式内核 RESTful controller 的固定监听地址：
// helper 的 parseController 在 etc/config.yaml 未显式配置 external-controller
// 时默认 127.0.0.1:9090，二者必须一致。
const kernelController = "127.0.0.1:9090"

var (
	kernelMu      sync.Mutex
	kernelRunning bool

	protector   SocketProtector
	protectorMu sync.RWMutex
)

func init() {
	// 与 CMFA 相同的 socket 保护钩子：DefaultSocketHook 非 nil 时，
	// mihomo 出站 dialer 忽略 interface-name/routing-mark 并走本回调。
	dialer.DefaultSocketHook = func(network, address string, conn syscall.RawConn) error {
		protectorMu.RLock()
		p := protector
		protectorMu.RUnlock()
		var hookErr error
		if err := conn.Control(func(fd uintptr) {
			switch {
			case p == nil:
				hookErr = fmt.Errorf("未注册 SocketProtector，拒绝未保护的出站连接 %s:%s", network, address)
			case !p.Protect(int(fd)):
				hookErr = fmt.Errorf("VpnService.protect 失败 %s:%s", network, address)
			}
		}); err != nil {
			return err
		}
		return hookErr
	}
}

// SetSocketProtector 注册 Kotlin 的 VpnService 保护回调（VPN 断开后置 nil）。
func SetSocketProtector(p SocketProtector) {
	protectorMu.Lock()
	protector = p
	protectorMu.Unlock()
}

// KernelRunning 报告嵌入式内核是否处于启动状态。
func KernelRunning() bool {
	kernelMu.Lock()
	defer kernelMu.Unlock()
	return kernelRunning
}

// StartEmbeddedKernel 以当前注入的 VpnService fd 启动内核（helper.KernelControl 实现）。
func StartEmbeddedKernel(_ context.Context, configPath string) error {
	fd, mtu := VpnFd()
	if fd < 0 {
		return errors.New("VpnService 尚未连接（未注入 tun fd），请先在通知栏或主页连接 VPN")
	}
	return StartKernel(configPath, fd, mtu)
}

// StopEmbeddedKernel 停止内核（helper.KernelControl 实现）。
func StopEmbeddedKernel(_ context.Context) error { return StopKernel() }

// EmbeddedKernelRunning 报告内核运行状态（helper.KernelControl 实现）。
func EmbeddedKernelRunning() bool { return KernelRunning() }

// SetEmbeddedMode 在运行中的进程内 Mihomo 中切换模式，绕过 Android cmfa
// 构建禁用的 Controller PATCH /configs 路由。kernelMu 保证切换与启动/停止串行。
func SetEmbeddedMode(mode string) error {
	kernelMu.Lock()
	defer kernelMu.Unlock()
	if !kernelRunning {
		return errors.New("嵌入式内核尚未运行")
	}
	var next tunnel.TunnelMode
	if err := next.UnmarshalText([]byte(mode)); err != nil {
		return fmt.Errorf("不支持的运行模式 %q", mode)
	}
	tunnel.SetMode(next)
	return nil
}

// ValidateEmbeddedKernel 用进程内 Mihomo 库校验配置文件（helper.KernelControl 实现，
// 替代外部内核 `mihomo -t`——Android 禁止执行应用数据目录二进制）。
func ValidateEmbeddedKernel(ctx context.Context, configPath string) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("配置校验 panic: %v\n%s", r, debug.Stack())
		}
	}()
	raw, err := os.ReadFile(configPath)
	if err != nil {
		return fmt.Errorf("读取待校验配置失败: %w", err)
	}
	paths := Current().Paths()
	constant.SetHomeDir(paths.ConfigDir)
	if geoErr := ensureGeoAssets(ctx, paths.ConfigDir, string(raw)); geoErr != nil {
		return geoErr
	}
	if _, err := executor.ParseWithBytes(raw); err != nil {
		return fmt.Errorf("Mihomo 配置校验失败: %w", err)
	}
	return nil
}

// StartKernel 以库形态启动 Mihomo：解析 managed config（etc/config.yaml，
// 不存在时写入空配置兜底），注入 VpnService fd 后应用配置并启动 controller。
// panic 被捕获并转为携带完整堆栈的错误，避免整个应用进程崩溃。
func StartKernel(configPath string, fd, mtu int) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("内核启动 panic: %v\n%s", r, debug.Stack())
		}
	}()
	kernelMu.Lock()
	defer kernelMu.Unlock()
	if kernelRunning {
		// 幂等：VpnService 与 UI「重新检测」可能先后触发启动。
		return nil
	}
	if fd < 0 {
		return errors.New("VpnService 未注入 tun fd，无法启动内核")
	}
	if configPath == "" {
		paths := Current().Paths()
		configPath = filepath.Join(paths.ConfigDir, "config.yaml")
	}
	paths := Current().Paths()
	if _, err := os.Stat(configPath); err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("读取内核配置失败: %w", err)
		}
		if err := os.MkdirAll(filepath.Dir(configPath), 0o700); err != nil {
			return fmt.Errorf("创建配置目录失败: %w", err)
		}
		if err := os.WriteFile(configPath, []byte(kernelFallbackConfig), 0o600); err != nil {
			return fmt.Errorf("写入兜底配置失败: %w", err)
		}
	}
	raw, err := os.ReadFile(configPath)
	if err != nil {
		return fmt.Errorf("读取内核配置失败: %w", err)
	}
	// mihomo 库模式的 home 目录指向 app 配置目录（geo 资产、缓存落位）。
	constant.SetHomeDir(paths.ConfigDir)
	// GEO 资产预下载：订阅配置普遍含 GEOIP/GEOSITE 规则，缺失时内核初始化失败。
	geoCtx, geoCancel := context.WithTimeout(context.Background(), 5*time.Minute)
	if geoErr := ensureGeoAssets(geoCtx, paths.ConfigDir, string(raw)); geoErr != nil {
		geoCancel()
		return geoErr
	}
	geoCancel()
	cfg, err := executor.ParseWithBytes(raw)
	if err != nil {
		return fmt.Errorf("解析内核配置失败: %w", err)
	}

	// TUN：消费 VpnService fd；路由由 VpnService.Builder 管理，关闭 auto-route。
	// auto-redirect 是 nftables 透明代理路径，仅桌面 Unix 有效；fd 模式下必须
	// 关闭，否则 sing_tun.New 报 "`auto-route` is required by `auto-redirect`"
	// （真机 Android 17 实测，且上游错误路径存在 nil Close panic）。
	tun := &cfg.General.Tun
	tun.Enable = true
	tun.FileDescriptor = fd
	tun.AutoRoute = false
	tun.AutoRedirect = false
	tun.AutoDetectInterface = false
	if tun.MTU == 0 && mtu > 0 {
		tun.MTU = uint32(mtu)
	}
	// GSO 在 Android tun fd 上未验证，保持关闭避免兼容性问题。
	tun.GSO = false
	// Android 上强制 gvisor（纯用户态栈）：默认 Mips 栈在部分新内核
	// （Android 17 实测）上创建失败；gvisor 与 CMFA 常用配置一致。
	if tun.Stack != constant.TunSystem {
		tun.Stack = constant.TunGvisor
	}
	stdlog.Printf("[android] 内核 TUN 配置: fd=%d mtu=%d stack=%d autoRoute=%v", fd, tun.MTU, tun.Stack, tun.AutoRoute)

	// controller：配置未显式指定时使用固定本机地址（与 helper 默认一致），
	// secret 沿用配置中的值（loopback only）。
	if cfg.Controller.ExternalController == "" {
		cfg.Controller.ExternalController = kernelController
	}

	hub.ApplyConfig(cfg)
	kernelRunning = true
	stdlog.Printf("[android] 嵌入式内核启动完成，controller=%s", cfg.Controller.ExternalController)
	return nil
}

// StopKernel 停止内核：清理全部 listener（含 TUN）与 provider；controller
// 服务保留（未运行时 /api/status 报连接失败属正常语义）。
func StopKernel() (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("内核停止 panic: %v\n%s", r, debug.Stack())
		}
	}()
	kernelMu.Lock()
	defer kernelMu.Unlock()
	if !kernelRunning {
		return nil
	}
	executor.Shutdown()
	kernelRunning = false
	return nil
}
