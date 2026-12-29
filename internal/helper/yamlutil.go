package helper

import (
	"fmt"
	"net"
	"net/netip"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/Muzi2333/clash-core/internal/configyaml"
)

// yamlScalarValue 读取顶层标量键的值（去除引号）。
func yamlScalarValue(raw, key string) (string, bool) {
	pattern := regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(key) + `:\s*([^#\r\n]+)`)
	match := pattern.FindStringSubmatch(raw)
	if len(match) != 2 {
		return "", false
	}
	return strings.Trim(strings.TrimSpace(match[1]), "\"'"), true
}

func yamlInteger(raw, key string, fallback int) int {
	if value, ok := yamlScalarValue(raw, key); ok {
		if number, err := strconv.Atoi(value); err == nil {
			return number
		}
	}
	return fallback
}

func yamlBoolean(raw, key string, fallback bool) bool {
	if value, ok := yamlScalarValue(raw, key); ok {
		switch strings.ToLower(value) {
		case "true", "yes", "on", "1":
			return true
		case "false", "no", "off", "0":
			return false
		}
	}
	return fallback
}

// yamlBlock 返回顶层键对应的块状内容（去掉公共的两空格缩进）。
func yamlBlock(raw, key string) string {
	lines := strings.Split(raw, "\n")
	inside := false
	indent := 0
	out := []string{}
	for _, line := range lines {
		spaces := len(line) - len(strings.TrimLeft(line, " "))
		trim := strings.TrimSpace(line)
		if !inside && spaces == 0 && strings.HasPrefix(trim, key+":") {
			inside = true
			indent = spaces
			continue
		}
		if inside && trim != "" && spaces <= indent {
			break
		}
		if inside {
			out = append(out, strings.TrimPrefix(line, "  "))
		}
	}
	return strings.Join(out, "\n")
}

func yamlNestedString(raw, block, key, fallback string) string {
	if value, ok := yamlScalarValue(yamlBlock(raw, block), key); ok {
		return value
	}
	return fallback
}

func yamlNestedInteger(raw, block, key string, fallback int) int {
	return yamlInteger(yamlBlock(raw, block), key, fallback)
}

// yamlNestedValue 用 YAML 解码嵌套值，支持流式映射、别名与缩进。
func yamlNestedValue(raw, block, key string) any {
	var document map[string]any
	if err := yaml.Unmarshal([]byte(raw), &document); err != nil {
		return nil
	}
	section, _ := document[block].(map[string]any)
	return section[key]
}

func yamlNestedBoolean(raw, block, key string, fallback bool) bool {
	return yamlBooleanValue(yamlNestedValue(raw, block, key), fallback)
}

func yamlBooleanValue(value any, fallback bool) bool {
	switch value := value.(type) {
	case bool:
		return value
	case string:
		switch strings.ToLower(value) {
		case "true", "yes", "on", "1":
			return true
		case "false", "no", "off", "0":
			return false
		}
	case int:
		if value == 0 || value == 1 {
			return value == 1
		}
	}
	return fallback
}

func tunDNSHijackEnabled(raw string) bool {
	items, _ := yamlNestedValue(raw, "tun", "dns-hijack").([]any)
	return len(items) > 0
}

func yamlNestedStringList(raw, block, key string) []any {
	lines := strings.Split(yamlBlock(raw, block), "\n")
	for index, line := range lines {
		trimmed := strings.TrimSpace(line)
		indent := len(line) - len(strings.TrimLeft(line, " "))
		if indent != 0 || !strings.HasPrefix(trimmed, key+":") {
			continue
		}
		remainder := strings.TrimSpace(strings.TrimPrefix(trimmed, key+":"))
		if remainder == "[]" {
			return []any{}
		}
		if strings.HasPrefix(remainder, "[") && strings.HasSuffix(remainder, "]") {
			items := []any{}
			for _, item := range strings.Split(strings.TrimSuffix(strings.TrimPrefix(remainder, "["), "]"), ",") {
				if value := strings.Trim(strings.TrimSpace(item), "\"'"); value != "" {
					items = append(items, value)
				}
			}
			return items
		}
		items := []any{}
		for _, child := range lines[index+1:] {
			childTrimmed := strings.TrimSpace(child)
			childIndent := len(child) - len(strings.TrimLeft(child, " "))
			if childTrimmed != "" && childIndent <= indent {
				break
			}
			if strings.HasPrefix(childTrimmed, "- ") {
				value := strings.Trim(strings.TrimSpace(strings.TrimPrefix(childTrimmed, "- ")), "\"'")
				if value != "" {
					items = append(items, value)
				}
			}
		}
		return items
	}
	return []any{}
}

