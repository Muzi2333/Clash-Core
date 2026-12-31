package legacy

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Muzi2333/clash-core/internal/configyaml"
	"gopkg.in/yaml.v3"
)

const (
	defaultProfileID = "clash-default-subscription"

	defaultSubscriptionRefreshInterval = 10 * time.Minute
	defaultSubscriptionFetchTimeout    = 9 * time.Second
)

// DefaultSubscription is managed by the application and cannot be deleted or
// retargeted by clients. Keyword rules are refreshed from the public manifest.
type DefaultSubscription struct {
	Name      string   `json:"name"`
	URL       string   `json:"url"`
	Website   string   `json:"website,omitempty"`
	Include   []string `json:"include"`
	Exclude   []string `json:"exclude"`
	UpdatedAt string   `json:"updated_at"`
	// LegacyWhitelist / LegacyBlacklist accept manifests in the older
	// whitelist/blacklist format. They are normalized to Include/Exclude.
	LegacyWhitelist []string `json:"whitelist,omitempty"`
	LegacyBlacklist []string `json:"blacklist,omitempty"`
}

const defaultSubscriptionManifestURL = "https://raw.githubusercontent.com/Muzixy/Clash-App/main/default-subscription.json"

var builtInDefaultSubscription = DefaultSubscription{
	Name:      "赔钱机场",
	URL:       "https://dasho.pqjc.site/api/v1/pq/cdc9b46f88518bb07d25b2847db94d80",
	Website:   "https://www.xn--mes358aby2apfg.site/register?code=tVXR5nul&cover=sfw",
	Include:   []string{},
	Exclude:   []string{"三网推荐", "避免晚高峰", "AWS", "高速专线", "："},
	UpdatedAt: "2026-12-22",
}

type defaultSubscriptionStore struct {
	mu         sync.Mutex
	value      DefaultSubscription
	loaded     bool
	checkedAt  time.Time
	refreshing bool
}

type defaultSubscriptionDiskCache struct {
	Value     DefaultSubscription `json:"value"`
	CheckedAt int64               `json:"checkedAt"`
}

func (v *DefaultSubscription) normalize() {
	if len(v.Include) == 0 && len(v.LegacyWhitelist) > 0 {
		v.Include = append([]string{}, v.LegacyWhitelist...)
	}
	if len(v.Exclude) == 0 && len(v.LegacyBlacklist) > 0 {
		v.Exclude = append([]string{}, v.LegacyBlacklist...)
	}
	if v.Include == nil {
		v.Include = []string{}
	}
	if v.Exclude == nil {
		v.Exclude = []string{}
	}
	v.LegacyWhitelist, v.LegacyBlacklist = nil, nil
}

func cloneDefaultSubscription(value DefaultSubscription) DefaultSubscription {
	value.Include = append([]string{}, value.Include...)
	value.Exclude = append([]string{}, value.Exclude...)
	value.LegacyWhitelist, value.LegacyBlacklist = nil, nil
	return value
}

func validDefaultSubscription(value DefaultSubscription) bool {
	parsed, err := url.Parse(strings.TrimSpace(value.URL))
	if err != nil || parsed.Host == "" || (parsed.Scheme != "https" && parsed.Scheme != "http") || strings.TrimSpace(value.Name) == "" {
		return false
	}
	if strings.TrimSpace(value.Website) != "" {
		normalized, err := normalizeProfileWebsite(value.Website)
		if err != nil {
			return false
		}
		value.Website = normalized
	}
	for _, list := range [][]string{value.Include, value.Exclude} {
		for _, item := range list {
			if strings.TrimSpace(item) == "" || strings.ContainsAny(item, "\r\n\x00") {
				return false
			}
		}
	}
	return true
}

func fetchDefaultSubscription(ctx context.Context, endpoint string) (DefaultSubscription, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return DefaultSubscription{}, err
	}
	request.Header.Set("Accept", "application/json")
	request.Header.Set("User-Agent", "Clash-App")
	client := &http.Client{Timeout: 8 * time.Second, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) > 5 {
			return errors.New("默认订阅配置重定向次数过多")
		}
		if req.URL.Scheme != "https" {
			switch req.URL.Hostname() {
			case "127.0.0.1", "localhost", "::1":
			default:
				return errors.New("默认订阅配置重定向不安全")
			}
		}
		return nil
	}}
	response, err := client.Do(request)
	if err != nil {
		return DefaultSubscription{}, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return DefaultSubscription{}, fmt.Errorf("默认订阅配置 HTTP %d", response.StatusCode)
	}
	var value DefaultSubscription
	if err := json.NewDecoder(http.MaxBytesReader(nil, response.Body, 64<<10)).Decode(&value); err != nil {
		return DefaultSubscription{}, err
	}
	value.normalize()
	if !validDefaultSubscription(value) {
		return DefaultSubscription{}, errors.New("默认订阅配置内容无效")
	}
	return cloneDefaultSubscription(value), nil
}

