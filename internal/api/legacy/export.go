package legacy

import (
	"context"
	"log"
	"net/http"
	"path/filepath"
	"time"

	"github.com/Muzi2333/clash-core/internal/mihomo"
)

// Options 是构造旧网关（W2b 兼容层）所需的显式配置。
// 旧实现的 loadConfig() 从 APP_*/TRIM_* 环境变量读取并默认 fnos 形态；
// 新 Core 由入口（cmd/clash-core）按平台 SPI 的目录布局显式传入。
type Options struct {
	// Platform 平台标识（windows/linux/fnos/docker/macos/android）。
	Platform string
	// ConfigDir / StateDir 数据目录（来自 platform SPI）。
	ConfigDir string
	StateDir  string
	// PublicDir 可选：静态资源目录（共享 SPA 的 dist；Core 本身不内置 UI）。
	PublicDir string
	// GatewayPrefix 网关路径前缀；"" 表示服务在根路径。
	GatewayPrefix string
	// PrivilegedSocket 特权 helper 的 Unix socket 路径（W3 改为 SPI transport）。
	PrivilegedSocket string
	// EmbeddedHelper 可选：嵌入模式（Android）下进程内的 helper 实现
	//（internal/helper.Server）。非 nil 时所有 privileged 调用在进程内完成，
	// 不再经过 socket；语义与独立 helper 进程一致。
	EmbeddedHelper http.Handler
	// EmbeddedKernel 标记嵌入式内核模式（Android）：TUN fd 由 VpnService 一次性
	// 提供，配置热重载（mihomo PUT /configs 会关闭并重建 TUN）不可用；
	// 配置变更改为 deferred-restart，由宿主壳重启 VPN 加载新配置。
	EmbeddedKernel bool
	// SetEmbeddedMode 在进程内切换嵌入式 Mihomo 的运行模式。Android cmfa 禁用
	// Controller 的 PATCH /configs，因此必须由宿主通过进程内 API 修改 live mode。
	SetEmbeddedMode func(string) error
	// ListenAddr 实际监听地址，仅用于旧鉴权/CSRF 判定逻辑。
	ListenAddr string
	// AuthUser / AuthPassword 远程访问口令；本地壳启动时可留空并置 LocalTrusted。
	AuthUser     string
	AuthPassword string
	AuthSecure   bool
	// LocalTrusted 为 true 时视为本机受信入口（免登录），供桌面壳/本地回环使用。
	LocalTrusted bool
	// AccessiblePaths 可选：可导入配置的本地目录列表（os.PathListSeparator 分隔）。
	AccessiblePaths string
	// ReleaseRepo 可选：应用内更新检查的仓库（W6 再接入新发布通道）。
	ReleaseRepo string
	// Capabilities 可选：平台 SPI 声明的能力矩阵（W3b）。
	// 非 nil 时 /api/runtime 的能力由它输出，不再按平台名推断。
	Capabilities map[string]bool
}

// Gateway 是旧 web 逻辑（W2b 迁入为库包）的门面，实现 http.Handler。
type Gateway struct {
	g *gateway
}

// New 按显式配置构造旧网关。
func New(opts Options) *Gateway {
	cfg := config{
		platform:                     opts.Platform,
		listenAddr:                   opts.ListenAddr,
		authUser:                     opts.AuthUser,
		authPassword:                 opts.AuthPassword,
		authSecure:                   opts.AuthSecure,
		localTrusted:                 opts.LocalTrusted,
		publicDir:                    opts.PublicDir,
		gateway:                      opts.GatewayPrefix,
		privilegedSocket:             opts.PrivilegedSocket,
		helperHandler:                opts.EmbeddedHelper,
		embeddedKernel:               opts.EmbeddedKernel,
		setEmbeddedMode:              opts.SetEmbeddedMode,
		accessiblePaths:              opts.AccessiblePaths,
		releaseRepo:                  opts.ReleaseRepo,
		capabilities:                 opts.Capabilities,
		settingsFile:                 filepath.Join(opts.ConfigDir, "settings.json"),
		selectedFile:                 filepath.Join(opts.ConfigDir, "selected.json"),
		manualSelectionsFile:         filepath.Join(opts.ConfigDir, "manual-selections.json"),
		managedConfigFile:            filepath.Join(opts.ConfigDir, "config.yaml"),
		configMetaFile:               filepath.Join(opts.ConfigDir, "config-meta.json"),
		backupDir:                    filepath.Join(opts.ConfigDir, "backups"),
		profilesFile:                 filepath.Join(opts.ConfigDir, "profiles.json"),
		profileDir:                   filepath.Join(opts.ConfigDir, "profiles"),
		authorizedFile:               filepath.Join(opts.ConfigDir, "authorized-paths.txt"),
		ruleStateFile:                filepath.Join(opts.ConfigDir, "rule-state.json"),
		mihomoLogFile:                filepath.Join(opts.StateDir, "mihomo.log"),
		coreStageDir:                 filepath.Join(opts.StateDir, "core-stage"),
		trafficTotalsFile:            filepath.Join(opts.StateDir, "traffic-totals.json"),
		trafficHistoryFile:           filepath.Join(opts.StateDir, "traffic-history.json"),
		rulesSnapshotFile:            filepath.Join(opts.StateDir, "rules-snapshot.json"),
		defaultSubscriptionCacheFile: filepath.Join(opts.StateDir, "default-subscription.cache.json"),
		releaseCacheFile:             filepath.Join(opts.StateDir, "release-cache.json"),
	}
	return &Gateway{g: newGateway(cfg)}
}

// Handler 返回旧网关的 HTTP 处理器（处理 /api/* 与静态资源）。
func (gw *Gateway) Handler() http.Handler { return gw.g }

// Start 启动后台采集/调度任务（日志采集、流量统计、策略组快照、规则状态监听）。
// ctx 取消时任务退出；调用方应随后调用 Shutdown 做最后一次落盘。
func (gw *Gateway) Start(ctx context.Context) {
	g := gw.g
	mihomoClient := &mihomo.Client{SettingsFile: g.config.settingsFile}
	go g.logs.Run(ctx, g.config.settingsFile)
	go g.trafficTotals.Run(ctx, mihomoClient)
	go g.trafficHistory.Run(ctx, mihomoClient)
	go g.runStartupTasks(ctx)
	go g.runProfileScheduler(ctx)
	g.rulesChanged()
	go g.watchRuleState(ctx)
}

// Shutdown 在退出前做最后一次状态落盘（策略组选择、流量累计与历史）。
func (gw *Gateway) Shutdown(ctx context.Context) {
	g := gw.g
	mihomoClient := &mihomo.Client{SettingsFile: g.config.settingsFile}
	persistContext, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if err := g.snapshotSelections(persistContext); err != nil {
		log.Printf("保存策略组选择失败: %v", err)
	}
	g.trafficTotals.sample(persistContext, mihomoClient)
	if err := g.trafficHistory.Save(); err != nil {
		log.Printf("保存实时流量历史失败: %v", err)
	}
}
