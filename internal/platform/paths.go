package platform

import "os"

// 环境变量覆盖键：App 壳（Clash-App）与测试通过它们隔离数据目录，
// 优先级高于各平台的默认路径。
const (
	EnvConfigDir  = "CORE_CONFIG_DIR"
	EnvStateDir   = "CORE_STATE_DIR"
	EnvRuntimeDir = "CORE_RUNTIME_DIR"
	// EnvAppDir 是应用资源/数据根目录（bundled core、wintun.dll、静态 UI 等相对它定位）。
	EnvAppDir = "CORE_APP_DIR"
)

// EnvOr 返回环境变量 key 的值；未设置或为空时返回 fallback。
func EnvOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

// UserHomeDir 返回当前用户主目录；失败时返回 "."，避免空路径拼出相对根路径。
func UserHomeDir() string {
	if h, err := os.UserHomeDir(); err == nil && h != "" {
		return h
	}
	return "."
}