// loadDefaultSubscriptionCacheLocked seeds the locally bundled default on a
// fresh install or reads the last manifest cached on disk. Caller holds mu.
func (g *gateway) loadDefaultSubscriptionCacheLocked() {
	store := &g.defaultSubscription
	store.loaded = true
	if g.config.defaultSubscriptionCacheFile != "" {
		if raw, err := os.ReadFile(g.config.defaultSubscriptionCacheFile); err == nil {
			var cache defaultSubscriptionDiskCache
			if json.Unmarshal(raw, &cache) == nil {
				value := cache.Value
				value.normalize()
				// 升级后旧版本缓存的默认清单可能还没有官网字段：对内置默认订阅补齐一次，
				// 让列表中的“订阅充值官网”入口立即可用；后续刷新仍以 GitHub 清单为准。
				if value.Website == "" && value.URL == builtInDefaultSubscription.URL {
					value.Website = builtInDefaultSubscription.Website
				}
				if validDefaultSubscription(value) {
					store.value = cloneDefaultSubscription(value)
					if cache.CheckedAt > 0 {
						store.checkedAt = time.UnixMilli(cache.CheckedAt)
					}
					return
				}
			}
		}
	}
	// Fresh install: keep a local copy of the bundled default so the page never
	// blocks on or blanks out because GitHub is unreachable.
	store.value = cloneDefaultSubscription(builtInDefaultSubscription)
	store.checkedAt = time.Time{}
	g.writeDefaultSubscriptionCacheLocked()
}

// writeDefaultSubscriptionCacheLocked persists the current value. Caller holds mu.
func (g *gateway) writeDefaultSubscriptionCacheLocked() {
	store := &g.defaultSubscription
	if g.config.defaultSubscriptionCacheFile == "" || store.value.Name == "" {
		return
	}
	cache := defaultSubscriptionDiskCache{Value: cloneDefaultSubscription(store.value)}
	if !store.checkedAt.IsZero() {
		cache.CheckedAt = store.checkedAt.UnixMilli()
	}
	raw, err := json.MarshalIndent(cache, "", "  ")
	if err != nil {
		return
	}
	_ = writeAtomicFile(g.config.defaultSubscriptionCacheFile, raw)
}

// resolveDefaultSubscription returns the cached manifest immediately and
// refreshes it from GitHub in the background when the cache is stale, so HTTP
// handlers never block on network access.
func (g *gateway) resolveDefaultSubscription(_ context.Context) DefaultSubscription {
	store := &g.defaultSubscription
	store.mu.Lock()
	if !store.loaded {
		g.loadDefaultSubscriptionCacheLocked()
	}
	value := cloneDefaultSubscription(store.value)
	stale := time.Since(store.checkedAt) >= defaultSubscriptionRefreshInterval
	start := stale && !store.refreshing
	if start {
		store.refreshing = true
	}
	store.mu.Unlock()
	if start {
		go g.refreshDefaultSubscription()
	}
	return value
}

func (g *gateway) refreshDefaultSubscription() {
	endpoint := g.config.defaultSubscriptionURL
	if endpoint == "" {
		endpoint = defaultSubscriptionManifestURL
	}
	ctx, cancel := context.WithTimeout(context.Background(), defaultSubscriptionFetchTimeout)
	defer cancel()
	value, err := fetchDefaultSubscription(ctx, endpoint)
	store := &g.defaultSubscription
	store.mu.Lock()
	store.refreshing = false
	store.checkedAt = time.Now()
	if err == nil {
		store.value = cloneDefaultSubscription(value)
	}
	g.writeDefaultSubscriptionCacheLocked()
	manifest := cloneDefaultSubscription(store.value)
	store.mu.Unlock()
	if err == nil {
		g.applyDefaultProfileKeywords(manifest)
	}
}

