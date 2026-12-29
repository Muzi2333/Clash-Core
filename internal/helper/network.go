package helper

import (
	"context"
	"net"
	"os"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/Muzi2333/clash-core/internal/configyaml"
)

// networkConfig 读取当前生效的网络配置。
// 托管内核停止时允许直接编辑托管启动配置（标记 offline）。
func (h *Server) networkConfig() (map[string]any, error) {
	if h.readMode() == "managed" && h.primary() == nil {
		if err := h.ensureManagedConfig(); err != nil {
			return nil, err
		}
		result, err := readProcessConfig(&processInfo{ConfigPath: h.config.managedConfig, Managed: true})
		if err == nil {
			result["offline"] = true
		}
		return result, err
	}
	return h.activeRaw()
}

func (h *Server) updateNetwork(ctx context.Context, input map[string]any) (map[string]any, error) {
	active, err := h.networkConfig()
	if err != nil {
		return nil, err
	}
	raw := active["content"].(string)
	previousController, _, _ := parseController(raw)
	patch, err := normalizeUserPatch(input, previousController)
	if err != nil {
		return nil, err
	}
	for _, key := range []string{"mixed", "socks", "http", "redir", "tproxy"} {
		value, exists := input[key]
		if !exists {
			continue
		}
		port, ok := value.(map[string]any)
		if !ok {
			return nil, fail(400, "端口设置格式无效")
		}
		enabled, _ := port["enabled"].(bool)
		if enabled {
			n, ok := port["port"].(float64)
			if !ok || n < 1 || n > 65535 || n != float64(int(n)) {
				return nil, fail(400, "端口必须为 1–65535 的整数")
			}
		}
	}
	if active["offline"] == true {
		if _, err := os.Stat(h.config.managedCore); err != nil {
			return nil, fail(409, "托管内核尚未安装，无法校验配置，请先完成内核安装")
		}
	}
	previousTunEnabled := yamlNestedBoolean(raw, "tun", "enable", false)
	// Existing keys stay in place; missing keys are appended in this fixed order.
	mapping := []struct{ api, key string }{
		{"controller", "external-controller"}, {"mixed", "mixed-port"},
		{"socks", "socks-port"}, {"http", "port"}, {"redir", "redir-port"},
		{"tproxy", "tproxy-port"}, {"allowLan", "allow-lan"},
		{"bindAddress", "bind-address"}, {"core", ""}, {"dns", "dns"}, {"tun", "tun"},
		{"proxyAuthentication", ""},
	}
	settings := map[string]any{}
	for _, field := range mapping {
		api, key := field.api, field.key
		value, ok := input[api]
		if !ok {
			continue
		}
		settings[api] = value
		if api == "proxyAuthentication" {
			merged, err := configyaml.MergeOverrides([]byte(raw), map[string]any{
				"authentication": patch["authentication"], "skip-auth-prefixes": patch["skip-auth-prefixes"],
			})
			if err != nil {
				return nil, err
			}
			raw = string(merged)
			continue
		}
		if api == "bindAddress" {
			address, err := normalizeProxyBindAddress(value)
			if err != nil {
				return nil, err
			}
			raw = replaceTopLevel(raw, key, renderYAML(key, address))
			continue
		}
		if api == "controller" {
			endpoint := patch[key].(string)
			item := value.(map[string]any)
			if _, supplied := item["host"]; supplied {
				if active["mode"] != "managed" {
					return nil, fail(409, "仅托管内核支持修改 Controller 监听地址")
				}
				host, _, _ := net.SplitHostPort(endpoint)
				if !net.ParseIP(host).IsLoopback() {
					var credentials struct {
						Secret string `yaml:"secret"`
					}
					if err := yaml.Unmarshal([]byte(raw), &credentials); err != nil {
						return nil, err
					}
					if strings.TrimSpace(credentials.Secret) == "" {
						return nil, fail(400, "局域网访问 Controller 需要先配置 Secret")
					}
				}
				item["host"] = host
			}
			raw = replaceTopLevel(raw, key, renderYAML(key, endpoint))
			continue
		}
		if key == "" {
			if core, ok := value.(map[string]any); ok {
				if item, ok := core["ipv6"]; ok {
					raw = replaceTopLevel(raw, "ipv6", renderYAML("ipv6", item))
				}
				if item, ok := core["unifiedDelay"]; ok {
					raw = replaceTopLevel(raw, "unified-delay", renderYAML("unified-delay", item))
				}
			}
			continue
		}
		if port, ok := value.(map[string]any); ok && strings.HasSuffix(key, "port") {
			enabled, _ := port["enabled"].(bool)
			if enabled {
				raw = replaceTopLevel(raw, key, renderYAML(key, port["port"]))
			} else {
				raw = replaceTopLevel(raw, key, "")
			}
			continue
		}
		if api == "dns" {
			if dns, ok := value.(map[string]any); ok {
				normalized, hosts := normalizeDNSForYAML(dns)
				raw = replaceTopLevel(raw, key, renderYAML(key, normalized))
				raw = replaceTopLevel(raw, "hosts", renderYAML("hosts", hostMap(hosts)))
				continue
			}
		}
		if api == "tun" {
			if tun, ok := value.(map[string]any); ok {
				normalized, normalizeErr := normalizeTunForYAML(tun)
				if normalizeErr != nil {
					return nil, normalizeErr
				}
				var tunPatch map[string]any
				if err := yaml.Unmarshal([]byte(renderYAML(key, normalized)), &tunPatch); err != nil {
					return nil, err
				}
				merged, err := configyaml.MergeOverrides([]byte(raw), tunPatch)
				if err != nil {
					return nil, err
				}
				raw = string(merged)
				continue
			}
		}
		raw = replaceTopLevel(raw, key, renderYAML(key, value))
	}
	h.mu.Lock()
	preferences, _, err := h.readUserSettings()
	h.mu.Unlock()
	if err != nil {
		return nil, err
	}
	_, hasEntries := input["independentListeners"]
	_, hasMaster := input["independentListenersEnabled"]
	if hasEntries || hasMaster {
		scope := stringField(input, "listenerScope")
		if scope == "" {
			scope = h.activeIndependentScope()
		}
		if !validIndependentScope(scope) {
			return nil, fail(400, "独立代理入口配置无效")
		}
		if scope != h.activeIndependentScope() {
			return nil, fail(409, "只能应用当前配置的独立代理入口")
		}
		h.mu.Lock()
		store, storeErr := h.independentStore(preferences)
		h.mu.Unlock()
		if storeErr != nil {
			return nil, storeErr
		}
		previous := scopeConfig(store, scope)
		entries := previous.Entries
		if hasEntries {
			entries, err = decodeIndependentListeners(input["independentListeners"])
			if err != nil {
				return nil, err
			}
		}
		enabled := previous.Enabled
		if value, exists := input["independentListenersEnabled"]; exists {
			var ok bool
			enabled, ok = value.(bool)
			if !ok {
				return nil, fail(400, "独立代理入口总开关必须为布尔值")
			}
		}
		config := independentConfig{Enabled: enabled, Entries: entries}
		merged, _, err := configyaml.MergeIndependentListeners([]byte(raw), config.effective(), allIndependentEntries(store))
		if err != nil {
			return nil, fail(400, err.Error())
		}
		store[scope] = config
		if boolField(input, "assignUnassigned") {
			delete(store, "unassigned")
		}
		delete(patch, configyaml.IndependentListenersKey)
		patch[independentProfilesKey] = store
		raw = string(merged)
		settings["independentListeners"] = independentStatus(raw, config, scopeConfig(store, "unassigned"))
		settings["independentListenersEnabled"], settings["independentListenerScope"] = enabled, scope
	}
	if address, explicit := patch["bind-address"]; explicit {
		preferences["bind-address"] = address
	}
	content, err := ensureLANBindWithPreferences([]byte(raw), preferences)
	if err != nil {
		return nil, err
	}
	raw = string(content)
	settings["bindAddress"] = proxyBindAddressFromConfig(raw)
	_, changesTun := input["tun"]
	_, changesDNS := input["dns"]
	if (changesTun || changesDNS) && yamlNestedBoolean(raw, "tun", "enable", false) {
		if _, _, err := guardTunDNSHijack(raw, true); err != nil {
			return nil, err
		}
	}
	settings["dnsEnabled"] = yamlNestedBoolean(raw, "dns", "enable", false)
	if err := validateNetworkPorts(raw, active["content"].(string), active["offline"] == true); err != nil {
		return nil, err
	}
	prepared, err := h.prepareConfig(ctx, raw)
	if err != nil {
		return nil, err
	}
	if active["offline"] == true {
		h.mu.Lock()
		if tx := h.transactions[prepared["txId"].(string)]; tx != nil {
			tx.Offline = true
		}
		h.mu.Unlock()
	} else if shouldSaveDisabledTunOnly(input, previousTunEnabled, yamlNestedBoolean(raw, "tun", "enable", false)) {
		h.mu.Lock()
		if tx := h.transactions[prepared["txId"].(string)]; tx != nil {
			tx.SaveOnlyReason = "tun-disabled"
		}
		h.mu.Unlock()
		prepared["saveOnlyReason"] = "tun-disabled"
	}
	h.attachUserSettings(prepared, patch)
	prepared["previousTunEnabled"] = previousTunEnabled
	prepared["tunEnabled"] = yamlNestedBoolean(raw, "tun", "enable", false)
	prepared["managed"] = h.readMode() == "managed" && active["offline"] != true
	prepared["previousContent"] = active["content"]
	prepared["settings"] = settings
	controller, _, _ := parseController(raw)
	prepared["controller"] = map[string]any{"clientUrl": "http://" + controller}
	prepared["controllerChanged"] = controller != previousController
	prepared["tunCapability"] = h.tunDiagnostics()["capability"]
	return prepared, nil
}

