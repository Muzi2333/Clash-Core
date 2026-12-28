package main

import (
	"net/http"
	"os"
	"path/filepath"

	"github.com/Muzi2333/clash-core/internal/api/legacy"
	"github.com/Muzi2333/clash-core/internal/platform"
)

// newLegacyGateway 按平台 SPI 的目录布局装配 W2 兼容层（旧 web 网关）。
//
// 约定：
//   - 配置目录 = Paths.ConfigDir；状态目录 = Paths.StateDir（CORE_CONFIG_DIR /
//     CORE_STATE_DIR 已在平台适配器内处理）。
//   - 监听方式由入口决定：serve 只用 TCP，故 ListenAddr 传实际监听地址，
//     使旧鉴权判定认为「非 fnOS 原生 socket 入口」。
//   - 桌面壳/本机回环默认受信：仅当平台为 windows（W1 起的 P1 目标）或显式
//     设置 CORE_LOCAL_TRUSTED=1 时免登录；fnos/linux/docker 保持旧行为。
//   - 静态资源目录：CORE_PUBLIC_DIR > PUBLIC_DIR > APP_DIR/public（旧 Clash-Win 布局）。
func newLegacyGateway(adapter platform.Adapter, opt serveOptions) *legacy.Gateway {
	paths := adapter.Paths()
	platformID := string(adapter.ID())

	publicDir := platform.EnvOr("CORE_PUBLIC_DIR", "")
	if publicDir == "" {
		publicDir = os.Getenv("PUBLIC_DIR")
	}
	if publicDir == "" {
		publicDir = filepath.Join(platform.EnvOr("APP_DIR", ""), "public")
	}

	trusted := platformID == string(platform.Windows)
	switch platform.EnvOr("CORE_LOCAL_TRUSTED", "") {
	case "1", "true":
		trusted = true
	case "0", "false":
		trusted = false
	}

	return legacy.New(legacy.Options{
		Platform:         platformID,
		ConfigDir:        paths.ConfigDir,
		StateDir:         paths.StateDir,
		PublicDir:        publicDir,
		ListenAddr:       opt.listen,
		AuthUser:         platform.EnvOr("CORE_AUTH_USER", platform.EnvOr("APP_AUTH_USER", "admin")),
		AuthPassword:     os.Getenv("APP_AUTH_PASSWORD"),
		AuthSecure:       os.Getenv("APP_AUTH_COOKIE_SECURE") == "1",
		LocalTrusted:     trusted,
		AccessiblePaths:  platform.EnvOr("CORE_ACCESSIBLE_PATHS", ""),
		PrivilegedSocket: legacyPrivateSocket(paths),
		ReleaseRepo:      platform.EnvOr("CORE_RELEASE_REPO", ""),
	})
}

// legacyPrivateSocket 返回特权 helper 的本地通信地址。
// 目前沿用旧 PRIV_SOCKET_PATH（W3 改为 SPI transport 后移除）。
func legacyPrivateSocket(paths platform.PathLayout) string {
	if v := platform.EnvOr("PRIV_SOCKET_PATH", ""); v != "" {
		return v
	}
	return filepath.Join(paths.RuntimeDir, "clash-core-priv.sock")
}

// legacyDeps 把网关包装为 api.Deps.Legacy；网关为 nil 时返回 nil。
func legacyDeps(gw *legacy.Gateway) http.Handler {
	if gw == nil {
		return nil
	}
	return gw.Handler()
}