// applyDefaultProfileKeywords syncs the manifest keyword lists into the
// managed profile extension and re-applies the configuration when the active
// profile still runs an older (unfiltered) config.
func (g *gateway) applyDefaultProfileKeywords(manifest DefaultSubscription) {
	g.profileMu.Lock()
	defer g.profileMu.Unlock()
	g.syncDefaultProfileKeywords(manifest)
	g.scheduleDefaultProfileReapplyLocked(nil)
}

func keywordListSignature(include, exclude []string) string {
	if include == nil {
		include = []string{}
	}
	if exclude == nil {
		exclude = []string{}
	}
	includeJSON, _ := json.Marshal(include)
	excludeJSON, _ := json.Marshal(exclude)
	sum := sha256.Sum256(append(append(includeJSON, '\n'), excludeJSON...))
	return hex.EncodeToString(sum[:])
}

func (g *gateway) defaultProfileExtensionsPath(kind string) string {
	return filepath.Join(g.config.profileDir, defaultProfileID+"."+kind)
}

func (g *gateway) defaultProfileKeywordsSignature() (string, bool) {
	if g.config.profileDir == "" {
		return "", false
	}
	raw, err := os.ReadFile(g.defaultProfileExtensionsPath("proxies.yaml"))
	if err != nil {
		return "", false
	}
	var extension configyaml.SequenceExtension
	if err := yaml.Unmarshal(raw, &extension); err != nil {
		return "", false
	}
	return keywordListSignature(extension.Include, extension.Exclude), true
}

// recordDefaultProfileKeywordsApplied stores the keyword signature that is
// currently reflected in the active managed config, so the reconciler does not
// reload the same configuration on every profiles listing.
func (g *gateway) recordDefaultProfileKeywordsApplied() {
	if g.config.profileDir == "" {
		return
	}
	signature, ok := g.defaultProfileKeywordsSignature()
	if !ok {
		return
	}
	_ = writeAtomicFile(g.defaultProfileExtensionsPath("applied-keywords.json"), []byte(signature))
}

func (g *gateway) defaultProfileKeywordsPendingApply() bool {
	if g.config.profileDir == "" {
		return false
	}
	signature, ok := g.defaultProfileKeywordsSignature()
	if !ok {
		return false
	}
	raw, err := os.ReadFile(g.defaultProfileExtensionsPath("applied-keywords.json"))
	if err != nil {
		return true
	}
	return strings.TrimSpace(string(raw)) != signature
}

// scheduleDefaultProfileReapplyLocked re-activates the managed default profile
// when it is the current profile, enabled, and its keyword rules have changed
// since the last applied configuration. Caller holds profileMu.
// emptyActiveProfileConfig 是停用当前默认订阅后应用的最小配置：
// 不包含任何订阅节点、代理组或自定义规则，流量按 DIRECT 直连。
const emptyActiveProfileConfig = "mode: rule\nproxies: []\nproxy-groups: []\nrules://n  - MATCH,DIRECT\n"

// deactivateProfileLocked 把运行中的配置切换为不含订阅内容的空白配置，并解除
// profiles.json 中的当前订阅。仅在 state.Current 指向该 profile 且默认订阅被停用时调用。
func (g *gateway) deactivateProfileLocked(ctx context.Context, state *profileState, profileID string) error {
	g.networkMu.Lock()
	defer g.networkMu.Unlock()
	// 清理该订阅作用域的独立入口绑定，避免停用后仍残留其独立监听配置。
	if err := g.helperJSON(ctx, http.MethodPost, "/independent/delete", map[string]any{"scope": "profile:" + profileID}, nil, 10*time.Second); err != nil {
		return err
	}
	enabled, dns, err := g.dnsSettings()
	if err != nil {
		return err
	}
	var composed map[string]any
	if err := g.helperJSON(ctx, http.MethodPost, "/config/compose", map[string]any{
		"content":            emptyActiveProfileConfig,
		"dnsOverrideEnabled": enabled,
		"dns":                dns,
		"listenerScope":      "profile:" + profileID,
	}, &composed, 10*time.Second); err != nil {
		return err
	}
	effective, ok := composed["content"].(string)
	if !ok || strings.TrimSpace(effective) == "" {
		return errors.New("合并用户设置后空白配置为空")
	}
	g.configMu.Lock()
	defer g.configMu.Unlock()
	if _, err := g.loadRuleState(); err != nil {
		return err
	}
	previousMeta, previousMetaErr := os.ReadFile(g.config.configMetaFile)
	meta := map[string]any{}
	if previousMetaErr == nil {
		if err := json.Unmarshal(previousMeta, &meta); err != nil {
			return err
		}
	} else if !os.IsNotExist(previousMetaErr) {
		return previousMetaErr
	}
	meta["source"], meta["sourceId"], meta["sourceName"] = "none", "", ""
	metaBody, _ := json.MarshalIndent(meta, "", "  ")
	if err := writeAtomicFile(g.config.configMetaFile, metaBody); err != nil {
		return err
	}
	if _, err := g.syncStartupConfigWithStage(ctx, []byte(effective), nil, true); err != nil {
		restoreFileSnapshot(g.config.configMetaFile, previousMeta, previousMetaErr == nil)
		return err
	}
	state.Current = nil
	return nil
}

