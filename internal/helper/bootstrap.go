package helper

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Muzi2333/clash-core/internal/configyaml"
	"github.com/Muzi2333/clash-core/internal/platform"
)

// installBundled 校验并安装随包内置的 Mihomo Core（appDir/core/bundled-core.json
// 描述的 Windows .zip 或 Linux .gz 资产），随后执行 -v 版本校验。
func (h *Server) installBundled() error {
	metaPath := filepath.Join(h.config.appDir, "core", "bundled-core.json")
	var meta struct {
		Tag    string `json:"tag"`
		Size   int64  `json:"size"`
		SHA256 string `json:"sha256"`
	}
	body, err := os.ReadFile(metaPath)
	if err != nil {
		return err
	}
	if err = json.Unmarshal(body, &meta); err != nil {
		return err
	}
	entries, err := os.ReadDir(filepath.Dir(metaPath))
	if err != nil {
		return err
	}
	assetPrefix, assetSuffix := "mihomo-linux-", ".gz"
	if h.isWindows() {
		assetPrefix, assetSuffix = "mihomo-windows-", ".zip"
	}
	asset := ""
	for _, entry := range entries {
		if !entry.IsDir() && strings.HasPrefix(entry.Name(), assetPrefix) && strings.HasSuffix(entry.Name(), assetSuffix) {
			if asset != "" {
				return errors.New("内置 Core 资产不唯一")
			}
			asset = filepath.Join(filepath.Dir(metaPath), entry.Name())
		}
	}
	if asset == "" || !regexp.MustCompile(`^v\d+\.\d+\.\d+$`).MatchString(meta.Tag) || !regexp.MustCompile(`^[a-f0-9]{64}$`).MatchString(strings.ToLower(meta.SHA256)) {
		return errors.New("内置 Core 清单无效")
	}
	compressed, err := os.ReadFile(asset)
	if err != nil {
		return err
	}
	if len(compressed) == 0 || len(compressed) > 80<<20 || (meta.Size > 0 && int64(len(compressed)) != meta.Size) {
		return errors.New("内置 Core 大小校验失败")
	}
	if !verifySHA256(compressed, strings.ToLower(meta.SHA256)) {
		return errors.New("内置 Core SHA-256 校验失败")
	}
	binary, err := h.extractCoreArchive(compressed)
	if err != nil {
		return err
	}
	if len(binary) == 0 {
		return errors.New("内置 Core 为空")
	}
	candidate := h.config.managedCore + ".bundled.new"
	if err = atomicWrite(candidate, binary, 0o755); err != nil {
		return err
	}
	defer os.Remove(candidate)
	out, err := exec.Command(candidate, "-v").CombinedOutput()
	if err != nil || !strings.Contains(string(out), strings.TrimPrefix(meta.Tag, "v")) {
		return fmt.Errorf("内置 Core 版本校验失败: %s", strings.TrimSpace(string(out)))
	}
	return os.Rename(candidate, h.config.managedCore)
}

func (h *Server) ensureBootstrap(ctx context.Context, force bool, requested string) (result map[string]any, err error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.ensureBootstrapLocked(ctx, force, requested)
}

