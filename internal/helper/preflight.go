package helper

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/Muzi2333/clash-core/internal/platform"
)

// plannedListener 把实际监听项关联回可修改的配置键。
type plannedListener struct {
	networkListener
	configKey string
}

// 启动预检的只读模型：不修改任何配置或进程，仅给出事实与建议。
type preflightListener struct {
	Key      string             `json:"key"`
	Label    string             `json:"label"`
	Network  string             `json:"network"`
	Address  string             `json:"address"`
	Port     int                `json:"port"`
	Status   string             `json:"status"` // free / occupied / self / error
	Occupant *preflightOccupant `json:"occupant,omitempty"`
	Error    string             `json:"error,omitempty"`
}

type preflightOccupant struct {
	PID          int    `json:"pid,omitempty"`
	Exe          string `json:"exe,omitempty"`
	Name         string `json:"name,omitempty"`
	Kind         string `json:"kind"` // managed / previous-client / third-party / system-service / unrelated / unknown
	Terminatable bool   `json:"terminatable"`
	Reason       string `json:"reason,omitempty"`
}

type preflightProcess struct {
	PID           int    `json:"pid"`
	Exe           string `json:"exe"`
	ConfigPath    string `json:"configPath,omitempty"`
	Kind          string `json:"kind"`
	Terminatable  bool   `json:"terminatable"`
	Controller    string `json:"controller,omitempty"`
	SecretPresent bool   `json:"secretPresent,omitempty"`
	Version       string `json:"version,omitempty"`
}

type preflightReport struct {
	GeneratedAt        int64               `json:"generatedAt"`
	EffectiveMode      string              `json:"effectiveMode"` // managed / external / stopped
	ManagedRunning     bool                `json:"managedRunning"`
	Processes          []preflightProcess  `json:"processes"`
	Listeners          []preflightListener `json:"listeners"`
	Conflicts          []preflightListener `json:"conflicts"`
	ExternalController *preflightProcess   `json:"externalController,omitempty"`
	Environment        map[string]any      `json:"environment"`
	Options            []string            `json:"options"`
	Recommended        string              `json:"recommended"`
	Summary            string              `json:"summary"`
}

const defaultManagedConfig = "mixed-port: 7890\nallow-lan: false\nmode: rule\nlog-level: info\nexternal-controller: 127.0.0.1:9090\nsecret: \"\"\n"

var systemCriticalProcesses = map[string]bool{
	"system": true, "svchost.exe": true, "services.exe": true, "lsass.exe": true,
	"dns.exe": true, "netd": true, "systemd": true, "launchd": true, "kernel_task": true,
	"coredns": true, "dnsmasq": true, "named": true, "unbound": true,
}