// reconcileDisabledDefaultProfile 修复旧版本遗留状态：默认订阅已停用但仍是当前配置，
// 启动时自动切换到空白配置，保证代理节点页不再显示其节点与代理组。
func (g *gateway) reconcileDisabledDefaultProfile(ctx context.Context) {
	g.profileMu.Lock()
	defer g.profileMu.Unlock()
	state, err := g.readProfiles()
	if err != nil || state.Current == nil || *state.Current != defaultProfileID {
		return
	}
	item := findProfile(&state, defaultProfileID)
	if item == nil || !item.Disabled {
		return
	}
	if err := g.deactivateProfileLocked(ctx, &state, defaultProfileID); err != nil {
		log.Printf("停用默认订阅后清理运行配置失败: %v", err)
		return
	}
	if err := g.writeProfiles(state); err != nil {
		log.Printf("保存停用默认订阅状态失败: %v", err)
	}
}

func (g *gateway) scheduleDefaultProfileReapplyLocked(state *profileState) bool {
	if g.config.privilegedSocket == "" || g.config.profileDir == "" {
		return false
	}
	if state == nil {
		loaded, err := g.readProfiles()
		if err != nil {
			return false
		}
		state = &loaded
	}
	if state.Current == nil || *state.Current != defaultProfileID {
		return false
	}
	item := findProfile(state, defaultProfileID)
	if item == nil || item.Disabled {
		return false
	}
	if !g.defaultProfileKeywordsPendingApply() {
		return false
	}
	g.startProfileJobLocked(item.ID, "activate")
	return true
}

// reconcileDefaultProfileKeywords runs once at startup so upgrades from
// versions that synced keywords without re-applying still refresh the runtime
// config automatically.
func (g *gateway) reconcileDefaultProfileKeywords(ctx context.Context) {
	manifest := g.resolveDefaultSubscription(ctx)
	g.profileMu.Lock()
	defer g.profileMu.Unlock()
	g.syncDefaultProfileKeywords(manifest)
	g.scheduleDefaultProfileReapplyLocked(nil)
}

// syncDefaultProfileKeywords applies the manifest keyword lists to the managed
// default profile's proxies extension the first time they change, preserving
// any manual prepend/append/delete entries and later local edits.
func (g *gateway) syncDefaultProfileKeywords(manifest DefaultSubscription) bool {
	if g.config.profileDir == "" {
		return false
	}
	signature := keywordListSignature(manifest.Include, manifest.Exclude)
	syncFile := g.defaultProfileExtensionsPath("keywords.json")
	extPath := g.defaultProfileExtensionsPath("proxies.yaml")
	if raw, err := os.ReadFile(syncFile); err == nil && strings.TrimSpace(string(raw)) == signature {
		if _, extErr := os.Stat(extPath); extErr == nil {
			return false
		}
	}
	extension := configyaml.SequenceExtension{}
	if raw, err := os.ReadFile(extPath); err == nil {
		if yaml.Unmarshal(raw, &extension) != nil {
			extension = configyaml.SequenceExtension{}
		}
	}
	extension.FindProcessMode = ""
	extension.Include = append([]string{}, manifest.Include...)
	extension.Exclude = append([]string{}, manifest.Exclude...)
	if extension.Prepend == nil {
		extension.Prepend = []any{}
	}
	if extension.Append == nil {
		extension.Append = []any{}
	}
	if extension.Delete == nil {
		extension.Delete = []string{}
	}
	content, err := yaml.Marshal(extension)
	if err != nil {
		return false
	}
	if err := writeAtomicFile(extPath, content); err != nil {
		return false
	}
	_ = writeAtomicFile(syncFile, []byte(signature))
	return true
}