// replaceTopLevel 替换或追加顶层块；rendered 为空时删除该键。
func replaceTopLevel(raw, key, rendered string) string {
	lines := strings.Split(raw, "\n")
	out := []string{}
	skip := false
	replaced := false
	for _, line := range lines {
		trim := strings.TrimSpace(line)
		indent := len(line) - len(strings.TrimLeft(line, " "))
		if skip && trim != "" && indent == 0 {
			skip = false
		}
		if !skip && indent == 0 && strings.HasPrefix(trim, key+":") {
			if !replaced && rendered != "" {
				out = append(out, rendered)
			}
			replaced = true
			skip = true
			continue
		}
		if !skip {
			out = append(out, line)
		}
	}
	base := strings.TrimRight(strings.Join(out, "\n"), "\n")
	if replaced || rendered == "" {
		if base == "" {
			return ""
		}
		return base + "\n"
	}
	if base == "" {
		return rendered + "\n"
	}
	return base + "\n" + rendered + "\n"
}

func scalar(value any) string {
	switch v := value.(type) {
	case nil:
		return "null"
	case bool:
		if v {
			return "true"
		}
		return "false"
	case float64:
		return strconv.Itoa(int(v))
	case string:
		return strconv.Quote(v)
	}
	return fmt.Sprint(value)
}

var yamlKeys = map[string]string{
	"enabled":      "enable",
	"enhancedMode": "enhanced-mode", "fakeIpRange": "fake-ip-range", "fakeIpRange6": "fake-ip-range6", "fakeIpFilterMode": "fake-ip-filter-mode",
	"preferH3": "prefer-h3", "respectRules": "respect-rules", "useHosts": "use-hosts", "useSystemHosts": "use-system-hosts", "directNameserverFollowPolicy": "direct-nameserver-follow-policy",
	"defaultNameserver": "default-nameserver", "proxyServerNameserver": "proxy-server-nameserver", "directNameserver": "direct-nameserver", "fakeIpFilter": "fake-ip-filter", "nameserverPolicy": "nameserver-policy",
	"autoRoute": "auto-route", "autoRedirect": "auto-redirect", "autoDetectInterface": "auto-detect-interface", "dnsHijack": "dns-hijack", "strictRoute": "strict-route", "routeExcludeAddress": "route-exclude-address", "congestionController": "congestion-controller",
}

func yamlKey(value string) string {
	if mapped := yamlKeys[value]; mapped != "" {
		return mapped
	}
	return value
}

