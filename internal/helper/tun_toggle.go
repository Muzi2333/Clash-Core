package helper

import (
	"context"
	"fmt"
)

// prepareTunToggle 生成 TUN 开关的配置事务（沿用旧 helper 的校验顺序）：
// 启用前先检查 TUN 能力；关闭时若 Core 未运行则只保存配置（离线事务）。
func (h *Server) prepareTunToggle(ctx context.Context, enabled bool) (map[string]any, error) {
	proc := h.primary()
	if proc == nil && (enabled || h.readMode() != "managed") {
		return nil, fail(409, "当前未检测到运行中的 Mihomo Core")
	}
	if enabled {
		capability := h.tunDiagnostics()["capability"].(map[string]any)
		if supported, _ := capability["supported"].(bool); !supported {
			return nil, fail(409, fmt.Sprint(capability["message"]))
		}
	}
	active, err := h.networkConfig()
	if err != nil {
		return nil, err
	}
	raw := active["content"].(string)
	previous := yamlNestedBoolean(raw, "tun", "enable", false)
	effective, err := replaceNestedBoolean(raw, "tun", "enable", enabled)
	if err != nil {
		return nil, err
	}
	tunPatch := map[string]any{"enable": enabled}
	if enabled && h.isWindows() && yamlNestedBoolean(effective, "tun", "auto-redirect", false) {
		// auto-redirect (nftables/iptables) is Linux-only; disable it on Windows
		// so Mihomo uses the wintun auto-route path cleanly.
		effective, err = replaceNestedBoolean(effective, "tun", "auto-redirect", false)
		if err != nil {
			return nil, err
		}
		tunPatch["auto-redirect"] = false
	}
	effective, dnsHijackDisabled, err := guardTunDNSHijack(effective, enabled)
	if err != nil {
		return nil, err
	}
	if dnsHijackDisabled {
		tunPatch["dns-hijack"] = []any{}
	}
	prepared, err := h.prepareConfigCandidate(ctx, effective, false, true)
	if err != nil {
		return nil, err
	}
	prepared["managed"] = proc != nil && proc.Managed
	prepared["offline"] = proc == nil
	if proc == nil {
		if id, ok := prepared["txId"].(string); ok {
			h.mu.Lock()
			if tx := h.transactions[id]; tx != nil {
				tx.Offline = true
			}
			h.mu.Unlock()
		}
	}
	prepared["enabled"] = enabled
	prepared["previousEnabled"] = previous
	h.attachUserSettings(prepared, map[string]any{"tun": tunPatch})
	if _, disabled := tunPatch["dns-hijack"]; disabled {
		prepared["dnsHijackDisabled"] = true
	}
	prepared["validation"] = map[string]any{"ok": false, "pending": true, "method": "mihomo-test"}
	return prepared, nil
}
