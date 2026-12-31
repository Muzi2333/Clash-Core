package helper

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Muzi2333/clash-core/internal/logstore"
	"github.com/Muzi2333/clash-core/internal/platform"
	"github.com/Muzi2333/clash-core/internal/privileged"
)

// Options 是 helper 服务的构造选项。
type Options struct {
	// Token 是 Bearer 访问口令；为空时回退读取环境变量 CORE_HELPER_TOKEN。
	Token string
	// Version 是写入 User-Agent 与日志的版本号。
	Version string
	// EmbeddedKernel 可选：嵌入式内核控制（Android）。非 nil 时 /core/start-managed、
	// /core/stop-managed、/core/restart-managed 不再 exec 外部内核二进制（Android
	// 禁止执行应用数据目录文件），改为调用该进程内实现。
	EmbeddedKernel KernelControl
}

// KernelControl 是嵌入式内核（库形态 Mihomo）的启停接口，由宿主平台实现。
type KernelControl interface {
	// Start 以当前托管配置（managedConfig）启动进程内内核。
	Start(ctx context.Context, configPath string) error
	// Stop 停止进程内内核并释放 TUN/listener。
	Stop(ctx context.Context) error
	// Running 报告进程内内核是否在运行。
	Running() bool
	// Validate 用进程内 Mihomo 库校验配置文件（替代外部内核 `mihomo -t`，
	// Android 禁止执行应用数据目录二进制）。
	Validate(ctx context.Context, configPath string) error
}

// transaction 是一次配置/内核变更的待提交事务。
type transaction struct {
	UserSettings         map[string]any
	PreviousUserSettings []byte
	UserSettingsApplied  bool
	Offline              bool
	SaveOnlyReason       string
	Target               string
	Backup               string
	Candidate            string
	CreatedAt            time.Time
	Activation           string
	Restart              bool
	Validated            bool
	ValidationRequired   bool
	Mode                 os.FileMode
	UID                  int
	GID                  int
}

// Server 是 helper 角色的 HTTP 处理器与状态容器。
type Server struct {
	adapter            platform.Adapter
	process            platform.ProcessManager
	tun                platform.TunAdapter
	proxy              platform.ProxyAdapter
	kernel             KernelControl
	config             helperConfig
	version            string
	token              string
	coreLogs           *coreLogWriter
	mu                 sync.Mutex
	bootstrapMu        sync.RWMutex
	coreDownloadMu     sync.Mutex
	transactions       map[string]*transaction
	coreTx             map[string]*transaction
	managed            *os.Process
	bootstrap          map[string]any
	coreDownloadCancel func()
	// 阶段二：临时端口覆盖（不写回 managedConfig）、决策记忆、reconcile 定时器
	tempPorts       map[string]int
	tempPortsMu     sync.RWMutex
	reconcileStop   chan struct{}
	reconcileMu     sync.Mutex
	lastReconcile   map[string]any
	lastReconcileMu sync.RWMutex
}

// New 创建 helper 服务并初始化日志存储与数据目录。
func New(adapter platform.Adapter, opts Options) (*Server, error) {
	if adapter == nil {
		return nil, errors.New("helper: 缺少平台适配器")
	}
	token := strings.TrimSpace(opts.Token)
	if token == "" {
		token = strings.TrimSpace(os.Getenv(TokenEnv))
	}
	cfg := loadConfig(adapter)
	for _, dir := range []string{cfg.configDir, cfg.stateDir, cfg.managedCoreDir, cfg.managedConfigDir, cfg.stageDir, cfg.backupDir} {
		if err := os.MkdirAll(dir, 0o750); err != nil {
			return nil, err
		}
	}
	bootstrap := map[string]any{"state": "idle", "progress": 0, "delivery": "bundled"}
	if fileExists(filepath.Join(cfg.appDir, "core", "online-core.json")) && !fileExists(cfg.managedCore) {
		bootstrap = map[string]any{"state": "download-required", "mode": "managed", "message": "all 通用包未内置 Mihomo Core，请下载后启用", "progress": 0, "delivery": "online"}
	}
	h := &Server{
		adapter:      adapter,
		process:      adapter.Process(),
		tun:          adapter.Tun(),
		proxy:        adapter.Proxy(),
		kernel:       opts.EmbeddedKernel,
		config:       cfg,
		version:      strings.TrimSpace(opts.Version),
		token:        token,
		coreLogs:     &coreLogWriter{store: logstore.New(cfg.managedLog, logstore.Defaults().Core, 0o640)},
		transactions: map[string]*transaction{},
		coreTx:       map[string]*transaction{},
		bootstrap:    bootstrap,
	}
	// 阶段二：启动轻量 reconcile（5s），在请求之外自动收敛托管内核状态。
	h.startReconcile(5 * time.Second)
	return h, nil
}

