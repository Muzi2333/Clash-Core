package helper

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/Muzi2333/clash-core/internal/configyaml"
	"github.com/Muzi2333/clash-core/internal/platform"
)

// ---------------------------------------------------------------------------
// 阶段二：强制顶替 / 临时端口 / 决策记忆 / 持续 reconcile
// 规划见 docs/07-阶段二启动预检与端口治理规划.md
// ---------------------------------------------------------------------------

// ---------- 决策记忆 ----------

type preflightPreferences struct {
	RememberedStrategy string         `json:"rememberedStrategy,omitempty"`
	PortMap            map[string]int `json:"portMap,omitempty"`
	LastEnvironment    string         `json:"lastEnvironmentHash,omitempty"`
	UpdatedAt          int64          `json:"updatedAt,omitempty"`
}

func (h *Server) loadPreflightPreferences() preflightPreferences {
	prefs := preflightPreferences{}
	body, err := os.ReadFile(h.config.preflightPrefsFile)
	if err != nil {
		return prefs
	}
	_ = json.Unmarshal(body, &prefs)
	return prefs
}

func (h *Server) savePreflightPreferences(prefs preflightPreferences) error {
	prefs.UpdatedAt = time.Now().UnixMilli()
	body, err := json.MarshalIndent(prefs, "", "  ")
	if err != nil {
		return err
	}
	return atomicWrite(h.config.preflightPrefsFile, body, 0o600)
}

// preflightEnvironmentHash 汇总影响决策的环境事实（冲突端口 + 占用者身份），
// 用于判断「环境是否变化」从而决定是否重新提示用户。
func preflightEnvironmentHash(report *preflightReport) string {
	parts := []string{report.Recommended}
	for _, conflict := range report.Conflicts {
		occupant := ""
		if conflict.Occupant != nil {
			occupant = fmt.Sprintf("%s:%d:%s", conflict.Occupant.Kind, conflict.Occupant.PID, conflict.Occupant.Name)
		}
		parts = append(parts, fmt.Sprintf("%s/%d/%s", conflict.Network, conflict.Port, occupant))
	}
	sum := sha256.Sum256([]byte(strings.Join(parts, "|")))
	return hex.EncodeToString(sum[:8])
}

// ---------- 强制顶替（replace） ----------

type replaceResult struct {
	Replaced []replacedProcess `json:"replaced"`
	Ports    []int             `json:"ports,omitempty"`
	Message  string            `json:"message"`
}

type replacedProcess struct {
	PID  int    `json:"pid"`
	Exe  string `json:"exe"`
	Name string `json:"name,omitempty"`
	Kind string `json:"kind"`
}

// validateReplaceTargets 复核预检结果中可被强制顶替的进程集合：
// 只允许 previous-client / third-party 且 terminatable；system-service、unrelated、
// unknown 一律拒绝。返回去重后的进程列表与占用的端口。
func validateReplaceTargets(report *preflightReport) ([]replacedProcess, []int, error) {
	if report == nil || len(report.Conflicts) == 0 {
		return nil, nil, fail(409, "当前没有可强制顶替的端口冲突")
	}
	seen := map[int]bool{}
	var targets []replacedProcess
	var ports []int
	portSeen := map[int]bool{}
	for _, conflict := range report.Conflicts {
		occupant := conflict.Occupant
		if occupant == nil || occupant.PID <= 0 {
			return nil, nil, fail(409, "无法识别占用进程，不能强制顶替")
		}
		switch occupant.Kind {
		case "previous-client", "third-party":
		default:
			return nil, nil, fail(409, fmt.Sprintf("占用进程 %s 类型为 %s，禁止强制顶替", occupant.Name, occupant.Kind))
		}
		if !occupant.Terminatable {
			return nil, nil, fail(409, fmt.Sprintf("占用进程 %s 不可强制终止（%s）", occupant.Name, occupant.Kind))
		}
		if !portSeen[conflict.Port] {
			portSeen[conflict.Port] = true
			ports = append(ports, conflict.Port)
		}
		if !seen[occupant.PID] {
			seen[occupant.PID] = true
			targets = append(targets, replacedProcess{PID: occupant.PID, Exe: occupant.Exe, Name: occupant.Name, Kind: occupant.Kind})
		}
	}
	if len(targets) == 0 {
		return nil, nil, fail(409, "没有可强制顶替的占用进程")
	}
	return targets, ports, nil
}