// preflight 生成启动前环境报告（只读、全超时保护）。
func (h *Server) preflight(ctx context.Context) (*preflightReport, error) {
	managed := h.managedProcess()
	raw := defaultManagedConfig
	if body, err := os.ReadFile(h.config.managedConfig); err == nil && len(body) > 0 {
		raw = string(body)
	}
	owners := map[string]platform.PortOwner{}
	if inspector, ok := h.process.(platform.PortInspector); ok {
		if found, err := inspector.PortOwners(ctx); err == nil {
			owners = found
		}
	}
	processes := h.processes()
	checkCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	report := &preflightReport{
		GeneratedAt:    time.Now().UnixMilli(),
		EffectiveMode:  "stopped",
		ManagedRunning: managed != nil,
		Processes:      []preflightProcess{},
		Listeners:      []preflightListener{},
		Conflicts:      []preflightListener{},
		Environment:    map[string]any{},
		Options:        []string{"managed"},
		Recommended:    "managed",
	}
	for _, proc := range processes {
		kind, terminatable, reason := classifyProcess(proc, managed)
		item := preflightProcess{
			PID:          proc.PID,
			Exe:          proc.Exe,
			ConfigPath:   proc.ConfigPath,
			Kind:         kind,
			Terminatable: terminatable,
		}
		if kind == "previous-client" || kind == "third-party" || kind == "managed" {
			enrichExternalProcess(checkCtx, &item)
		}
		_ = reason
		report.Processes = append(report.Processes, item)
		if item.Kind != "managed" && item.Controller != "" && report.ExternalController == nil {
			copy := item
			report.ExternalController = &copy
		}
	}
	listeners := configuredListenersWithDNS(raw)
	managedListeners := []networkListener{}
	managedKernelRunning := managed != nil || (h.kernel != nil && h.kernel.Running())
	if managedKernelRunning {
		managedListeners = networkListeners(raw)
		if extra, err := customNetworkListeners(raw); err == nil {
			managedListeners = append(managedListeners, extra...)
		}
		// Android embedded Core and its gateway share one process; PID-based
		// owner inspection cannot identify their listeners. The configured
		// endpoints are authoritative while KernelControl reports running.
		if h.kernel != nil {
			for i := range listeners {
				for _, own := range managedListeners {
					if networkListenersOverlap(own, listeners[i].networkListener) {
						listeners[i].networkListener.label = "self:" + listeners[i].networkListener.label
						break
					}
				}
			}
		}
	}
	for _, listener := range listeners {
		selfOwned := strings.HasPrefix(listener.label, "self:")
		if selfOwned {
			listener.label = strings.TrimPrefix(listener.label, "self:")
		}
		item := probeListener(listener.networkListener, owners, processes, managed, managedListeners)
		item.Key = listenerConfigKey(listener.label)
		if selfOwned && item.Status == "occupied" {
			item.Status = "self"
			item.Occupant = nil
		}
		report.Listeners = append(report.Listeners, item)
		if item.Status == "occupied" {
			report.Conflicts = append(report.Conflicts, item)
		}
	}
	if ext := report.ExternalController; ext != nil {
		extPort := portOf(strings.TrimPrefix(ext.Controller, "http://"))
		if extPort > 0 {
			name := filepath.Base(ext.Exe)
			occupant := &preflightOccupant{PID: ext.PID, Exe: ext.Exe, Name: name, Kind: ext.Kind, Terminatable: true, Reason: "可达的外部代理内核"}
			fill := func(items []preflightListener) {
				for index := range items {
					item := &items[index]
					if item.Status != "occupied" || item.Port != extPort {
						continue
					}
					if item.Occupant == nil || item.Occupant.Kind == "unknown" {
						item.Occupant = occupant
					}
				}
			}
			fill(report.Listeners)
			fill(report.Conflicts)
		}
	}
	report.Environment = h.preflightEnvironment(raw)
	if h.kernel != nil {
		report.ManagedRunning = h.kernel.Running()
		if report.ManagedRunning {
			report.EffectiveMode = "managed"
		}
	} else if managed != nil {
		report.EffectiveMode = "managed"
	} else if report.ExternalController != nil {
		report.EffectiveMode = "external"
	}
	report.Options, report.Recommended, report.Summary = preflightDecision(report, h.isStandalone())
	return report, nil
}

func listenerConfigKey(label string) string {
	switch label {
	case "Controller API":
		return "controller"
	case "混合代理端口":
		return "mixed"
	case "HTTP(S) 代理端口":
		return "http"
	case "SOCKS5 代理端口":
		return "socks"
	case "Redir 透明代理端口":
		return "redir"
	case "TProxy 透明代理端口":
		return "tproxy"
	case "DNS 监听":
		return "dns"
	default:
		return "listener:" + label
	}
}

// configuredListenersWithDNS 在既有全量入站解析的基础上补入 DNS 监听（TCP + UDP）。
func configuredListenersWithDNS(raw string) []plannedListener {
	base, err := configuredNetworkListeners(raw)
	if err != nil {
		base = networkListeners(raw)
	}
	result := make([]plannedListener, 0, len(base)+2)
	for _, item := range base {
		result = append(result, plannedListener{networkListener: item})
	}
	listen := strings.TrimSpace(yamlNestedString(raw, "dns", "listen", ""))
	if listen == "" {
		listen = "127.0.0.1:1053"
	}
	if idx := strings.LastIndex(listen, ":"); idx < 0 {
		listen = net.JoinHostPort("127.0.0.1", listen)
	}
	host, portText, err := net.SplitHostPort(strings.TrimSuffix(strings.TrimPrefix(listen, "["), "]"))
	if err != nil {
		return result
	}
	if _, err := strconv.Atoi(portText); err != nil {
		return result
	}
	address := net.JoinHostPort(host, portText)
	result = append(result,
		plannedListener{networkListener: networkListener{network: "tcp", address: address, label: "DNS 监听"}},
		plannedListener{networkListener: networkListener{network: "udp", address: address, label: "DNS 监听"}},
	)
	return result
}

