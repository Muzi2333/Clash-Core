package helper

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"github.com/Muzi2333/clash-core/internal/platform"
)

// proxyOptions 是平台 SPI 代理能力的运行时选项。
// Windows 额外提供 ProxyBackupDir 与 Existing 判定（是否已有代理配置/注册表值），
// 以避免全新安装时无谓改写当前用户的 Internet Settings。
func (h *Server) proxyOptions() platform.ProxyApplyOptions {
	return platform.ProxyApplyOptions{BackupDir: filepath.Join(h.config.backupDir, "proxy-environment")}
}

func (h *Server) proxyExisting() bool {
	if _, err := os.Stat(h.config.proxySettingsFile); err == nil {
		return true
	}
	if h.proxy == nil {
		return false
	}
	status, err := h.proxy.Status()
	if err != nil {
		return false
	}
	if status.Active {
		return true
	}
	for _, file := range status.Files {
		for _, variable := range file.Variables {
			if variable.Key == "ProxyServer" {
				if text, ok := variable.Value.(string); ok && strings.TrimSpace(text) != "" {
					return true
				}
			}
		}
	}
	return false
}

// proxySettings 是 proxy-environment.json 的持久化结构（与旧 helper 字段完全一致，
// 不使用 omitempty 以保证 target 开关的 false 值能正确落盘）。
type proxySettings struct {
	Enabled         bool         `json:"enabled"`
	Explicit        bool         `json:"explicit"`
	FollowMixedPort bool         `json:"followMixedPort"`
	Port            int          `json:"port"`
	NoProxy         string       `json:"noProxy"`
	Targets         proxyTargets `json:"targets"`
}

type proxyTargets struct {
	Environment bool `json:"environment"`
	Profile     bool `json:"profile"`
	Bashrc      bool `json:"bashrc"`
}

func defaultProxySettings() proxySettings {
	value := proxySettings{Enabled: false, FollowMixedPort: true, Port: 7890, NoProxy: "localhost,127.0.0.1,::1"}
	value.Targets = proxyTargets{Environment: true, Profile: true, Bashrc: true}
	return value
}

func (s proxySettings) platform() platform.ProxySettings {
	return platform.ProxySettings{
		Enabled:         s.Enabled,
		Explicit:        s.Explicit,
		FollowMixedPort: s.FollowMixedPort,
		Port:            s.Port,
		NoProxy:         s.NoProxy,
		Targets: platform.ProxyTargets{
			Environment: s.Targets.Environment,
			Profile:     s.Targets.Profile,
			Bashrc:      s.Targets.Bashrc,
		},
	}
}

func (h *Server) readProxySettings() proxySettings {
	value := defaultProxySettings()
	body, _ := os.ReadFile(h.config.proxySettingsFile)
	_ = json.Unmarshal(body, &value)
	if value.Port < 1 || value.Port > 65535 {
		value.Port = 7890
	}
	if strings.TrimSpace(value.NoProxy) == "" {
		value.NoProxy = "localhost,127.0.0.1,::1"
	}
	return value
}

func sanitizeNoProxy(value string) (string, error) {
	value = strings.TrimSpace(value)
	if len(value) > 2048 || strings.ContainsAny(value, "\r\n\x00\"'") {
		return "", fail(400, "NO_PROXY 格式无效")
	}
	return value, nil
}

// applyProxySettings 统一通过平台 SPI 的 ProxyAdapter 写入/清除系统代理。
func (h *Server) applyProxySettings(settings proxySettings) ([]string, error) {
	if !h.proxySupported() {
		return nil, fail(409, "当前平台不支持系统代理管理")
	}
	changed, err := h.proxy.Apply(settings.platform(), h.proxyOptions())
	if err != nil {
		return changed, err
	}
	if changed == nil {
		changed = []string{}
	}
	return changed, nil
}

func (h *Server) saveProxySettings(settings proxySettings, changed []string) (map[string]any, error) {
	bodyJSON, _ := json.MarshalIndent(settings, "", "  ")
	if err := atomicWrite(h.config.proxySettingsFile, bodyJSON, 0o600); err != nil {
		return nil, err
	}
	status, err := h.proxyEnvironment()
	if err != nil {
		return nil, err
	}
	status["operation"] = map[string]any{"changed": changed}
	return status, nil
}