func (h *Server) replaceConflictingProcesses(ctx context.Context, confirm bool) (map[string]any, error) {
	if !confirm {
		return nil, fail(400, "强制顶替需要二次确认（confirm=true），且不可自动执行")
	}
	report, err := h.preflight(ctx)
	if err != nil {
		return nil, err
	}
	targets, ports, err := validateReplaceTargets(report)
	if err != nil {
		return nil, err
	}
	// 审计记录：无论成功失败都写入，便于回溯。
	auditEntry := h.newReplaceAudit(targets, ports)
	result := replaceResult{Ports: ports}
	for _, target := range targets {
		step := map[string]any{"pid": target.PID, "exe": target.Exe, "kind": target.Kind}
		// 先优雅退出，最多等待 5 秒；仍存活才强杀。
		_ = h.signalProcess(target.PID, platform.SignalTerm)
		exited := h.waitProcessExit(target.PID, 5*time.Second)
		step["gracefulExit"] = exited
		if !exited {
			_ = h.signalProcess(target.PID, platform.SignalKill)
			exited = h.waitProcessExit(target.PID, 3*time.Second)
			step["forcedKill"] = true
			step["exited"] = exited
		} else {
			step["exited"] = true
		}
		auditEntry["steps"] = append(auditEntry["steps"].([]any), step)
		if !exited {
			auditEntry["result"] = "failed"
			h.writeReplaceAudit(auditEntry)
			return nil, fail(409, fmt.Sprintf("进程 %s (PID %d) 未能终止，请手动退出后重试", target.Name, target.PID))
		}
		result.Replaced = append(result.Replaced, target)
	}
	// 确认端口已释放；否则不启动托管内核，避免半残状态。
	var stillBusy []int
	for _, port := range ports {
		if h.portStillBound(port) {
			stillBusy = append(stillBusy, port)
		}
	}
	if len(stillBusy) > 0 {
		auditEntry["result"] = "ports-busy"
		auditEntry["stillBusy"] = stillBusy
		h.writeReplaceAudit(auditEntry)
		return nil, fail(409, fmt.Sprintf("已终止占用进程，但端口 %v 仍被占用（可能被其它程序接管），未启动托管内核", stillBusy))
	}
	auditEntry["result"] = "success"
	h.writeReplaceAudit(auditEntry)

	// 记忆用户选择：强制顶替成功后记录本次策略与环境指纹，环境变化时才重新提示。
	prefs := h.loadPreflightPreferences()
	prefs.RememberedStrategy = "replace"
	prefs.LastEnvironment = preflightEnvironmentHash(report)
	_ = h.savePreflightPreferences(prefs)
	bootstrap, err := h.ensureBootstrap(ctx, true, "managed")
	if err != nil {
		return nil, err
	}
	result.Message = fmt.Sprintf("已强制顶替 %d 个占用进程并启动托管内核", len(result.Replaced))
	return map[string]any{"replace": result, "bootstrap": bootstrap}, nil
}

