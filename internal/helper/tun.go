package helper

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Muzi2333/clash-core/internal/platform"
)

// Probes never allocate an interface or change routes. Repair is a separate,
// explicit operation with fixed steps; request data is not executed.
var tunRepairMu sync.Mutex

// tunInterface 通过平台 SPI 只读检查指定接口状态。
// SPI 未提供 TUN 能力（h.tun == nil）时返回 interface-check-unsupported。
func (h *Server) tunInterface(name string) platform.TunState {
	if h.tun == nil {
		return platform.TunState{Name: name, Reason: "interface-check-unsupported"}
	}
	return h.tun.Inspect(name)
}

func (h *Server) tunDiagnostics() map[string]any {
	probe := platform.TunProbe{}
	if h.tun != nil {
		probe = h.tun.Probe()
	}
	proc := h.primary()
	platformID := h.adapter.ID()
	platformName := string(platformID)
	kernel := ""
	if body, err := os.ReadFile("/proc/sys/kernel/osrelease"); err == nil {
		kernel = strings.TrimSpace(string(body))
	}

	if platformID == platform.Windows {
		// Windows uses the wintun adapter managed entirely by Mihomo; there is no
		// /dev/net/tun or NET_ADMIN capability to probe. The helper is UAC-elevated,
		// so a running managed Core is sufficient for TUN to work.
		elevated := processElevated()
		permission := proc != nil && proc.Managed && elevated
		supported := probe.Usable && permission
		capability := map[string]any{
			"scope": "host", "supported": supported, "tunDevice": probe.Device,
			"permission": permission, "reason": "", "message": "当前 Mihomo 具备 TUN 所需权限，可直接启用",
		}
		diagnostics := map[string]any{"capability": capability, "probe": probe, "platform": platformName, "os": platformName, "arch": hostArch(), "kernel": "", "repairable": false}
		if !probe.Driver {
			capability["reason"], capability["message"] = "wintun-driver-missing", "未检测到 Wintun 驱动，请确认安装包已随 Core 附带 wintun.dll 并以管理员身份运行"
		} else if proc == nil {
			capability["reason"], capability["message"] = "core-not-running", "当前未检测到运行中的 Mihomo Core"
			if conflict := h.managedPortConflict(); conflict != nil {
				capability["reason"] = "port-conflict"
				capability["message"] = "托管内核启动端口被其他程序占用（可能是旧版客户端），请退出占用程序或点击「修改端口」后重试"
				diagnostics["portConflict"] = conflict.Error()
			}
		} else if !elevated {
			capability["reason"], capability["message"] = "admin-required", "TUN 需要管理员权限，请以管理员身份运行 Clash Manager"
		} else if !permission {
			capability["reason"], capability["message"] = "permission-denied", "当前 Mihomo 不是 Manager 托管进程，无法确认 TUN 权限"
		}
		return diagnostics
	}

	capability := resolveTunCapability(proc, probe.Device, platformID, processElevated())
	if platformID == platform.Linux || platformID == platform.Docker {
		// Check the actual Core capability rather than inferring it from Helper UID.
		if proc != nil {
			status, err := os.ReadFile(fmt.Sprintf("/proc/%d/status", proc.PID))
			capability["permission"] = err == nil && hasNetAdmin(string(status))
		}
	}
	permission, _ := capability["permission"].(bool)
	capability["supported"] = probe.Usable && permission
	switch {
	case platformID != platform.Linux && platformID != platform.Docker:
		capability["reason"], capability["message"] = "unsupported-platform", "TUN diagnostics require Linux"
	case !probe.Device && !probe.Driver:
		capability["reason"], capability["message"] = "tun-driver-unavailable", "未检测到 TUN 设备与已加载驱动，可尝试修复；虚拟机需确认宿主支持 TUN"
	case !probe.Device:
		capability["reason"], capability["message"] = "tun-device-missing", "TUN 驱动已加载，但缺少 /dev/net/tun，可尝试修复设备节点"
	case !probe.Usable:
		capability["reason"], capability["message"] = "tun-device-unusable", "TUN 设备无法访问，请检查设备权限或容器设备透传"
	case proc == nil:
		capability["reason"], capability["message"] = "core-not-running", "当前未检测到运行中的 Mihomo Core"
	case !permission:
		capability["reason"], capability["message"] = "permission-denied", "当前 Mihomo 缺少 TUN 所需的 NET_ADMIN 权限"
	}
	repairable := platformID == platform.Linux && processElevated() && !probe.Usable && probe.Error == ""
	return map[string]any{"capability": capability, "probe": probe, "platform": platformName, "os": platformName, "arch": hostArch(), "kernel": kernel, "repairable": repairable}
}

