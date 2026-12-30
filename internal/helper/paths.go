// Package helper 实现 serve --role=helper 的特权执行层：本机可达的 HTTP 端点、
// 白名单路由、Bearer token 鉴权、PathGuard 与配置事务。
//
// 旧 Clash-Win helper（cmd/clash-for-fnos-helper）的业务能力在这里收敛为
// Clash-Core 的单二进制双角色之一；平台相关操作一律通过 platform.Adapter
// 的 SPI 完成（Process / Fs / Tun / Proxy / Elevation / Paths）。
package helper

import (
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/Muzi2333/clash-core/internal/platform"
)

// TokenEnv 是 helper 访问口令的环境变量名（与 internal/privileged 保持一致）。
const TokenEnv = "CORE_HELPER_TOKEN"

// maxBody 是请求体上限（12 MiB），与旧 helper 一致。
const maxBody = 12 << 20

// nonRootEnv 是开发调试时跳过提权检查的环境变量名。
const nonRootEnv = "CLASH_HELPER_ALLOW_NON_ROOT"

type helperConfig struct {
	configDir          string
	stateDir           string
	appDir             string
	managedCoreDir     string
	managedCore        string
	managedPID         string
	managedLog         string
	managedConfigDir   string
	managedConfig      string
	coreModeFile       string
	bootstrapMetaFile  string
	stageDir           string
	backupDir          string
	proxySettingsFile  string
	iconSettingsFile   string
	runStateFile       string
	userSettingsFile   string
	upgradeMarker      string
	preflightPrefsFile string
	auditDir           string
	tempPortsFile      string
}

// loadConfig 依据平台路径布局计算 helper 使用的全部文件位置。
//
// 约定（W3c）：
//   - 托管配置与 legacy 对齐：ConfigDir/config.yaml（-d 与 GEO homeDir 均为 ConfigDir）；
//   - 托管内核：StateDir/managed-core/<CoreBinaryName>；
//   - 其余状态文件保持旧 helper 的相对布局，根目录映射到 ConfigDir / StateDir。
func loadConfig(adapter platform.Adapter) helperConfig {
	paths := adapter.Paths()
	configDir := paths.ConfigDir
	stateDir := paths.StateDir
	managedCoreDir := filepath.Join(stateDir, "managed-core")
	coreName := adapter.CoreBinaryName()
	if adapter.ID() == platform.Windows {
		// 升级兼容：旧 Windows 构建可能把内核存成无 .exe 的 mihomo，
		// 确认 DOS/PE "MZ" 头后迁移到 mihomo.exe。
		legacy := filepath.Join(managedCoreDir, "mihomo")
		target := filepath.Join(managedCoreDir, coreName)
		if !fileExists(target) && fileExists(legacy) && hasWindowsPEHeader(legacy) {
			if err := os.Rename(legacy, target); err != nil {
				coreName = "mihomo"
			}
		}
	}
	return helperConfig{
		configDir:          configDir,
		stateDir:           stateDir,
		appDir:             paths.AppDir,
		managedCoreDir:     managedCoreDir,
		managedCore:        filepath.Join(managedCoreDir, coreName),
		managedPID:         filepath.Join(managedCoreDir, "mihomo.pid"),
		managedLog:         filepath.Join(managedCoreDir, "mihomo.log"),
		managedConfigDir:   configDir,
		managedConfig:      filepath.Join(configDir, "config.yaml"),
		coreModeFile:       filepath.Join(configDir, "core-mode.json"),
		bootstrapMetaFile:  filepath.Join(configDir, "managed-core-meta.json"),
		stageDir:           filepath.Join(stateDir, "core-stage"),
		backupDir:          filepath.Join(configDir, "system-backups"),
		proxySettingsFile:  filepath.Join(configDir, "proxy-environment.json"),
		iconSettingsFile:   filepath.Join(configDir, "app-icon.json"),
		runStateFile:       filepath.Join(configDir, "core-run-state.json"),
		userSettingsFile:   filepath.Join(configDir, "core-user-settings.json"),
		upgradeMarker:      filepath.Join(stateDir, "bundled-core-upgrade.pending"),
		preflightPrefsFile: filepath.Join(configDir, "preflight-preferences.json"),
		auditDir:           filepath.Join(stateDir, "audit"),
		tempPortsFile:      filepath.Join(stateDir, "temp-ports.json"),
	}
}

// hasWindowsPEHeader 读取文件头两个字节判断是否为 PE 可执行文件（MZ）。
func hasWindowsPEHeader(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	var magic [2]byte
	if _, err := io.ReadFull(f, magic[:]); err != nil {
		return false
	}
	return magic[0] == 'M' && magic[1] == 'Z'
}

// stringField 取 body 中字符串字段（去除首尾空白）。
func stringField(body map[string]any, key string) string {
	value, _ := body[key].(string)
	return strings.TrimSpace(value)
}

// boolField 取 body 中布尔字段，缺省为 false。
func boolField(body map[string]any, key string) bool {
	value, _ := body[key].(bool)
	return value
}