func (h *Server) waitProcessExit(pid int, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for {
		if !h.processRunning(pid) {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func (h *Server) portStillBound(port int) bool {
	for _, network := range []string{"tcp", "udp"} {
		for _, host := range []string{"127.0.0.1", "0.0.0.0"} {
			address := fmt.Sprintf("%s:%d", host, port)
			if network == "tcp" {
				ln, err := net.Listen("tcp", address)
				if err == nil {
					_ = ln.Close()
					continue
				}
				if isAddrInUse(err) {
					return true
				}
			} else {
				conn, err := net.ListenPacket("udp", address)
				if err == nil {
					_ = conn.Close()
					continue
				}
				if isAddrInUse(err) {
					return true
				}
			}
		}
	}
	return false
}

func (h *Server) newReplaceAudit(targets []replacedProcess, ports []int) map[string]any {
	return map[string]any{
		"time":     time.Now().Format(time.RFC3339),
		"targets":  targets,
		"ports":    ports,
		"steps":    []any{},
		"result":   "running",
		"platform": string(h.adapter.ID()),
	}
}

func (h *Server) writeReplaceAudit(entry map[string]any) {
	dir := h.config.auditDir
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return
	}
	body, err := json.MarshalIndent(entry, "", "  ")
	if err != nil {
		return
	}
	name := filepath.Join(dir, fmt.Sprintf("replace-%d.json", time.Now().UnixNano()))
	_ = atomicWrite(name, body, 0o600)
	entries, _ := os.ReadDir(dir)
	// 最多保留 20 条审计记录。
	var replaces []string
	for _, item := range entries {
		if !item.IsDir() && strings.HasPrefix(item.Name(), "replace-") && strings.HasSuffix(item.Name(), ".json") {
			replaces = append(replaces, filepath.Join(dir, item.Name()))
		}
	}
	for len(replaces) > 20 {
		_ = os.Remove(replaces[0])
		replaces = replaces[1:]
	}
}

// ---------- 临时端口（不写盘） ----------

func (h *Server) loadTempPorts() map[string]int {
	h.tempPortsMu.RLock()
	defer h.tempPortsMu.RUnlock()
	if h.tempPorts == nil {
		return map[string]int{}
	}
	copy := map[string]int{}
	for k, v := range h.tempPorts {
		copy[k] = v
	}
	return copy
}

func (h *Server) saveTempPorts(ports map[string]int) {
	h.tempPortsMu.Lock()
	h.tempPorts = ports
	h.tempPortsMu.Unlock()
	if len(ports) == 0 {
		_ = os.Remove(h.config.tempPortsFile)
		return
	}
	if body, err := json.MarshalIndent(ports, "", "  "); err == nil {
		_ = atomicWrite(h.config.tempPortsFile, body, 0o600)
	}
}

func (h *Server) clearTempPorts() {
	h.saveTempPorts(nil)
}

// reassignTemporaryPorts 为冲突端口分配一组仅本次会话生效的新端口：
// 不写回 managedConfig，只记录在内存 + var/temp-ports.json，重启后回退。
func (h *Server) reassignTemporaryPorts(ctx context.Context) (map[string]any, error) {
	report, err := h.preflight(ctx)
	if err != nil {
		return nil, err
	}
	if len(report.Conflicts) == 0 {
		return h.ensureBootstrap(ctx, true, "managed")
	}
	// 临时端口只覆盖运行配置，不写盘；托管内核缺失时无法完成启动，提前拒绝，
	// 避免在计算端口/写临时覆盖后才失败。
	if !fileExists(h.config.managedCore) && !fileExists(filepath.Join(h.config.appDir, "core", "online-core.json")) {
		return nil, fail(409, "托管 Mihomo Core 尚未安装，无法临时更换端口")
	}
	raw := defaultManagedConfig
	if body, err := os.ReadFile(h.config.managedConfig); err == nil && len(body) > 0 {
		raw = string(body)
	}
	planned := configuredListenersWithDNS(raw)
	forbidden := map[int]bool{17890: true, 17891: true}
	owners := map[string]platform.PortOwner{}
	if inspector, ok := h.process.(platform.PortInspector); ok {
		if found, err := inspector.PortOwners(ctx); err == nil {
			owners = found
			for key := range owners {
				if _, portText, err := net.SplitHostPort(strings.SplitN(key, "/", 2)[1]); err == nil {
					if port, err := strconv.Atoi(portText); err == nil {
						forbidden[port] = true
					}
				}
			}
		}
	}
	for _, item := range planned {
		if port := portOf(item.address); port > 0 {
			forbidden[port] = true
		}
	}
	needsUDP := map[string]bool{}
	oldPort := map[string]int{}
	seen := map[string]bool{}
	for _, conflict := range report.Conflicts {
		if conflict.Key == "" || seen[conflict.Key] {
			continue
		}
		seen[conflict.Key] = true
		oldPort[conflict.Key] = conflict.Port
		if conflict.Network == "udp" {
			needsUDP[conflict.Key] = true
		}
	}
	changes := []portChange{}
	newPorts := map[string]int{}
	for key, original := range oldPort {
		candidates := preferredReplacementPorts(key)
		allocated, err := allocateReplacementPort(candidates, forbidden, needsUDP[key], owners)
		if err != nil {
			return nil, err
		}
		newPorts[key] = allocated
		forbidden[allocated] = true
		changes = append(changes, portChange{Key: key, OldPort: original, NewPort: allocated})
	}
	// 临时覆盖只记录，不写 managedConfig；startManaged 时应用到运行时配置副本。
	h.saveTempPorts(newPorts)
	result, err := h.ensureBootstrap(ctx, true, "managed")
	if err != nil {
		// 启动失败时撤销临时覆盖，避免留下半残状态。
		h.clearTempPorts()
		return nil, err
	}
	if result == nil {
		result = map[string]any{}
	}
	result["portChanges"] = changes
	result["temporary"] = true
	result["message"] = fmt.Sprintf("已临时更换 %d 个冲突端口（重启后恢复原端口）并启动托管内核", len(changes))
	return result, nil
}

// ---------- 持续 reconcile ----------

// startReconcile 启动轻量定时 reconcile，周期校验托管内核存活（PID + 端口 + 连接），
// 统一用 managedProcess() 的 PID 文件与可执行路径校验，不依赖内存快照。
func (h *Server) startReconcile(interval time.Duration) {
	h.reconcileMu.Lock()
	if h.reconcileStop != nil {
		h.reconcileMu.Unlock()
		return
	}
	stop := make(chan struct{})
	h.reconcileStop = stop
	h.reconcileMu.Unlock()
	if interval <= 0 {
		interval = 5 * time.Second
	}
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				h.reconcileOnce()
			}
		}
	}()
}

