package legacy

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func newDefaultSubscriptionTestGateway(t *testing.T) *gateway {
	t.Helper()
	root := t.TempDir()
	g := newGateway(config{
		profilesFile:                 filepath.Join(root, "profiles.json"),
		profileDir:                   filepath.Join(root, "profiles"),
		defaultSubscriptionCacheFile: filepath.Join(root, "default-subscription.cache.json"),
		defaultSubscriptionURL:       "http://127.0.0.1:1/unreachable",
	})
	t.Cleanup(func() { waitDefaultSubscriptionRefresh(t, g) })
	return g
}

func doDefaultSubscriptionRequest(g *gateway, method, path, body string) *httptest.ResponseRecorder {
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(method, path, strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	g.ServeHTTP(recorder, request)
	return recorder
}

func TestDefaultSubscriptionIsCreatedAndCannotBeModifiedOrDeleted(t *testing.T) {
	g := newDefaultSubscriptionTestGateway(t)

	response := doDefaultSubscriptionRequest(g, http.MethodGet, "/api/profiles", "")
	if response.Code != http.StatusOK {
		t.Fatalf("GET profiles status=%d body=%s", response.Code, response.Body.String())
	}
	var payload struct {
		Items []map[string]any `json:"items"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if len(payload.Items) != 1 || payload.Items[0]["id"] != "clash-default-subscription" || payload.Items[0]["managed"] != true || payload.Items[0]["enabled"] != true {
		t.Fatalf("default item = %#v", payload.Items)
	}

	id := "clash-default-subscription"
	if got := doDefaultSubscriptionRequest(g, http.MethodPatch, "/api/profiles/"+id, `{"name":"changed"}`); got.Code != http.StatusForbidden {
		t.Fatalf("rename status=%d body=%s", got.Code, got.Body.String())
	}
	if got := doDefaultSubscriptionRequest(g, http.MethodDelete, "/api/profiles/"+id, ""); got.Code != http.StatusForbidden {
		t.Fatalf("delete status=%d body=%s", got.Code, got.Body.String())
	}
	if got := doDefaultSubscriptionRequest(g, http.MethodPatch, "/api/profiles/"+id, `{"enabled":false}`); got.Code != http.StatusOK {
		t.Fatalf("disable status=%d body=%s", got.Code, got.Body.String())
	}

	response = doDefaultSubscriptionRequest(g, http.MethodGet, "/api/profiles", "")
	payload.Items = nil
	if err := json.Unmarshal(response.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if len(payload.Items) != 1 || payload.Items[0]["enabled"] != false {
		t.Fatalf("disabled item = %#v", payload.Items)
	}
	if got := doDefaultSubscriptionRequest(g, http.MethodPost, "/api/profiles/"+id+"/update", ""); got.Code != http.StatusConflict {
		t.Fatalf("disabled default update status=%d body=%s", got.Code, got.Body.String())
	}
	if got := doDefaultSubscriptionRequest(g, http.MethodPost, "/api/profiles/"+id+"/activate", ""); got.Code != http.StatusConflict {
		t.Fatalf("disabled default activate status=%d body=%s", got.Code, got.Body.String())
	}
}

func TestDefaultSubscriptionKeywordsReachSequenceEditor(t *testing.T) {
	g := newDefaultSubscriptionTestGateway(t)
	if got := doDefaultSubscriptionRequest(g, http.MethodGet, "/api/profiles", ""); got.Code != http.StatusOK {
		t.Fatalf("GET profiles status=%d body=%s", got.Code, got.Body.String())
	}
	got := doDefaultSubscriptionRequest(g, http.MethodGet, "/api/profiles/"+defaultProfileID+"/extensions/proxies/editor", "")
	if got.Code != http.StatusOK {
		t.Fatalf("proxies editor status=%d body=%s", got.Code, got.Body.String())
	}
	var payload struct {
		Sequences map[string]string `json:"sequences"`
	}
	if err := json.Unmarshal(got.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	proxies := payload.Sequences["proxies"]
	if !strings.Contains(proxies, "exclude:") || !strings.Contains(proxies, "三网推荐") {
		t.Fatalf("default keywords missing from proxies editor data: %s", proxies)
	}
}

func TestEmptyActiveProfileConfigIsValidYAML(t *testing.T) {
	var doc struct {
		Mode        string   `yaml:"mode"`
		Proxies     []any    `yaml:"proxies"`
		ProxyGroups []any    `yaml:"proxy-groups"`
		Rules       []string `yaml:"rules"`
	}
	if err := yaml.Unmarshal([]byte(emptyActiveProfileConfig), &doc); err != nil {
		t.Fatalf("empty active profile config is not valid YAML: %v\n%s", err, emptyActiveProfileConfig)
	}
	if doc.Mode != "rule" || len(doc.Proxies) != 0 || len(doc.ProxyGroups) != 0 || len(doc.Rules) != 1 || doc.Rules[0] != "MATCH,DIRECT" {
		t.Fatalf("unexpected empty active profile config: %+v", doc)
	}
}
