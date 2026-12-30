package legacy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// DefaultSubscription is managed by the application and cannot be deleted or
// retargeted by clients. Keyword rules are refreshed from the public manifest.
type DefaultSubscription struct {
	Name      string   `json:"name"`
	URL       string   `json:"url"`
	Whitelist []string `json:"whitelist"`
	Blacklist []string `json:"blacklist"`
	UpdatedAt string   `json:"updated_at"`
}

const defaultSubscriptionManifestURL = "https://raw.githubusercontent.com/Muzi2333/Clash-App/main/default-subscription.json"

var builtInDefaultSubscription = DefaultSubscription{
	Name:      "赔钱机场",
	URL:       "https://dasho.pqjc.site/api/v1/pq/cdc9b46f88518bb07d25b2847db94d80",
	Whitelist: []string{},
	Blacklist: []string{"三网推荐", "避免晚高峰", "AWS", "高速专线", "："},
	UpdatedAt: "2026-12-22",
}

type defaultSubscriptionStore struct {
	value   DefaultSubscription
	checked time.Time
}

func cloneDefaultSubscription(value DefaultSubscription) DefaultSubscription {
	value.Whitelist = append([]string{}, value.Whitelist...)
	value.Blacklist = append([]string{}, value.Blacklist...)
	return value
}

func validDefaultSubscription(value DefaultSubscription) bool {
	parsed, err := url.Parse(strings.TrimSpace(value.URL))
	if err != nil || parsed.Host == "" || (parsed.Scheme != "https" && parsed.Scheme != "http") || strings.TrimSpace(value.Name) == "" {
		return false
	}
	for _, list := range [][]string{value.Whitelist, value.Blacklist} {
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
		if len(via) > 5 || req.URL.Scheme != "https" {
			return errors.New("默认订阅配置重定向不安全")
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
	if !validDefaultSubscription(value) {
		return DefaultSubscription{}, errors.New("默认订阅配置内容无效")
	}
	return cloneDefaultSubscription(value), nil
}

func (g *gateway) resolveDefaultSubscription(ctx context.Context) DefaultSubscription {
	if g.defaultSubscription.value.Name != "" && time.Since(g.defaultSubscription.checked) < 10*time.Minute {
		return cloneDefaultSubscription(g.defaultSubscription.value)
	}
	value, err := fetchDefaultSubscription(ctx, defaultSubscriptionManifestURL)
	if err != nil {
		if g.defaultSubscription.value.Name != "" {
			return cloneDefaultSubscription(g.defaultSubscription.value)
		}
		return cloneDefaultSubscription(builtInDefaultSubscription)
	}
	g.defaultSubscription.value, g.defaultSubscription.checked = value, time.Now()
	return cloneDefaultSubscription(value)
}