// ensureBootstrapLocked 执行内核引导状态机（检测 → 选择模式 → 安装内置/在线下载 → 启动）。
// 调用方须持有 h.mu。
func (h *Server) ensureBootstrapLocked(ctx context.Context, force bool, requested string) (result map[string]any, err error) {
	defer func() {
		if err != nil {
			if errors.Is(err, context.Canceled) && h.bootstrapSnapshot()["state"] == "canceling" {
				result = h.setBootstrap(map[string]any{"state": "download-required", "mode": "managed", "message": "Core 下载已停止，可重新下载", "progress": 0, "delivery": "online"})
				err = nil
				return
			}
			failure := map[string]any{"state": "error", "mode": h.readMode(), "message": "Mihomo Core 启用失败", "error": err.Error(), "progress": 0}
			if delivery := h.bootstrapSnapshot()["delivery"]; delivery != nil {
				failure["delivery"] = delivery
			}
			h.setBootstrap(failure)
		}
	}()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if force && requested != "external" && (requested == "managed" || h.readMode() == "managed") {
		if err := h.saveRunIntent(true); err != nil {
			return nil, err
		}
	}
	if !force && h.readMode() == "managed" {
		run, err := h.loadRunIntent()
		if err != nil {
			return nil, err
		}
		if !run {
			return h.stoppedBootstrap(), nil
		}
	}
	h.setBootstrap(map[string]any{"state": "checking", "message": "正在检测 Mihomo Core", "progress": 10, "delivery": "bundled"})
	external := (*processInfo)(nil)
	managed := (*processInfo)(nil)
	for _, proc := range h.processes() {
		if proc.Managed {
			copy := proc
			managed = &copy
		} else if external == nil {
			copy := proc
			external = &copy
		}
	}
	if external == nil {
		external = h.externalInstallation()
	}
	if h.isStandalone() && requested == "external" {
		return nil, fail(409, "独立部署仅管理托管 Core，外部 Controller 可在连接设置中配置")
	}
	mode := requested
	if mode == "" {
		mode = h.readMode()
	}
	if mode == "external" {
		if external == nil {
			return nil, fail(404, "未检测到可用的外部 Mihomo Core")
		}
		if err = h.writeMode("external"); err != nil {
			return nil, err
		}
		h.stopManagedLocked()
		state, message := "ready", "已检测到外部 Mihomo 进程，连接状态以 Controller 检测结果为准"
		if external.PID == 0 {
			state, message = "external-stopped", "已选择外部 Core，请先通过原有服务启动 Mihomo"
		}
		return h.setBootstrap(map[string]any{"state": state, "mode": "external", "message": message, "progress": 100, "pid": nullableInt(external.PID), "binaryPath": external.Exe, "configPath": nullable(external.ConfigPath), "delivery": "external"}), nil
	}
	if err = h.writeMode("managed"); err != nil {
		return nil, err
	}
	delivery := "bundled"
	if managed == nil {
		if _, err := os.Stat(h.config.managedCore); err != nil {
			onlineOnly := fileExists(filepath.Join(h.config.appDir, "core", "online-core.json"))
			if onlineOnly && !force {
				return h.setBootstrap(map[string]any{"state": "download-required", "mode": "managed", "message": "all 通用包未内置 Mihomo Core，请下载后启用", "progress": 0, "delivery": "online"}), nil
			}
			if onlineOnly {
				delivery = "online"
				h.setBootstrap(map[string]any{"state": "checking", "mode": "managed", "message": "正在获取官方 Mihomo Core 版本", "progress": 0, "delivery": delivery})
				if _, err = h.downloadLatestCore(ctx); err != nil {
					return nil, err
				}
			} else {
				h.setBootstrap(map[string]any{"state": "installing", "mode": "managed", "message": "正在安装内置 Mihomo Core", "progress": 45, "delivery": delivery})
				if err = h.installBundled(); err != nil {
					delivery = "online"
					h.setBootstrap(map[string]any{"state": "checking", "mode": "managed", "message": "正在获取官方 Mihomo Core 版本", "progress": 0, "delivery": delivery})
					if _, err = h.downloadLatestCore(ctx); err != nil {
						return nil, err
					}
				}
			}
		}
		h.setBootstrap(map[string]any{"state": "starting", "mode": "managed", "message": "正在启动 Mihomo Core", "progress": 0, "delivery": delivery})
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		proc, err := h.startManaged()
		if err != nil {
			return nil, err
		}
		managed = proc
	}
	return h.setBootstrap(map[string]any{"state": "ready", "mode": "managed", "message": "Manager 托管 Mihomo Core 已运行", "progress": 100, "pid": managed.PID, "binaryPath": h.config.managedCore, "configPath": h.config.managedConfig, "delivery": delivery}), nil
}

func (h *Server) selectMode(ctx context.Context, mode string) (map[string]any, error) {
	if mode != "external" && mode != "managed" {
		return nil, fail(400, "Core 模式只能选择 external 或 managed")
	}
	return h.ensureBootstrap(ctx, true, mode)
}

// isStandalone 报告当前是否为独立部署形态（Windows 桌面 / Linux / Docker），
// 等价于旧 runtimeenv.Standalone()：非 fnOS 原生部署。
func (h *Server) isStandalone() bool {
	switch h.adapter.ID() {
	case platform.FnOS, platform.Android, platform.IOS:
		return false
	}
	return true
}

// isFnOS 报告当前是否为 fnOS 原生应用部署。
func (h *Server) isFnOS() bool { return h.adapter.ID() == platform.FnOS }

// ---- 运行意图与启动恢复（旧 startup.go） ----

// saveRunIntent 记录用户的启停意图：持久化的停止意图用于服务端部署重启后保持停止。
func (h *Server) saveRunIntent(run bool) error {
	body, err := json.Marshal(map[string]bool{"running": run})
	if err != nil {
		return err
	}
	return atomicWrite(h.config.runStateFile, body, 0o600)
}