func probeListener(listener networkListener, owners map[string]platform.PortOwner, processes []processInfo, managed *processInfo, managedListeners []networkListener) preflightListener {
	item := preflightListener{
		Key:     listener.label,
		Label:   listener.label,
		Network: listener.network,
		Address: listener.address,
		Port:    portOf(listener.address),
		Status:  "free",
	}
	host, _, _ := net.SplitHostPort(listener.address)
	key := listener.network + "/" + net.JoinHostPort(host, strconv.Itoa(item.Port))
	if _, occupied := owners[key]; occupied {
		item.Status = "occupied"
	}
	if isListenerBound(listener) {
		item.Status = "occupied"
	} else if item.Status == "occupied" {
		// 监听者表可能有旧缓存，实际已释放时以试绑结果为准。
		item.Status = "free"
	}
	if item.Status != "occupied" {
		return item
	}
	for _, current := range managedListeners {
		if networkListenersOverlap(current, listener) {
			item.Status = "self"
			return item
		}
	}
	if owner, ok := lookupOwner(owners, listener.network, host, item.Port); ok {
		kind, terminatable, reason := classifyOwner(owner, managed, processes)
		item.Occupant = &preflightOccupant{
			PID:          owner.PID,
			Exe:          owner.Exe,
			Name:         owner.Name,
			Kind:         kind,
			Terminatable: terminatable,
			Reason:       reason,
		}
	} else {
		item.Occupant = &preflightOccupant{Kind: "unknown", Reason: "未能识别占用进程"}
	}
	return item
}

func isListenerBound(listener networkListener) bool {
	if listener.network == "udp" {
		conn, err := net.ListenPacket("udp", listener.address)
		if err != nil {
			return true
		}
		_ = conn.Close()
		return false
	}
	ln, err := net.Listen("tcp", listener.address)
	if err != nil {
		return true
	}
	_ = ln.Close()
	return false
}

func lookupOwner(owners map[string]platform.PortOwner, network, host string, port int) (platform.PortOwner, bool) {
	aliases := []string{host}
	if ip := net.ParseIP(host); ip == nil || ip.IsUnspecified() {
		aliases = append(aliases, "0.0.0.0", "::")
	}
	for _, candidate := range aliases {
		if owner, ok := owners[network+"/"+net.JoinHostPort(candidate, strconv.Itoa(port))]; ok {
			return owner, true
		}
	}
	return platform.PortOwner{}, false
}

func portOf(address string) int {
	_, portText, err := net.SplitHostPort(address)
	if err != nil {
		return 0
	}
	port, _ := strconv.Atoi(portText)
	return port
}

func classifyProcess(proc processInfo, managed *processInfo) (string, bool, string) {
	if proc.Managed || (managed != nil && proc.PID == managed.PID) {
		return "managed", false, "本应用托管内核"
	}
	lower := strings.ToLower(proc.Exe)
	switch {
	case strings.Contains(lower, "com.clashmanager.desktop"), strings.Contains(lower, "工作台"), strings.Contains(lower, "clash-win"):
		return "previous-client", true, "已知旧版客户端内核"
	case strings.Contains(lower, "mihomo"), strings.Contains(lower, "clash"):
		return "third-party", true, "第三方代理内核"
	default:
		return "unrelated", false, "非代理进程"
	}
}

func classifyOwner(owner platform.PortOwner, managed *processInfo, processes []processInfo) (string, bool, string) {
	if managed != nil && owner.PID == managed.PID {
		return "managed", false, "本应用托管内核"
	}
	exe := owner.Exe
	for _, proc := range processes {
		if proc.PID == owner.PID && proc.Exe != "" {
			exe = proc.Exe
			if proc.Managed {
				return "managed", false, "本应用托管内核"
			}
			break
		}
	}
	base := strings.ToLower(filepath.Base(exe))
	if systemCriticalProcesses[base] {
		return "system-service", false, "系统关键进程，禁止终止"
	}
	lower := strings.ToLower(exe)
	switch {
	case strings.Contains(lower, "com.clashmanager.desktop"), strings.Contains(lower, "工作台"), strings.Contains(lower, "clash-win"):
		return "previous-client", true, "已知旧版客户端内核"
	case strings.Contains(lower, "mihomo"), strings.Contains(lower, "clash"), strings.Contains(lower, "verge"):
		return "third-party", true, "第三方代理内核"
	case exe == "":
		return "unknown", false, "无法读取占用者路径"
	default:
		return "unrelated", false, "非代理程序"
	}
}