// isWindows 报告当前平台是否为 Windows（通过 SPI 的平台标识，不使用运行时 GOOS 常量）。
func (h *Server) isWindows() bool { return h.adapter.ID() == platform.Windows }

// proxySupported 报告当前平台是否支持系统代理管理。
func (h *Server) proxySupported() bool { return h.proxy != nil && h.proxy.Supported() }

// fnosOnly 判断路径是否属于 P3 fnOS 阶段实现的专属端点。
// 这些端点在 P1/P2/P4 统一返回 409（与旧 standalone 行为一致）。
func fnosOnly(path string) bool {
	switch {
	case strings.HasPrefix(path, "/app/icon/"):
		return true
	case strings.HasPrefix(path, "/app/update/"):
		return true
	case path == "/system/installed-apps":
		return true
	case strings.HasPrefix(path, "/network/bypass"):
		return true
	}
	return false
}

// ServeHTTP 实现 helper 的白名单路由与鉴权。
func (h *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !privileged.CheckAuth(r.Header.Get("Authorization"), h.token) {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": privileged.ErrUnauthorized.Error()})
		return
	}
	path := r.URL.Path
	if fnosOnly(path) {
		writeJSON(w, 409, map[string]string{"error": "此功能仅适用于 fnOS 原生应用"})
		return
	}
	if strings.HasPrefix(path, "/system/proxy-environment") && !h.proxySupported() {
		writeJSON(w, 409, map[string]string{"error": "当前平台不支持系统代理管理"})
		return
	}
	if r.Method == http.MethodGet {
		var result any
		var err error
		switch path {
		case "/logs/core":
			h.readCoreLogs(w, r)
			return
		case "/logs/status":
			result, err = h.coreLogStatus()
		case "/status":
			result, err = h.systemStatus(r.Context())
		case "/preflight":
			result, err = h.preflight(r.Context())
		case "/preflight/preferences":
			result = h.preflightPreferencesView()
		case "/reconcile":
			result = h.lastReconcileInfo()
		case "/bootstrap/status":
			result = h.bootstrapSnapshot()
		case "/config/proxy-group-order":
			result, err = h.proxyGroupOrder()
		case "/config/active-raw":
			result, err = h.activeRaw()
		case "/network/tun/interface":
			result = h.tunInterface(r.URL.Query().Get("device"))
		case "/network/tun/diagnostics":
			result = h.tunDiagnostics()
		case "/network/status":
			result, err = h.readNetworkStatus(r.Context(), r.URL.Query().Get("summary") != "true")
		case "/geo/status":
			result, err = h.geoStatus()
		case "/system/proxy-environment":
			result, err = h.proxyEnvironment()
		default:
			writeJSON(w, 404, map[string]string{"error": "Not found"})
			return
		}
		h.writeResult(w, result, err)
		return
	}
	if r.Method != http.MethodPost {
		writeJSON(w, 404, map[string]string{"error": "Not found"})
		return
	}
	var body map[string]any
	if !decodeBody(w, r, &body) {
		return
	}
	var result any
	var err error
	switch path {
	case "/logs/reload":
		result, err = h.coreLogStatus()
	case "/logs/clear":
		err = h.coreLogs.store.Clear()
		if err == nil {
			result, err = h.coreLogStatus()
		}
	case "/bootstrap/retry":
		result, err = h.ensureBootstrap(r.Context(), true, "")
	case "/preflight/apply":
		result, err = h.applyPreflightStrategy(r.Context(), body)
	case "/preflight/preferences":
		result, err = h.savePreflightPreferencesFromBody(body)
	case "/bootstrap/cancel":
		result, err = h.cancelCoreDownload()
	case "/config/mode":
		result, err = h.prepareRuntimeMode(r.Context(), stringField(body, "mode"))
	case "/network/tun/repair":
		result = h.repairTun(r.Context())
	case "/independent/read":
		result, err = h.readIndependentListeners(body)
	case "/independent/save":
		result, err = h.saveInactiveIndependentListeners(body)
	case "/independent/delete":
		result, err = h.deleteIndependentListeners(body)
	case "/config/compose":
		result, err = h.composeUserSettings(body)
	case "/config/rule-asset":
		result, err = h.saveRuleAsset(body)
	case "/config/sync":
		result, err = h.prepareStartupConfig(r.Context(), stringField(body, "content"), !boolField(body, "skipValidation"))
	case "/config/activate":
		result, err = h.activateConfig(r.Context(), stringField(body, "txId"))
	case "/config/validate":
		result, err = h.validateConfigTransaction(r.Context(), stringField(body, "txId"))
	case "/config/rollback":
		result, err = h.rollbackConfig(r.Context(), stringField(body, "txId"))
	case "/config/commit":
		result, err = h.commitConfig(stringField(body, "txId"))
	case "/config/inspect-path":
		result, err = h.inspectPath(stringField(body, "path"))
	case "/config/read-path":
		result, err = h.readPath(stringField(body, "path"))
	case "/network/update":
		result, err = h.updateNetwork(r.Context(), body)
	case "/geo/settings":
		result, err = h.prepareGeoSettings(r.Context(), body)
	case "/geo/download":
		result, err = h.downloadMissingGeoAsset(r.Context(), stringField(body, "key"))
	case "/network/tun":
		enabled, ok := body["enabled"].(bool)
		if !ok {
			err = fail(400, "enabled 必须是布尔值")
		} else {
			result, err = h.prepareTunToggle(r.Context(), enabled)
		}
	case "/system/proxy-environment/update":
		result, err = h.updateProxyEnvironment(body)
	case "/system/proxy-environment/sync":
		result, err = h.syncProxyEnvironment()
	case "/shutdown/cleanup":
		// 关机/退出/安装器安装前的快速网络回收：只关闭当前系统代理与托管内核（含 TUN），
		// 不修改持久化设置，下次启动仍会按用户原有意图恢复。
		result = h.shutdownCleanup()
	case "/core/select-mode":
		result, err = h.selectMode(r.Context(), stringField(body, "mode"))
	case "/core/start-managed":
		result, err = h.startCore(r.Context())
	case "/core/stop-managed":
		result, err = h.stopCore(r.Context())
	case "/core/restart-managed":
		result, err = h.restartManaged(r.Context())
	case "/core/install":
		result, err = h.installCore(r.Context(), stringField(body, "stagePath"), stringField(body, "expectedVersion"), boolField(body, "restart"))
	case "/core/rollback":
		result, err = h.rollbackCore(r.Context(), stringField(body, "txId"), boolField(body, "restart"))
	case "/core/commit":
		result, err = h.commitCore(stringField(body, "txId"))
	default:
		writeJSON(w, 404, map[string]string{"error": "Not found"})
		return
	}
	h.writeResult(w, result, err)
}