func renderYAMLNode(value any, indent string) []string {
	switch typed := value.(type) {
	case map[string]any:
		keys := make([]string, 0, len(typed))
		for key := range typed {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		lines := []string{}
		for _, key := range keys {
			child := typed[key]
			if list, ok := child.([]any); ok && len(list) == 0 {
				lines = append(lines, indent+yamlKey(key)+": []")
				continue
			}
			if object, ok := child.(map[string]any); ok && len(object) == 0 {
				lines = append(lines, indent+yamlKey(key)+": {}")
				continue
			}
			switch child.(type) {
			case map[string]any, []any:
				lines = append(lines, indent+yamlKey(key)+":")
				lines = append(lines, renderYAMLNode(child, indent+"  ")...)
			default:
				lines = append(lines, indent+yamlKey(key)+": "+scalar(child))
			}
		}
		return lines
	case []any:
		lines := []string{}
		for _, item := range typed {
			if object, ok := item.(map[string]any); ok {
				lines = append(lines, indent+"-")
				lines = append(lines, renderYAMLNode(object, indent+"  ")...)
			} else {
				lines = append(lines, indent+"- "+scalar(item))
			}
		}
		return lines
	default:
		return []string{indent + scalar(value)}
	}
}

func renderYAML(key string, value any) string {
	if _, complexMap := value.(map[string]any); complexMap {
		return strings.Join(append([]string{key + ":"}, renderYAMLNode(value, "  ")...), "\n")
	}
	if _, complexList := value.([]any); complexList {
		return strings.Join(append([]string{key + ":"}, renderYAMLNode(value, "  ")...), "\n")
	}
	return key + ": " + scalar(value)
}

func normalizeDNSForYAML(input map[string]any) (map[string]any, any) {
	dns := map[string]any{}
	for key, value := range input {
		dns[key] = value
	}
	hosts := dns["hosts"]
	delete(dns, "hosts")
	if policies, ok := dns["nameserverPolicy"].([]any); ok {
		mapping := map[string]any{}
		for _, item := range policies {
			if entry, ok := item.(map[string]any); ok {
				matcher, _ := entry["matcher"].(string)
				if matcher != "" {
					mapping[matcher] = entry["servers"]
				}
			}
		}
		dns["nameserverPolicy"] = mapping
	}
	fallback := map[string]any{"geoip": dns["fallbackGeoip"], "geoip-code": dns["fallbackGeoipCode"], "ipcidr": dns["fallbackIpCidr"], "domain": dns["fallbackDomain"]}
	for _, key := range []string{"fallbackGeoip", "fallbackGeoipCode", "fallbackIpCidr", "fallbackDomain"} {
		delete(dns, key)
	}
	dns["fallback-filter"] = fallback
	return dns, hosts
}

func hostMap(value any) map[string]any {
	result := map[string]any{}
	if items, ok := value.([]any); ok {
		for _, item := range items {
			if entry, ok := item.(map[string]any); ok {
				host, _ := entry["host"].(string)
				if host != "" {
					result[host] = entry["values"]
				}
			}
		}
	}
	return result
}

func normalizeTunForYAML(input map[string]any) (map[string]any, error) {
	tun := map[string]any{}
	for key, value := range input {
		tun[key] = value
	}
	for _, key := range []string{"stack", "congestionController"} {
		if value, exists := tun[key].(string); exists && value == "" {
			tun[key] = nil // Remove the override to follow the core default.
		}
	}
	if enabled, ok := tun["dnsHijack"].(bool); ok {
		if enabled {
			tun["dnsHijack"] = []any{"any:53", "tcp://any:53"}
		} else {
			tun["dnsHijack"] = []any{}
		}
	}
	if value, exists := tun["routeExcludeAddress"]; exists {
		items, ok := value.([]any)
		if !ok {
			return nil, fail(400, "排除自定义网段必须是 CIDR 列表")
		}
		if len(items) > 128 {
			return nil, fail(400, "排除自定义网段最多支持 128 项")
		}
		normalized := make([]any, 0, len(items))
		seen := map[string]bool{}
		for _, item := range items {
			text, ok := item.(string)
			if !ok {
				return nil, fail(400, "排除自定义网段仅支持 IPv4/IPv6 CIDR")
			}
			prefix, err := netip.ParsePrefix(strings.TrimSpace(text))
			if err != nil {
				return nil, fail(400, fmt.Sprintf("无效的排除网段：%s", text))
			}
			canonical := prefix.Masked().String()
			if !seen[canonical] {
				seen[canonical] = true
				normalized = append(normalized, canonical)
			}
		}
		tun["routeExcludeAddress"] = normalized
	}
	return tun, nil
}

// replaceNestedBoolean 改写 tun/xxx 布尔值；缺段时追加块状段落。
func replaceNestedBoolean(raw, section, key string, value bool) (string, error) {
	lines := strings.Split(raw, "\n")
	sectionLine := -1
	sectionEnd := len(lines)
	for index, line := range lines {
		trimmed := strings.TrimSpace(line)
		if len(line)-len(strings.TrimLeft(line, " ")) != 0 || !strings.HasPrefix(trimmed, section+":") {
			continue
		}
		remainder := strings.TrimSpace(strings.TrimPrefix(trimmed, section+":"))
		if remainder != "" && !strings.HasPrefix(remainder, "#") {
			return "", fail(409, "TUN 快速切换暂不支持行内 YAML，请先在原始配置中将 tun 改为块状写法")
		}
		sectionLine = index
		for cursor := index + 1; cursor < len(lines); cursor++ {
			candidate := strings.TrimSpace(lines[cursor])
			indent := len(lines[cursor]) - len(strings.TrimLeft(lines[cursor], " "))
			if candidate != "" && indent == 0 {
				sectionEnd = cursor
				break
			}
		}
		break
	}

	valueText := "false"
	if value {
		valueText = "true"
	}
	if sectionLine < 0 {
		base := strings.TrimRight(raw, "\n")
		if base != "" {
			base += "\n"
		}
		return base + section + ":\n  " + key + ": " + valueText + "\n", nil
	}

	childIndent := -1
	for index := sectionLine + 1; index < sectionEnd; index++ {
		trimmed := strings.TrimSpace(lines[index])
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		indent := len(lines[index]) - len(strings.TrimLeft(lines[index], " "))
		if indent > 0 && (childIndent < 0 || indent < childIndent) {
			childIndent = indent
		}
	}
	if childIndent < 0 {
		childIndent = 2
	}
	for index := sectionLine + 1; index < sectionEnd; index++ {
		trimmed := strings.TrimSpace(lines[index])
		indent := len(lines[index]) - len(strings.TrimLeft(lines[index], " "))
		if indent != childIndent || !strings.HasPrefix(trimmed, key+":") {
			continue
		}
		comment := ""
		if offset := strings.Index(strings.TrimPrefix(trimmed, key+":"), "#"); offset >= 0 {
			remainder := strings.TrimPrefix(trimmed, key+":")
			comment = " " + strings.TrimSpace(remainder[offset:])
		}
		lines[index] = strings.Repeat(" ", childIndent) + key + ": " + valueText + comment
		return strings.Join(lines, "\n"), nil
	}

	insert := strings.Repeat(" ", childIndent) + key + ": " + valueText
	lines = append(lines, "")
	copy(lines[sectionLine+2:], lines[sectionLine+1:])
	lines[sectionLine+1] = insert
	return strings.Join(lines, "\n"), nil
}

// guardTunDNSHijack 在 DNS 未启用时拒绝或清除 dns-hijack（避免把系统解析打成黑洞）。
func guardTunDNSHijack(raw string, enabled bool) (string, bool, error) {
	normalized, err := configyaml.NormalizeTunDNSHijack([]byte(raw))
	if err != nil {
		return "", false, fail(400, err.Error())
	}
	raw = string(normalized)
	if !enabled || yamlNestedBoolean(raw, "dns", "enable", false) {
		return raw, false, nil
	}
	if tunDNSHijackEnabled(raw) {
		return "", false, fail(409, "DNS 劫持需要先启用 Mihomo DNS，请在 DNS 设置中启用并应用，或关闭 DNS 劫持后重试")
	}
	patch := map[string]any{"tun": map[string]any{"dns-hijack": []any{}}}
	merged, err := configyaml.MergeOverrides([]byte(raw), patch)
	if err != nil {
		return "", false, err
	}
	return string(merged), true, nil
}

// proxyBindAddressFromConfig 读取 bind-address，缺省返回 "*"。
func proxyBindAddressFromConfig(raw string) string {
	if address, ok := yamlScalarValue(raw, "bind-address"); ok && address != "" {
		return address
	}
	return "*"
}

func normalizeProxyBindAddress(value any) (string, error) {
	address, ok := value.(string)
	if !ok {
		return "", fail(400, "代理监听地址必须为 IP 地址或 *")
	}
	address = strings.TrimSpace(address)
	if address == "*" {
		return address, nil
	}
	if strings.HasPrefix(address, "[") && strings.HasSuffix(address, "]") {
		address = address[1 : len(address)-1]
	}
	ip := net.ParseIP(address)
	if ip == nil {
		return "", fail(400, "代理监听地址必须为 IP 地址或 *")
	}
	if ip.To4() == nil {
		return "[" + ip.String() + "]", nil
	}
	return ip.String(), nil
}

// ensureLANBindWithPreferences 仅当用户未显式保存 bind-address 时才自动放宽回环绑定。
func ensureLANBindWithPreferences(raw []byte, settings map[string]any) ([]byte, error) {
	if _, explicit := settings["bind-address"]; explicit {
		return raw, nil
	}
	return configyaml.EnsureLANBindAddress(raw)
}