func shouldSaveDisabledTunOnly(input map[string]any, previousEnabled, nextEnabled bool) bool {
	if previousEnabled || nextEnabled || len(input) != 1 {
		return false
	}
	_, ok := input["tun"].(map[string]any)
	return ok
}

func (h *Server) networkStatus(ctx context.Context) (map[string]any, error) {
	return h.readNetworkStatus(ctx, true)
}

// readNetworkStatus 读取网络设置与 TUN 状态；summary 模式跳过独立代理入口的监听管理视图。
func (h *Server) readNetworkStatus(ctx context.Context, includeListeners bool) (map[string]any, error) {
	active, err := h.networkConfig()
	if err != nil {
		return nil, err
	}
	raw := active["content"].(string)
	// Parse once: large subscription configs may contain thousands of proxies.
	var document map[string]any
	if err := yaml.Unmarshal([]byte(raw), &document); err != nil {
		return nil, err
	}
	nestedBoolean := func(block, key string, fallback bool) bool {
		section, _ := document[block].(map[string]any)
		return yamlBooleanValue(section[key], fallback)
	}
	tun, _ := document["tun"].(map[string]any)
	hijack, _ := tun["dns-hijack"].([]any)
	controller, _, mixed := parseController(raw)
	controllerPort := 9090
	controllerHost, portText, splitErr := net.SplitHostPort(controller)
	if splitErr == nil {
		if value, err := strconv.Atoi(portText); err == nil {
			controllerPort = value
		}
	}
	port := func(key string, fallback int) map[string]any {
		text, exists := yamlScalarValue(raw, key)
		value, parseErr := strconv.Atoi(text)
		if !exists || parseErr != nil || value <= 0 {
			return map[string]any{"enabled": false, "port": fallback}
		}
		return map[string]any{"enabled": true, "port": value}
	}
	settings := map[string]any{"controller": map[string]any{"enabled": true, "port": controllerPort}, "mixed": port("mixed-port", mixed), "socks": port("socks-port", 7898), "http": port("port", 7899), "redir": port("redir-port", 7895), "tproxy": port("tproxy-port", 7896), "allowLan": yamlBoolean(raw, "allow-lan", false), "bindAddress": proxyBindAddressFromConfig(raw), "core": map[string]any{"ipv6": yamlBoolean(raw, "ipv6", true), "unifiedDelay": yamlBoolean(raw, "unified-delay", false)}, "tun": map[string]any{"enabled": nestedBoolean("tun", "enable", false), "stack": yamlNestedString(raw, "tun", "stack", ""), "congestionController": yamlNestedString(raw, "tun", "congestion-controller", ""), "mtu": yamlNestedInteger(raw, "tun", "mtu", 1500), "routeExcludeAddress": yamlNestedStringList(raw, "tun", "route-exclude-address"), "autoRoute": nestedBoolean("tun", "auto-route", true), "autoRedirect": nestedBoolean("tun", "auto-redirect", true), "autoDetectInterface": nestedBoolean("tun", "auto-detect-interface", true), "dnsHijack": len(hijack) > 0, "strictRoute": nestedBoolean("tun", "strict-route", false)}}
	if active["mode"] == "managed" && splitErr == nil {
		settings["controller"].(map[string]any)["host"] = controllerHost
	}
	settings["dnsEnabled"] = nestedBoolean("dns", "enable", false)
	requirements, _ := configyaml.TunDNSRequirements([]byte(raw))
	auth, err := configyaml.ProxyAuthenticationFromDocument(document)
	if err != nil {
		return nil, err
	}
	settings["proxyAuthentication"] = auth
	h.mu.Lock()
	preferences, _, preferenceErr := h.readUserSettings()
	var store map[string]independentConfig
	if preferenceErr == nil {
		store, preferenceErr = h.independentStore(preferences)
	}
	h.mu.Unlock()
	if preferenceErr != nil {
		return nil, preferenceErr
	}
	scope := h.activeIndependentScope()
	settings["independentListenersEnabled"] = scopeConfig(store, scope).Enabled
	settings["independentListenerScope"] = scope
	if includeListeners {
		independent, err := h.independentListenerStatus(raw)
		if err != nil {
			return nil, err
		}
		settings["independentListeners"] = independent
	}
	proc := h.primary()
	capability := h.tunDiagnostics()["capability"]
	binary := h.config.managedCore
	if proc != nil {
		binary = proc.Exe
	}
	features := tunVersionFeatures(readVersion(binary))
	return map[string]any{"ok": true, "configPath": active["path"], "settings": settings, "offline": active["offline"] == true, "tunCapability": capability, "tunFeatures": features, "tunRequirements": requirements}, nil
}