func (h *Server) writeResult(w http.ResponseWriter, result any, err error) {
	if err != nil {
		status := 500
		var api *apiError
		if errors.As(err, &api) {
			status = api.status
		}
		writeJSON(w, status, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, 200, result)
}

func (h *Server) bootstrapSnapshot() map[string]any {
	h.bootstrapMu.RLock()
	defer h.bootstrapMu.RUnlock()
	copy := map[string]any{}
	for key, value := range h.bootstrap {
		copy[key] = value
	}
	return copy
}

func (h *Server) setBootstrap(value map[string]any) map[string]any {
	h.bootstrapMu.Lock()
	h.bootstrap = value
	h.bootstrapMu.Unlock()
	return h.bootstrapSnapshot()
}

type apiError struct {
	status  int
	message string
}

func (e *apiError) Error() string           { return e.message }
func fail(status int, message string) error { return &apiError{status: status, message: message} }

func writeJSON(w http.ResponseWriter, status int, payload any) {
	body, _ := json.Marshal(payload)
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = w.Write(body)
}

func removeSocket(path string) error {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSocket == 0 {
		return fmt.Errorf("拒绝覆盖非 Socket 文件: %s", path)
	}
	return os.Remove(path)
}

func randomID() string {
	body := make([]byte, 12)
	_, _ = rand.Read(body)
	return hex.EncodeToString(body)
}

func atomicWrite(path string, body []byte, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return err
	}
	temp := fmt.Sprintf("%s.%d.tmp", path, os.Getpid())
	if err := os.WriteFile(temp, body, mode); err != nil {
		return err
	}
	if err := os.Rename(temp, path); err != nil {
		_ = os.Remove(temp)
		return err
	}
	return nil
}

func copyFile(src, dst string, mode os.FileMode) error {
	body, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	return atomicWrite(dst, body, mode)
}

func safeStamp() string { return time.Now().UTC().Format("2006-01-02T15-04-05.000Z") }

func fileExists(path string) bool { _, err := os.Stat(path); return err == nil }

func nullable(value string) any {
	if value == "" {
		return nil
	}
	return value
}

func nullableInt(value int) any {
	if value == 0 {
		return nil
	}
	return value
}

// Close 停止后台 reconcile 定时器（进程退出或测试清理时调用）。
func (h *Server) Close() {
	h.stopReconcile()
}
