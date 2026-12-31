package helper

import (
	"time"
)

// shutdownCleanup 在程序退出、系统关机与安装器覆盖安装前，尽快把网络恢复到系统原状：
//  1. 先关闭系统代理（仅写当前系统状态，不改写 proxy-environment.json，
//     下次启动时 ReconcileProxyEnvironmentOnStartup 会按原有 enabled=true 重新开启）；
//  2. 再以较短优雅时限停止托管内核，释放 wintun 网卡与 TUN 路由。
//
// 返回的字段用于日志与调用方诊断，不依赖系统平台能力是否齐全。
func (h *Server) shutdownCleanup() map[string]any {
	started := time.Now()
	result := map[string]any{
		"ok":            true,
		"proxyDisabled": false,
		"coreStopped":   false,
	}
	if h.proxySupported() {
		settings := h.readProxySettings()
		settings.Enabled = false
		// Explicit 保持不变；applyProxySettings 只应用当前系统状态，不落盘。
		if changed, err := h.applyProxySettings(settings); err == nil {
			result["proxyDisabled"] = true
			result["proxyChanged"] = changed
		} else {
			result["proxyError"] = err.Error()
		}
	}
	h.mu.Lock()
	h.stopManagedLockedWithGrace(700 * time.Millisecond)
	h.mu.Unlock()
	result["coreStopped"] = true
	result["durationMs"] = time.Since(started).Milliseconds()
	return result
}
