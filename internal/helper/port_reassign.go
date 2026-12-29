package helper

import (
	"context"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"

	"github.com/Muzi2333/clash-core/internal/configyaml"
	"github.com/Muzi2333/clash-core/internal/platform"
)

// applyPreflightStrategy 处理启动预检的用户决策。
func (h *Server) applyPreflightStrategy(ctx context.Context, body map[string]any) (map[string]any, error) {
	strategy := strings.TrimSpace(stringField(body, "strategy"))
	switch strategy {
	case "managed", "exit-and-start":
		return h.ensureBootstrap(ctx, true, "managed")
	case "attach-external":
		return h.ensureBootstrap(ctx, true, "external")
	case "reassign":
		if boolField(body, "temporary") {
			return nil, fail(409, "临时端口将在下一阶段开放；当前可使用永久改端口，并随时恢复默认")
		}
		return h.reassignConflictingPorts(ctx)
	case "replace":
		return nil, fail(409, "强制顶替其他客户端内核将在下一阶段开放；请先从原程序退出，或选择连接现有内核 / 自动换端口")
	default:
		return nil, fail(400, "不支持的预检策略")
	}
}

type portChange struct {
	Key     string `json:"key"`
	OldPort int    `json:"oldPort"`
	NewPort int    `json:"newPort"`
}

// reassignConflictingPorts 为所有冲突监听项分配新端口，经既有配置事务写回并启动托管内核。
func (h *Server) reassignConflictingPorts(ctx context.Context) (map[string]any, error) {
	report, err := h.preflight(ctx)
	if err != nil {
		return nil, err
	}
	if len(report.Conflicts) == 0 {
		return h.ensureBootstrap(ctx, true, "managed")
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
	input := map[string]any{}
	if port, ok := newPorts["controller"]; ok {
		input["controller"] = map[string]any{"port": float64(port)}
	}
	for _, key := range []string{"mixed", "socks", "http", "redir", "tproxy"} {
		if port, ok := newPorts[key]; ok {
			input[key] = map[string]any{"enabled": true, "port": float64(port)}
		}
	}
	dnsAddress := ""
	if port, ok := newPorts["dns"]; ok {
		host, _, err := net.SplitHostPort(strings.TrimPrefix(strings.TrimSuffix(yamlNestedString(raw, "dns", "listen", ""), "]"), "["))
		if err != nil || host == "" {
			host = "127.0.0.1"
		}
		dnsAddress = net.JoinHostPort(host, strconv.Itoa(port))
		merged, err := configyaml.MergeOverrides([]byte(raw), map[string]any{"dns": map[string]any{"listen": dnsAddress}})
		if err != nil {
			return nil, err
		}
		if err = atomicWrite(h.config.managedConfig, merged, 0o640); err != nil {
			return nil, err
		}
	}
	if listenerPorts := listenerReplacements(newPorts); len(listenerPorts) > 0 {
		entries, err := h.currentIndependentEntries()
		if err != nil {
			return nil, err
		}
		for index := range entries {
			if port, ok := listenerPorts[entries[index].Name]; ok {
				entries[index].Port = port
			}
		}
		input["independentListeners"] = entries
	}
	var settings map[string]any
	if len(input) > 0 {
		var err error
		settings, err = h.updateNetwork(ctx, input)
		if err != nil {
			return nil, err
		}
	}
	result, err := h.ensureBootstrap(ctx, true, "managed")
	if err != nil {
		return nil, err
	}
	if result == nil {
		result = map[string]any{}
	}
	result["portChanges"] = changes
	if dnsAddress != "" {
		result["dnsListen"] = dnsAddress
	}
	if settings != nil {
		result["networkSettings"] = settings
	}
	result["message"] = fmt.Sprintf("已将 %d 个冲突项更换为可用端口并启动托管内核", len(changes))
	return result, nil
}

func listenerReplacements(newPorts map[string]int) map[string]int {
	result := map[string]int{}
	for key, port := range newPorts {
		if strings.HasPrefix(key, "listener:") {
			result[strings.TrimPrefix(key, "listener:")] = port
		}
	}
	return result
}

func (h *Server) currentIndependentEntries() ([]configyaml.IndependentListener, error) {
	preferences, _, err := h.readUserSettings()
	if err != nil {
		return nil, err
	}
	return independentPreferences(preferences)
}

func preferredReplacementPorts(key string) []int {
	switch key {
	case "controller":
		return []int{9091, 9092, 9093, 19090}
	case "mixed":
		return []int{7891, 7892, 7893, 7894}
	case "socks":
		return []int{9800, 9801}
	case "http":
		return []int{9802, 9803}
	case "redir":
		return []int{9804, 9805}
	case "tproxy":
		return []int{9806, 9807}
	case "dns":
		return []int{1054, 1055, 1056}
	default:
		return []int{10000, 10001, 10002}
	}
}

func allocateReplacementPort(preferred []int, forbidden map[int]bool, needUDP bool, owners map[string]platform.PortOwner) (int, error) {
	ranges := [][]int{preferred, {10000, 65535}, {1024, 9999}}
	for _, bounds := range ranges {
		var start, end int
		if len(bounds) == 1 {
			start, end = bounds[0], bounds[0]
		} else {
			start, end = bounds[0], bounds[1]
		}
		for port := start; port <= end; port++ {
			if forbidden[port] || port == 17890 || port == 17891 {
				continue
			}
			if ownerBusy(owners, port, needUDP) {
				continue
			}
			if isListenerBound(networkListener{network: "tcp", address: net.JoinHostPort("127.0.0.1", strconv.Itoa(port))}) {
				continue
			}
			if isListenerBound(networkListener{network: "tcp", address: net.JoinHostPort("0.0.0.0", strconv.Itoa(port))}) {
				continue
			}
			if needUDP && isListenerBound(networkListener{network: "udp", address: net.JoinHostPort("0.0.0.0", strconv.Itoa(port))}) {
				continue
			}
			return port, nil
		}
	}
	return 0, fmt.Errorf("没有可用的替换端口")
}

func ownerBusy(owners map[string]platform.PortOwner, port int, needUDP bool) bool {
	protocols := []string{"tcp"}
	if needUDP {
		protocols = append(protocols, "udp")
	}
	suffix := ":" + strconv.Itoa(port)
	for _, proto := range protocols {
		for key := range owners {
			if strings.HasPrefix(key, proto+"/") && strings.HasSuffix(key, suffix) {
				return true
			}
		}
	}
	return false
}