func (h *Server) stopReconcile() {
	h.reconcileMu.Lock()
	defer h.reconcileMu.Unlock()
	if h.reconcileStop != nil {
		close(h.reconcileStop)
		h.reconcileStop = nil
	}
}

func (h *Server) reconcileOnce() {
	if h.kernel != nil {
		// 嵌入式内核（Android）状态由宿主（VpnService 生命周期）管理，
		// reconcile 不介入，避免覆盖嵌入式启动状态。
		return
	}
	proc := h.managedProcess()
	mode := h.readMode()
	snapshot := h.reconcileBootstrap(proc, mode)
	state, _ := snapshot["state"].(string)
	// 仅当状态真实变化时才写回，避免定时器每 5 秒重写同一份快照。
	if state != "" && !bootstrapSnapshotsEqual(h.bootstrapSnapshot(), snapshot) {
		h.setBootstrap(snapshot)
	}
	h.lastReconcileMu.Lock()
	h.lastReconcile = map[string]any{
		"time":           time.Now().UnixMilli(),
		"mode":           mode,
		"managedRunning": proc != nil,
		"state":          state,
	}
	h.lastReconcileMu.Unlock()
}

func (h *Server) lastReconcileInfo() map[string]any {
	h.lastReconcileMu.RLock()
	defer h.lastReconcileMu.RUnlock()
	if h.lastReconcile == nil {
		return nil
	}
	out := map[string]any{}
	for k, v := range h.lastReconcile {
		out[k] = v
	}
	return out
}

