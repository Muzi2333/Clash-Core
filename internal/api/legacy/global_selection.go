package legacy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Muzi2333/clash-core/internal/mihomo"
)

type manualSelectionState map[string]string

// hideGlobalInRuleMode is deliberately conservative: only the active profile's
// subscription metadata opts this UI behavior in. It never edits Mihomo config.
func (g *gateway) hideGlobalInRuleMode() bool {
	if _, err := os.Stat(g.config.managedConfigFile); err != nil {
		return false
	}
	metaBody, err := os.ReadFile(g.config.configMetaFile)
	if err != nil {
		return false
	}
	var meta struct {
		Source   string `json:"source"`
		SourceID string `json:"sourceId"`
		Active   *bool  `json:"active"`
	}
	if json.Unmarshal(metaBody, &meta) != nil || meta.Source != "profile" || meta.SourceID == "" || meta.Active != nil && !*meta.Active {
		return false
	}
	state, err := g.readProfiles()
	if err != nil {
		return false
	}
	for _, item := range state.Items {
		if item != nil && item.ID == meta.SourceID && state.Current != nil && *state.Current == item.ID && strings.TrimSpace(item.URL) != "" {
			return true
		}
	}
	return false
}

func (g *gateway) manualSelection(group string) (string, bool) {
	if g.config.manualSelectionsFile == "" {
		return "", false
	}
	body, err := os.ReadFile(g.config.manualSelectionsFile)
	if err != nil {
		return "", false
	}
	var state manualSelectionState
	if json.Unmarshal(body, &state) != nil {
		return "", false
	}
	value, ok := state[group]
	return value, ok && strings.TrimSpace(value) != ""
}

func (g *gateway) saveManualSelection(group, name string) error {
	if g.config.manualSelectionsFile == "" {
		return nil
	}
	g.manualSelectionMu.Lock()
	defer g.manualSelectionMu.Unlock()
	state := manualSelectionState{}
	if body, err := os.ReadFile(g.config.manualSelectionsFile); err == nil {
		_ = json.Unmarshal(body, &state)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	state[group] = name
	body, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(g.config.manualSelectionsFile), 0o700); err != nil {
		return err
	}
	return writeAtomicFile(g.config.manualSelectionsFile, body)
}

func (g *gateway) chooseGlobalNode(ctx context.Context, client *mihomo.Client) error {
	payload, err := mihomoJSON(ctx, client, "/proxies")
	if err != nil {
		return err
	}
	proxies, _ := payload["proxies"].(map[string]any)
	global, _ := proxies["GLOBAL"].(map[string]any)
	if global == nil {
		return nil
	}
	current, _ := global["now"].(string)
	if current != "DIRECT" {
		if manual, ok := g.manualSelection("GLOBAL"); ok && manual == current {
			return nil
		}
	}
	all, _ := global["all"].([]any)
	candidates := make([]string, 0, len(all))
	for _, raw := range all {
		name := fmt.Sprint(raw)
		if name == "" || strings.EqualFold(name, "DIRECT") || strings.EqualFold(name, "REJECT") || strings.EqualFold(name, "REJECT-DROP") || strings.EqualFold(name, "PASS") {
			continue
		}
		proxy, ok := proxies[name].(map[string]any)
		if !ok {
			continue
		}
		typ := strings.ToLower(fmt.Sprint(proxy["type"]))
		if typ == "direct" || typ == "reject" || typ == "reject-drop" || typ == "pass" {
			continue
		}
		candidates = append(candidates, name)
	}
	if len(candidates) == 0 {
		return errors.New("GLOBAL 中没有可用的代理节点")
	}
	chosen := ""
	bestDelay := 0
	for _, name := range candidates {
		proxy, _ := proxies[name].(map[string]any)
		history, _ := proxy["history"].([]any)
		for _, raw := range history {
			item, _ := raw.(map[string]any)
			delay, _ := item["延迟"].(float64)
			if delay <= 0 {
				delay, _ = item["delay"].(float64)
			}
			if delay > 0 && (bestDelay == 0 || int(delay) < bestDelay) {
				chosen, bestDelay = name, int(delay)
			}
		}
	}
	g.delayMu.RLock()
	for _, name := range candidates {
		for _, result := range g.delayResults {
			if result.Name == name && result.Group == "GLOBAL" && result.State == "done" && result.Delay > 0 && (chosen == "" || result.Delay < selectedDelay(g.delayResults, chosen)) {
				chosen = name
			}
		}
	}
	g.delayMu.RUnlock()
	if chosen == "" {
		chosen = candidates[0]
	}
	requestBody, _ := json.Marshal(map[string]string{"name": chosen})
	if err := mihomoRequest(ctx, client, http.MethodPut, "/proxies/"+url.PathEscape("GLOBAL"), strings.NewReader(string(requestBody)), 12*time.Second); err != nil {
		return err
	}
	verified, err := mihomoJSON(ctx, client, "/proxies")
	if err != nil {
		return err
	}
	groups, _ := verified["proxies"].(map[string]any)
	updated, _ := groups["GLOBAL"].(map[string]any)
	if updated == nil || updated["now"] != chosen {
		return errors.New("GLOBAL 节点选择未能确认")
	}
	settings, err := client.LoadSettings()
	if err == nil && settings.PersistSelections {
		if err := g.saveSelection("GLOBAL", chosen); err != nil {
			return err
		}
	}
	return nil
}

func selectedDelay(results map[string]delayBatchResult, name string) int {
	best := 0
	for _, result := range results {
		if result.Name == name && result.Group == "GLOBAL" && result.State == "done" && result.Delay > 0 && (best == 0 || result.Delay < best) {
			best = result.Delay
		}
	}
	return best
}
