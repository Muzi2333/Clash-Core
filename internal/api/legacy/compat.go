package legacy

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/Muzi2333/clash-core/internal/platform"
)

// legacyReleaseRepo 是旧「应用内更新」逻辑的默认发布仓库。
// 新项目（Clash-Core/Clash-App）的发布通道在 W6 重新接入，这里先保留占位，
// 允许通过 CLASH_FOR_FNOS_RELEASE_REPO 覆盖以维持旧测试行为。
const legacyReleaseRepo = "chenpingonline/Clash-for-fnos"

// W2 兼容层：旧 web 业务代码原本通过 internal/runtimeenv 读取部署环境、
// 以及 internal/appupdate 获取构建期仓库常量。这两个包分别因「废弃」与
// 「fnOS 专属（P3 再迁）」未进入本项目，故在此提供语义等价的最小实现。
// W3（C2 SPI 化）会把平台相关路径改为 platform SPI 输出，届时本文件应随之收敛。

func legacyEnv(name, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(name)); v != "" {
		return v
	}
	return fallback
}

// runtimePlatform 对应旧 runtimeenv.Platform()：APP_PLATFORM 环境变量，
// 未设置时保持旧默认值 fnos（旧 web 服务的原生部署形态语义）。
func runtimePlatform() string {
	return legacyEnv("APP_PLATFORM", "fnos")
}

// runtimeEtcDir 对应旧 runtimeenv.EtcDir()：配置目录。
// 优先级：CORE_CONFIG_DIR > APP_CONFIG_DIR > TRIM_PKGETC > 平台 SPI > 系统临时目录兜底。
func runtimeEtcDir() string {
	if v := legacyEnv("CORE_CONFIG_DIR", ""); v != "" {
		return v
	}
	if v := legacyEnv("APP_CONFIG_DIR", ""); v != "" {
		return v
	}
	if v := legacyEnv("TRIM_PKGETC", ""); v != "" {
		return v
	}
	if a, err := platform.Current(); err == nil {
		if dir := a.Paths().ConfigDir; dir != "" {
			return dir
		}
	}
	return filepath.Join(os.TempDir(), "clash-for-fnos-etc")
}

// runtimeVarDir 对应旧 runtimeenv.VarDir()：状态目录。
func runtimeVarDir() string {
	if v := legacyEnv("CORE_STATE_DIR", ""); v != "" {
		return v
	}
	if v := legacyEnv("APP_STATE_DIR", ""); v != "" {
		return v
	}
	if v := legacyEnv("TRIM_PKGVAR", ""); v != "" {
		return v
	}
	if a, err := platform.Current(); err == nil {
		if dir := a.Paths().StateDir; dir != "" {
			return dir
		}
	}
	return filepath.Join(os.TempDir(), "clash-for-fnos-var")
}

// runtimeAccessiblePaths 对应旧 runtimeenv.AccessiblePaths()。
func runtimeAccessiblePaths() string {
	if v := legacyEnv("APP_IMPORT_PATHS", ""); v != "" {
		return v
	}
	return os.Getenv("TRIM_DATA_ACCESSIBLE_PATHS")
}

// runtimeDisplayName 对应旧 runtimeenv.DisplayName()。新项目统一品牌为 Clash
// （见 docs/04 §2），可由 CORE_DISPLAY_NAME 覆盖（渠道后缀由打包元数据注入）。
func runtimeDisplayName(platformName string) string {
	if v := legacyEnv("CORE_DISPLAY_NAME", ""); v != "" {
		return v
	}
	return "Clash"
}

// pathWritable 跨平台判断路径是否可写（替代旧实现中的 syscall.Access，
// 该函数仅存在于 Unix）。目录用临时探针文件判断，普通文件用只写打开判断。
func pathWritable(root string) bool {
	info, err := os.Stat(root)
	if err != nil {
		return false
	}
	if info.IsDir() {
		f, err := os.CreateTemp(root, ".clash-core-probe-*")
		if err != nil {
			return false
		}
		name := f.Name()
		_ = f.Close()
		_ = os.Remove(name)
		return true
	}
	f, err := os.OpenFile(root, os.O_WRONLY, 0)
	if err != nil {
		return false
	}
	_ = f.Close()
	return true
}
