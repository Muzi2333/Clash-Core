package helper

import (
	"context"
	"time"
)

// 本文件导出 helper 生命周期的入口方法，供 cmd/clash-core 的 helper 角色装配；
// 业务实现仍保留在各自的文件里（resetRunIntentOnLaunch / restoreStartup 等）。

// ResetRunIntentOnLaunch 按平台约定重置内核运行意图（Windows 桌面每次打开自动启动）。
func (h *Server) ResetRunIntentOnLaunch() { h.resetRunIntentOnLaunch() }

// ApplyStandaloneStartupPorts 应用独立部署的启动端口覆盖（APP_CONTROLLER_PORT / APP_MIXED_PORT）。
func (h *Server) ApplyStandaloneStartupPorts() error { return h.applyStandaloneStartupPorts() }

// ReconcileProxyEnvironmentOnStartup 在启动时清理历史遗留的隐式系统代理设置。
func (h *Server) ReconcileProxyEnvironmentOnStartup() (map[string]any, error) {
	return h.reconcileProxyEnvironmentOnStartup()
}

// RefreshLogPolicy 重新加载 Core 日志保留策略。
func (h *Server) RefreshLogPolicy() error { return h.refreshLogPolicy() }

// MaintainCoreLogs 周期性刷新日志策略，直到 ctx 结束。
func (h *Server) MaintainCoreLogs(ctx context.Context) { h.maintainCoreLogs(ctx) }

// RestoreStartup 在后台按退避间隔恢复托管内核（包升级对账 + 引导启动）。
func (h *Server) RestoreStartup(ctx context.Context, delays []time.Duration) error {
	return h.restoreStartup(ctx, delays)
}