func (h *Server) loadRunIntent() (bool, error) {
	body, err := os.ReadFile(h.config.runStateFile)
	if errors.Is(err, os.ErrNotExist) {
		return true, nil // Legacy installs auto-start.
	}
	if err != nil {
		return false, err
	}
	var state struct {
		Running *bool `json:"running"`
	}
	if err := json.Unmarshal(body, &state); err != nil {
		return false, err
	}
	if state.Running == nil {
		return false, fmt.Errorf("内核运行状态缺少 running 字段")
	}
	return *state.Running, nil
}

// resetRunIntentOnLaunch 在 Windows 桌面应用上每次启动都恢复自动启动托管 Core；
// 手动停止只影响当前会话。服务端部署保留持久化停止意图。
func (h *Server) resetRunIntentOnLaunch() {
	if !h.isWindows() {
		return
	}
	if err := h.saveRunIntent(true); err != nil {
		log.Printf("Reset Windows Core run intent failed: %v", err)
	}
}

func (h *Server) stoppedBootstrap() map[string]any {
	return h.setBootstrap(map[string]any{"state": "stopped", "mode": "managed", "message": "托管 Core 已停止，可点击启动内核或重新检测恢复", "progress": 0})
}

// restoreStartup 在启动后退避重试引导；每次重试都重新读取运行意图，
// 手动停止优先；ctx 取消可防止退出流程再次启动 Core。
func (h *Server) restoreStartup(ctx context.Context, delays []time.Duration) error {
	for attempt := 0; ; attempt++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		_, err := h.bootstrapAfterPackageUpgrade(ctx)
		if err == nil {
			return nil
		}
		if h.readMode() != "managed" || attempt >= len(delays) {
			return err
		}
		log.Printf("Mihomo startup attempt %d failed; retrying in %s: %v", attempt+1, delays[attempt], err)
		timer := time.NewTimer(delays[attempt])
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}

// ---- 随包升级后的内核对账（旧 bundled_upgrade.go） ----

func (h *Server) upgradeBundledLocked(ctx context.Context) (string, error) {
	marker := h.config.upgradeMarker
	if !fileExists(marker) {
		return "", nil
	}
	finish := func() (string, error) { return "", os.Remove(marker) }
	if h.readMode() == "external" || !fileExists(h.config.managedCore) {
		return finish()
	}
	metaPath := filepath.Join(h.config.appDir, "core", "bundled-core.json")
	if !fileExists(metaPath) {
		return finish() // Universal packages have no bundled Core.
	}
	body, err := os.ReadFile(metaPath)
	if err != nil {
		return "", err
	}
	var meta struct {
		Tag string `json:"tag"`
	}
	if err = json.Unmarshal(body, &meta); err != nil {
		return "", err
	}
	current := readVersion(h.config.managedCore)
	newer, err := bundledVersionNewer(meta.Tag, current)
	if err != nil {
		return "", err
	}
	if !newer {
		return finish()
	}
	backup := filepath.Join(h.config.backupDir, "core", "mihomo-package-"+strings.TrimPrefix(current, "v")+"-"+safeStamp())
	if err = copyFile(h.config.managedCore, backup, 0o755); err != nil {
		return "", err
	}
	// fnOS stops the application during upgrade. Also reconcile any surviving
	// managed process before replacing the executable; external processes remain untouched.
	h.stopManagedLocked()
	if err = h.installBundled(); err != nil {
		return "", err
	}
	if fileExists(h.config.managedConfig) {
		checkCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		output, checkErr := exec.CommandContext(checkCtx, h.config.managedCore, "-t", "-d", h.config.managedConfigDir, "-f", h.config.managedConfig).CombinedOutput()
		if checkErr != nil {
			if restoreErr := copyFile(backup, h.config.managedCore, 0o755); restoreErr != nil {
				return "", fmt.Errorf("内置内核配置校验失败且恢复失败: %v: %w", checkErr, restoreErr)
			}
			return "", fmt.Errorf("内置内核配置校验失败，已恢复旧内核: %s: %w", strings.TrimSpace(string(output)), checkErr)
		}
	}
	log.Printf("Package bundled Core upgraded from %s to %s; backup: %s", current, meta.Tag, backup)
	return backup, nil
}