func enrichExternalProcess(ctx context.Context, item *preflightProcess) {
	if item.ConfigPath != "" {
		if body, err := os.ReadFile(item.ConfigPath); err == nil {
			controller, secret, _ := parseController(string(body))
			if host, port, err := net.SplitHostPort(controller); err == nil {
				if host == "0.0.0.0" || host == "::" || host == "" {
					host = "127.0.0.1"
				}
				item.Controller = "http://" + net.JoinHostPort(host, port)
				item.SecretPresent = strings.TrimSpace(secret) != ""
				var version struct {
					Version string `json:"version"`
				}
				if probeController(ctx, item.Controller, secret, &version) {
					item.Version = version.Version
					return
				}
			}
		}
	}
	// Windows 下 SPI 不返回外部进程配置路径；按常见 Controller 地址探测。
	for _, port := range []string{"9090", "9091"} {
		endpoint := "http://127.0.0.1:" + port
		var version struct {
			Version string `json:"version"`
		}
		if probeController(ctx, endpoint, "", &version) {
			item.Controller = endpoint
			item.Version = version.Version
			return
		}
	}
}

func probeController(ctx context.Context, endpoint, secret string, target any) bool {
	if endpoint == "" {
		return false
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(endpoint, "/")+"/version", nil)
	if err != nil {
		return false
	}
	if secret != "" {
		req.Header.Set("Authorization", "Bearer "+secret)
	}
	client := &http.Client{Timeout: 600 * time.Millisecond}
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return false
	}
	return decodeJSONBody(resp, target) == nil
}

func decodeJSONBody(resp *http.Response, target any) error {
	return json.NewDecoder(resp.Body).Decode(target)
}

func (h *Server) preflightEnvironment(raw string) map[string]any {
	env := map[string]any{
		"elevated":             h.adapter.Elevation().Elevated,
		"configWritable":       h.adapter.Fs() != nil && h.adapter.Fs().Writable(h.config.configDir),
		"managedCoreInstalled": fileExists(h.config.managedCore),
		"internalPorts":        []string{"127.0.0.1:17890", "127.0.0.1:17891"},
	}
	if h.tun != nil {
		probe := h.tun.Probe()
		env["tunDriver"] = probe.Driver
		env["tunUsable"] = probe.Usable
		if probe.Error != "" {
			env["tunError"] = probe.Error
		}
	}
	var document map[string]any
	if err := yaml.Unmarshal([]byte(raw), &document); err != nil {
		env["configValid"] = false
		env["configError"] = err.Error()
	} else {
		env["configValid"] = true
	}
	return env
}

// preflightDecision 生成可选策略与推荐项。
//
// standalone（Windows 桌面 / Linux / Docker）下 attach-external 会被后端以 409
// 拒绝，因此不在选项里暴露，避免 UI 渲染出一个必然失败的按钮。
func preflightDecision(report *preflightReport, standalone bool) ([]string, string, string) {
	if len(report.Conflicts) == 0 {
		return []string{"managed"}, "managed", "端口空闲，可启动托管内核"
	}
	proxyOccupant := false
	for _, conflict := range report.Conflicts {
		if conflict.Occupant != nil && (conflict.Occupant.Kind == "previous-client" || conflict.Occupant.Kind == "third-party") {
			proxyOccupant = true
		}
	}
	if proxyOccupant && report.ExternalController != nil && !standalone {
		return []string{"attach-external", "exit-and-start", "reassign", "replace"},
			"attach-external",
			fmt.Sprintf("检测到外部代理内核（%s），建议以只读方式连接；订阅与 TUN 以托管内核为准", report.ExternalController.Version)
	}
	if proxyOccupant && report.ExternalController != nil {
		return []string{"managed", "exit-and-start", "reassign", "replace"},
			"managed",
			fmt.Sprintf("检测到外部代理内核（%s）占用端口，请先退出原程序；或直接重试启用托管内核", report.ExternalController.Version)
	}
	if proxyOccupant {
		return []string{"exit-and-start", "reassign", "replace"},
			"exit-and-start",
			"检测到其他代理内核占用端口，请从其原程序退出后再启用托管内核"
	}
	return []string{"reassign", "wait-release"},
		"reassign",
		fmt.Sprintf("有 %d 个端口被非代理程序占用，建议自动更换端口", len(report.Conflicts))
}

// effectiveMode 返回统一的运行模式真源，供系统状态与 UI 能力派生使用。
// 仅做轻量探测，不在每次状态查询时执行完整 netstat 预检。
func (h *Server) effectiveMode() string {
	// Android embedded kernels run in-process and do not have a managed PID file.
	// A responding controller on 9090 is the embedded kernel itself, not an external core.
	if h.kernel != nil {
		if h.kernel.Running() {
			return "managed"
		}
		return "stopped"
	}
	if h.managedProcess() != nil {
		return "managed"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 600*time.Millisecond)
	defer cancel()
	for _, port := range []string{"9090", "9091"} {
		var version struct {
			Version string `json:"version"`
		}
		if probeController(ctx, "http://127.0.0.1:"+port, "", &version) {
			return "external"
		}
	}
	return "stopped"
}