// ---------- 临时端口运行时配置应用 ----------

// effectiveManagedConfig 返回带临时端口覆盖的配置路径：无覆盖时就是 managedConfig；
// 有覆盖时生成临时 YAML（etc/.config.temp-ports.yaml），不修改用户原配置。
func (h *Server) effectiveManagedConfig() (string, error) {
	ports := h.loadTempPorts()
	if len(ports) == 0 {
		return h.config.managedConfig, nil
	}
	raw, err := os.ReadFile(h.config.managedConfig)
	if err != nil {
		return "", err
	}
	overrides := map[string]any{}
	if port, ok := ports["controller"]; ok {
		overrides["external-controller"] = fmt.Sprintf("127.0.0.1:%d", port)
	}
	for _, key := range []string{"mixed", "socks", "http", "redir", "tproxy"} {
		if port, ok := ports[key]; ok {
			field := "mixed-port"
			switch key {
			case "socks":
				field = "socks-port"
			case "http":
				field = "port"
			case "redir":
				field = "redir-port"
			case "tproxy":
				field = "tproxy-port"
			}
			overrides[field] = port
		}
	}
	if port, ok := ports["dns"]; ok {
		overrides["dns"] = map[string]any{"listen": fmt.Sprintf("127.0.0.1:%d", port)}
	}
	if len(overrides) == 0 {
		return h.config.managedConfig, nil
	}
	merged, err := configyaml.MergeOverrides(raw, overrides)
	if err != nil {
		return "", err
	}
	target := filepath.Join(h.config.configDir, ".config.temp-ports.yaml")
	if err := atomicWrite(target, merged, 0o600); err != nil {
		return "", err
	}
	return target, nil
}

// ---------- 记忆读写接口 ----------

func (h *Server) preflightPreferencesView() map[string]any {
	prefs := h.loadPreflightPreferences()
	return map[string]any{
		"rememberedStrategy":  prefs.RememberedStrategy,
		"portMap":             prefs.PortMap,
		"lastEnvironmentHash": prefs.LastEnvironment,
		"updatedAt":           prefs.UpdatedAt,
		"tempPorts":           h.loadTempPorts(),
	}
}

// savePreflightPreferencesFromBody 保存/清除用户的预检决策记忆。
// body: {strategy, ports, clear:true}
func (h *Server) savePreflightPreferencesFromBody(body map[string]any) (map[string]any, error) {
	if boolField(body, "clear") {
		_ = os.Remove(h.config.preflightPrefsFile)
		return h.preflightPreferencesView(), nil
	}
	prefs := h.loadPreflightPreferences()
	if strategy := stringField(body, "strategy"); strategy != "" {
		switch strategy {
		case "managed", "exit-and-start", "reassign", "replace", "attach-external":
			prefs.RememberedStrategy = strategy
		default:
			return nil, fail(400, "不支持的策略记忆")
		}
	}
	if ports, ok := body["ports"].(map[string]any); ok {
		prefs.PortMap = map[string]int{}
		for key, value := range ports {
			if number, ok := value.(float64); ok {
				prefs.PortMap[key] = int(number)
			}
		}
	}
	if report, err := h.preflight(context.Background()); err == nil {
		prefs.LastEnvironment = preflightEnvironmentHash(report)
	}
	if err := h.savePreflightPreferences(prefs); err != nil {
		return nil, err
	}
	return h.preflightPreferencesView(), nil
}

func bootstrapSnapshotsEqual(a, b map[string]any) bool {
	if len(a) != len(b) {
		return false
	}
	for key, value := range a {
		other, ok := b[key]
		if !ok || fmt.Sprint(value) != fmt.Sprint(other) {
			return false
		}
	}
	return true
}