func bundledVersionNewer(bundled, current string) (bool, error) {
	pattern := regexp.MustCompile(`^v?(\d+)\.(\d+)\.(\d+)$`)
	a, b := pattern.FindStringSubmatch(bundled), pattern.FindStringSubmatch(current)
	if a == nil || b == nil {
		return false, fmt.Errorf("无法比较内核版本，保留已安装内核: bundled=%q current=%q", bundled, current)
	}
	for i := 1; i <= 3; i++ {
		av, ae := strconv.ParseUint(a[i], 10, 64)
		bv, be := strconv.ParseUint(b[i], 10, 64)
		if ae != nil || be != nil {
			return false, fmt.Errorf("内核版本无效")
		}
		if av != bv {
			return av > bv, nil
		}
	}
	return false, nil
}

func (h *Server) bootstrapAfterPackageUpgrade(ctx context.Context) (map[string]any, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if h.readMode() == "managed" {
		run, err := h.loadRunIntent()
		if err != nil {
			h.setBootstrap(map[string]any{"state": "error", "mode": "managed", "message": "无法读取内核运行状态", "error": err.Error(), "progress": 0})
			return nil, err
		}
		if !run {
			return h.stoppedBootstrap(), nil
		}
	}
	backup, upgradeErr := h.upgradeBundledLocked(ctx)
	if upgradeErr != nil {
		log.Printf("Package bundled Core upgrade skipped/failed: %v", upgradeErr)
	}
	result, err := h.ensureBootstrapLocked(ctx, false, "")
	if backup == "" {
		return result, err
	}
	if err != nil {
		h.stopManagedLocked()
		if restoreErr := copyFile(backup, h.config.managedCore, 0o755); restoreErr != nil {
			return nil, fmt.Errorf("新版内核启动失败: %v；恢复旧内核失败: %w", err, restoreErr)
		}
		log.Printf("Package bundled Core startup failed; restored previous Core: %v", err)
		return h.ensureBootstrapLocked(ctx, false, "")
	}
	if removeErr := os.Remove(h.config.upgradeMarker); removeErr != nil {
		log.Printf("Failed to clear bundled Core upgrade marker: %v", removeErr)
	}
	return result, nil
}

// applyStandaloneStartupPorts 在独立部署上应用 APP_CONTROLLER_PORT / APP_MIXED_PORT
// 启动端口覆盖，并持久化到用户设置以在后续订阅应用时保留。
func (h *Server) applyStandaloneStartupPorts() error {
	if !h.isStandalone() {
		return nil
	}
	patch := map[string]any{}
	for _, item := range []struct{ env, key string }{
		{"APP_CONTROLLER_PORT", "external-controller"},
		{"APP_MIXED_PORT", "mixed-port"},
	} {
		value := strings.TrimSpace(os.Getenv(item.env))
		if value == "" {
			continue
		}
		port, err := strconv.Atoi(value)
		if err != nil || port < 1 || port > 65535 {
			return fmt.Errorf("%s 必须为 1–65535 的整数", item.env)
		}
		patch[item.key] = port
	}
	if len(patch) == 0 {
		// Web synchronizes Controller credentials shortly after Helper becomes
		// reachable. Prepare the secret before asynchronous Core installation,
		// including fresh deployments without explicit port overrides.
		return h.ensureManagedConfig()
	}
	settings, previous, err := h.readUserSettings()
	if err != nil {
		return err
	}
	if err = h.ensureManagedConfig(); err != nil {
		return err
	}
	raw, err := os.ReadFile(h.config.managedConfig)
	if err != nil {
		return err
	}
	if port, ok := patch["external-controller"].(int); ok {
		current, _, _ := parseController(string(raw))
		host, _, splitErr := net.SplitHostPort(current)
		if splitErr != nil {
			return splitErr
		}
		patch["external-controller"] = net.JoinHostPort(host, strconv.Itoa(port))
	}
	content, err := configyaml.MergeOverrides(raw, patch)
	if err != nil {
		return fmt.Errorf("应用启动端口失败: %w", err)
	}
	mergeUserSettings(settings, patch)
	body, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return err
	}
	if err = atomicWrite(h.userSettingsPath(), body, 0o600); err != nil {
		return err
	}
	if err = atomicWrite(h.config.managedConfig, content, 0o640); err != nil {
		var restoreErr error
		if previous == nil {
			restoreErr = os.Remove(h.userSettingsPath())
		} else {
			restoreErr = atomicWrite(h.userSettingsPath(), previous, 0o600)
		}
		return errors.Join(err, restoreErr)
	}
	return nil
}
