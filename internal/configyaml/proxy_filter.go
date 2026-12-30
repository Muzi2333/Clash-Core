package configyaml

import (
	"fmt"
	"regexp"
	"strings"

	"golang.org/x/text/unicode/norm"
)

// proxyFilterRule 是一条节点筛选规则（来自 proxies 增强的 include / exclude）。
//
// 规则形态（与规划 08 一致）：
//   - 关键词模式（默认）：按字面量匹配节点名，大小写不敏感、全角半角归一；
//   - 前缀 "!" 表示否定（exclude 中表示保护该词不被排除；include 中表示否决该词）；
//   - 前缀 "re:" 表示按正则匹配（编译失败时退化为字面量，避免整份配置失败）。
type proxyFilterRule struct {
	literal string
	pattern *regexp.Regexp
	negated bool
}

// parseProxyFilterRules 编译关键词列表；空关键词与重复项被忽略。
func parseProxyFilterRules(keywords []string) []proxyFilterRule {
	rules := make([]proxyFilterRule, 0, len(keywords))
	seen := map[string]bool{}
	for _, raw := range keywords {
		text := strings.TrimSpace(raw)
		if text == "" {
			continue
		}
		negated := false
		if strings.HasPrefix(text, "!") {
			negated = true
			text = strings.TrimSpace(strings.TrimPrefix(text, "!"))
		}
		if text == "" {
			continue
		}
		key := strings.ToLower(text)
		if negated {
			key = "!" + key
		}
		if seen[key] {
			continue
		}
		seen[key] = true
		rule := proxyFilterRule{negated: negated}
		if len(text) >= 3 && strings.EqualFold(text[:3], "re:") {
			if compiled, err := regexp.Compile("(?i)" + strings.TrimSpace(text[3:])); err == nil {
				rule.pattern = compiled
				rules = append(rules, rule)
				continue
			}
		}
		rule.literal = normalizeProxyName(text)
		rules = append(rules, rule)
	}
	return rules
}

// normalizeProxyName 匹配前归一化：NFKC（全角→半角）+ 小写。
func normalizeProxyName(value string) string {
	return strings.ToLower(norm.NFKC.String(value))
}

func (r proxyFilterRule) matches(name string) bool {
	normalized := normalizeProxyName(name)
	if r.pattern != nil {
		return r.pattern.MatchString(normalized)
	}
	return strings.Contains(normalized, r.literal)
}

func proxyName(value any) string {
	object, ok := value.(map[string]any)
	if !ok {
		return ""
	}
	name, _ := object["name"].(string)
	return name
}

// proxyVisible 判断一个原始订阅节点是否保留。
//
// 集合语义（规划 08 §2）：
//
//	可见 = (P − delete) ∩ (include 非空 ? 命中 include : 全集) − 命中 exclude
//
// 其中：
//   - include：正向规则命中任一即通过（OR）；否定规则命中则否决；全为否定规则时视为「除这些外全部保留」；
//   - exclude：任一正向规则命中即排除；只要否定规则命中则受保护，不被其它词误杀。
func proxyVisible(name string, include, exclude []proxyFilterRule) bool {
	if name == "" {
		return true
	}
	if len(include) > 0 {
		hasPositive := false
		positiveHit := false
		negatedHit := false
		for _, rule := range include {
			if !rule.negated {
				hasPositive = true
			}
			if !rule.matches(name) {
				continue
			}
			if rule.negated {
				negatedHit = true
			} else {
				positiveHit = true
			}
		}
		if hasPositive {
			if !positiveHit || negatedHit {
				return false
			}
		} else if negatedHit {
			return false
		}
	}
	protected := false
	excluded := false
	for _, rule := range exclude {
		if !rule.matches(name) {
			continue
		}
		if rule.negated {
			protected = true
		} else {
			excluded = true
		}
	}
	if protected {
		return true
	}
	return !excluded
}

// applyProxyKeywordFilter 按 include / exclude 过滤 config["proxies"]。
//
// 规则：
//   - 只过滤订阅原始节点；用户通过 prepend / append 手动添加的节点不受关键词约束；
//   - 白名单非空但过滤后一个节点都不剩时返回错误（避免用户把节点全部筛没）；
//   - 返回被筛除的节点名集合，供调用方清理 proxy-groups 的显式成员引用。
func applyProxyKeywordFilter(config map[string]any, extension SequenceExtension) (map[string]bool, error) {
	if len(extension.Include) == 0 && len(extension.Exclude) == 0 {
		return nil, nil
	}
	include := parseProxyFilterRules(extension.Include)
	exclude := parseProxyFilterRules(extension.Exclude)
	if len(include) == 0 && len(exclude) == 0 {
		return nil, nil
	}
	bypass := map[string]bool{}
	for _, value := range append(append([]any{}, extension.Prepend...), extension.Append...) {
		if name := proxyName(value); name != "" {
			bypass[name] = true
		}
	}
	list, _ := config["proxies"].([]any)
	if len(list) == 0 {
		return nil, nil
	}
	kept := make([]any, 0, len(list))
	removed := map[string]bool{}
	keptBase := 0
	baseTotal := 0
	for _, value := range list {
		name := proxyName(value)
		if name == "" || bypass[name] {
			kept = append(kept, value)
			continue
		}
		baseTotal++
		if proxyVisible(name, include, exclude) {
			kept = append(kept, value)
			keptBase++
		} else {
			removed[name] = true
		}
	}
	if len(include) > 0 && baseTotal > 0 && keptBase == 0 {
		return nil, fmt.Errorf("白名单未命中任何节点（共 %d 个节点），请检查关键词", baseTotal)
	}
	config["proxies"] = kept
	return removed, nil
}

// pruneProxyGroupMembers 从 proxy-groups[].proxies 显式成员中移除被筛掉的节点。
// 内置策略名与代理组名、provider 名不受影响。
func pruneProxyGroupMembers(config map[string]any, removed map[string]bool) {
	if len(removed) == 0 {
		return
	}
	groups, _ := config["proxy-groups"].([]any)
	for _, value := range groups {
		group, ok := value.(map[string]any)
		if !ok {
			continue
		}
		members, ok := group["proxies"].([]any)
		if !ok {
			continue
		}
		kept := make([]any, 0, len(members))
		for _, member := range members {
			name, _ := member.(string)
			if removed[name] {
				continue
			}
			kept = append(kept, member)
		}
		group["proxies"] = kept
	}
}

// ApplyProxyKeywordFilterForTest 供单测直接验证过滤结果。
func ApplyProxyKeywordFilterForTest(names, include, exclude []string) []string {
	rulesInclude := parseProxyFilterRules(include)
	rulesExclude := parseProxyFilterRules(exclude)
	out := make([]string, 0, len(names))
	for _, name := range names {
		if proxyVisible(name, rulesInclude, rulesExclude) {
			out = append(out, name)
		}
	}
	return out
}