// reconcileProxyEnvironmentOnStartup 在启动时校正隐式设置：
// 旧版本可能在保存网络/TUN 设置时意外生成 enabled=true 但 explicit=false 的文件，
// 这类文件不体现用户意图，统一关闭并仅清理托管块。
func (h *Server) reconcileProxyEnvironmentOnStartup() (map[string]any, error) {
	if !h.proxySupported() {
		return map[string]any{"supported": false}, nil
	}
	if h.isWindows() && !h.proxyExisting() {
		// Windows 代理存在于注册表，不存在「孤儿托管块」；仅当已有代理配置或注册表
		// 存在代理值时才对账，全新安装不改写当前用户的 Internet Settings。
		return map[string]any{"ok": true}, nil
	}
	settings := h.readProxySettings()
	if !settings.Explicit {
		settings.Enabled = false
	}
	changed, err := h.applyProxySettings(settings)
	if err != nil {
		return nil, err
	}
	return h.saveProxySettings(settings, changed)
}

func (h *Server) updateProxyEnvironment(body map[string]any) (map[string]any, error) {
	if !h.proxySupported() {
		return nil, fail(409, "当前平台不支持系统代理管理")
	}
	settings := h.readProxySettings()
	if value, ok := body["enabled"].(bool); ok {
		settings.Enabled = value
		settings.Explicit = true
	}
	if value, ok := body["followMixedPort"].(bool); ok {
		settings.FollowMixedPort = value
	}
	if value, ok := body["port"].(float64); ok {
		settings.Port = int(value)
	}
	if settings.Port < 1 || settings.Port > 65535 {
		return nil, fail(400, "代理端口无效")
	}
	if value, ok := body["noProxy"].(string); ok {
		clean, err := sanitizeNoProxy(value)
		if err != nil {
			return nil, err
		}
		settings.NoProxy = clean
	}
	if targets, ok := body["targets"].(map[string]any); ok {
		if v, ok := targets["environment"].(bool); ok {
			settings.Targets.Environment = v
		}
		if v, ok := targets["profile"].(bool); ok {
			settings.Targets.Profile = v
		}
		if v, ok := targets["bashrc"].(bool); ok {
			settings.Targets.Bashrc = v
		}
	}
	if settings.FollowMixedPort {
		if raw, err := os.ReadFile(h.config.managedConfig); err == nil {
			_, _, settings.Port = parseController(string(raw))
		}
	}
	changed, err := h.applyProxySettings(settings)
	if err != nil {
		return nil, err
	}
	return h.saveProxySettings(settings, changed)
}

func (h *Server) syncProxyEnvironment() (map[string]any, error) {
	if !h.proxySupported() {
		return map[string]any{"supported": false}, nil
	}
	settings := h.readProxySettings()
	changed, err := h.applyProxySettings(settings)
	if err != nil {
		return nil, err
	}
	return h.saveProxySettings(settings, changed)
}

func (h *Server) proxyEnvironment() (map[string]any, error) {
	if !h.proxySupported() {
		return nil, fail(409, "当前平台不支持系统代理管理")
	}
	status, err := h.proxy.Status()
	if err != nil {
		return nil, err
	}
	files := make([]any, 0, len(status.Files))
	for _, file := range status.Files {
		item := map[string]any{"path": file.Path, "exists": file.Exists, "readable": file.Readable, "variables": []any{}}
		if len(file.Variables) > 0 {
			variables := make([]any, 0, len(file.Variables))
			for _, variable := range file.Variables {
				entry := map[string]any{"key": variable.Key, "value": variable.Value}
				if variable.Line > 0 {
					entry["line"] = variable.Line
				}
				variables = append(variables, entry)
			}
			item["variables"] = variables
		}
		if file.Error != "" {
			item["error"] = file.Error
		}
		files = append(files, item)
	}
	settings := h.readProxySettings()
	// Windows 以注册表实际开关为准；Unix 以保存的期望状态为准（与旧 helper 一致）。
	active := settings.Enabled
	if h.isWindows() {
		active = status.Active
	}
	management := map[string]any{"active": active, "settings": settings}
	if status.Note != "" {
		management["note"] = status.Note
	}
	return map[string]any{
		"ok":                true,
		"files":             files,
		"helperEnvironment": []any{},
		"mihomoEnvironment": map[string]any{"pid": nil, "variables": []any{}},
		"management":        management,
	}, nil
}

// proxyBackupDir 返回系统代理备份目录（供诊断提示使用）。
func (h *Server) proxyBackupDir() string {
	return filepath.Join(h.config.backupDir, "proxy-environment")
}