// resolveTunCapability 结合进程归属、设备可用性与运行身份给出 TUN 能力结论。
// platformID 来自 adapter.ID()，替代旧 runtimeenv 的平台判定。
func resolveTunCapability(proc *processInfo, tunDevice bool, platformID platform.PlatformID, elevated bool) map[string]any {
	standalone := platformID != platform.FnOS
	permission := proc != nil && (proc.Managed || elevated)
	if platformID == platform.Windows {
		permission = proc != nil && proc.Managed && elevated
	} else if standalone {
		permission = false
		if proc != nil {
			body, err := os.ReadFile(fmt.Sprintf("/proc/%d/status", proc.PID))
			permission = err == nil && hasNetAdmin(string(body))
		}
	}
	supported := tunDevice && permission
	reason, message := "", "当前 Mihomo 具备 TUN 所需权限，可直接启用"
	if !tunDevice {
		reason, message = "tun-device-missing", "当前系统没有 /dev/net/tun，暂不能启用 TUN"
	} else if proc == nil {
		reason, message = "core-not-running", "当前未检测到运行中的 Mihomo Core"
	} else if !permission {
		reason, message = "permission-denied", "当前 Mihomo 缺少 TUN 所需的 NET_ADMIN 权限"
	}
	scope := "host"
	if platformID == platform.Docker {
		scope = platform.EnvOr("APP_NETWORK_SCOPE", "container")
	}
	if supported && scope != "host" {
		message = "TUN 仅作用于容器网络；接管宿主需要使用 Host 网络部署"
	}
	return map[string]any{"scope": scope, "supported": supported, "tunDevice": tunDevice, "permission": permission, "reason": reason, "message": message}
}

func loadTunModule(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	for _, path := range []string{"/usr/sbin/modprobe", "/sbin/modprobe"} {
		if info, err := os.Stat(path); err == nil && !info.IsDir() {
			output, err := exec.CommandContext(ctx, path, "tun").CombinedOutput()
			if err != nil {
				return fmt.Errorf("%w: %.1024s", err, output)
			}
			return nil
		}
	}
	return fmt.Errorf("modprobe is not installed")
}

// repairTun 尝试修复 TUN 运行条件：加载内核模块（如缺失驱动）并补建设备节点。
// 只修复宿主环境，不会启用 TUN 或修改任何 Core 配置。
func (h *Server) repairTun(ctx context.Context) map[string]any {
	tunRepairMu.Lock()
	defer tunRepairMu.Unlock()
	before := h.tunDiagnostics()
	allowed, _ := before["repairable"].(bool)
	steps := []string{}
	var err error
	switch {
	case h.tun == nil:
		err = fail(409, "当前平台不支持 TUN 诊断")
	case !allowed:
		err = fail(409, "当前环境不能自动修复 TUN，请在宿主系统检查驱动、设备透传与权限")
	default:
		probe := h.tun.Probe()
		if probe.Usable {
			break
		}
		if probe.Error != "" {
			err = fmt.Errorf("TUN 设备检查失败: %s", probe.Error)
			break
		}
		if !probe.Driver {
			if loadErr := loadTunModule(ctx); loadErr != nil {
				err = fmt.Errorf("加载 TUN 驱动失败，请检查内核支持或虚拟机设备透传: %w", loadErr)
				break
			}
			steps = append(steps, "module-loaded")
			probe = h.tun.Probe()
		}
		if !probe.Driver {
			err = fmt.Errorf("内核未注册 TUN 驱动，请检查宿主系统支持")
			break
		}
		if !probe.Device {
			if repairErr := h.tun.Repair(); repairErr != nil {
				if errors.Is(repairErr, platform.ErrUnsupported) {
					err = fmt.Errorf("当前平台不支持自动修复 TUN 设备节点")
				} else {
					err = fmt.Errorf("创建 TUN 设备节点失败: %w", repairErr)
				}
				break
			}
			steps = append(steps, "device-created")
		}
		if after := h.tun.Probe(); !after.Usable {
			err = fmt.Errorf("TUN 修复后仍不可用，请检查设备权限或宿主透传: %s", after.Error)
		}
	}
	result := h.tunDiagnostics()
	result["steps"] = steps
	result["ok"] = err == nil
	if err != nil {
		result["error"] = err.Error()
	}
	return result
}

// tunVersionFeatures 依据内核版本推断默认 TUN 栈与可用特性（mihomo 1.19.x 起）。
func tunVersionFeatures(version string) map[string]any {
	var major, minor, patch int
	known := false
	if n, _ := fmt.Sscanf(strings.TrimPrefix(version, "v"), "%d.%d.%d", &major, &minor, &patch); n == 3 {
		known = true
	}
	atLeast := func(requiredPatch int) bool {
		return known && (major > 1 || (major == 1 && (minor > 19 || (minor == 19 && patch >= requiredPatch))))
	}
	defaultStack := "gvisor"
	if atLeast(32) {
		defaultStack = "mips"
	}
	if !known {
		defaultStack = ""
	}
	return map[string]any{"coreVersion": version, "defaultStack": defaultStack, "mips": atLeast(31), "congestionController": atLeast(32)}
}

// hasNetAdmin 解析 /proc/<pid>/status 的 CapEff 判断进程是否拥有 NET_ADMIN（bit 12）。
func hasNetAdmin(status string) bool {
	for _, line := range strings.Split(status, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 2 && fields[0] == "CapEff:" {
			bits, err := strconv.ParseUint(fields[1], 16, 64)
			return err == nil && bits&(1<<12) != 0
		}
	}
	return false
}
