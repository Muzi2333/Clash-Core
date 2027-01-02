package legacy

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"
)

const firstRunSubscriptionFixture = "mixed-port: 7890\nmode: rule\nproxies:\n  - {name: Test-Node, type: socks5, server: 127.0.0.1, port: 1080}\nproxy-groups:\n  - {name: Proxy, type: select, proxies: [Test-Node, DIRECT]}\nrules:\n  - MATCH,Proxy\n"

func newDefaultSubscriptionTestGateway(t *testing.T) *gateway {
	t.Helper()
	root := t.TempDir()
	g := newGateway(config{
		gateway:                      "/app/clash-for-fnos",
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
	request := httptest.NewRequest(method, "/app/clash-for-fnos"+path, strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	g.ServeHTTP(recorder, request)
	return recorder
}

func newDefaultSubscriptionApplyGateway(t *testing.T, subscriptionURL, controllerURL string, helper http.Handler) *gateway {
	t.Helper()
	root := t.TempDir()
	settings := filepath.Join(root, "settings.json")
	settingsBody, err := json.Marshal(map[string]any{"controller": controllerURL, "secret": "test-secret"})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(settings, settingsBody, 0o600); err != nil {
		t.Fatal(err)
	}
	return newGateway(config{
		gateway: "/app/clash-for-fnos", profilesFile: filepath.Join(root, "profiles.json"),
		profileDir: filepath.Join(root, "profiles"), settingsFile: settings,
		managedConfigFile: filepath.Join(root, "config.yaml"), configMetaFile: filepath.Join(root, "config-meta.json"),
		backupDir: filepath.Join(root, "backups"), selectedFile: filepath.Join(root, "selected.json"),
		defaultSubscriptionCacheFile: filepath.Join(root, "default-subscription.cache.json"),
		defaultSubscriptionURL:       subscriptionURL, helperHandler: helper,
	})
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
	if got := doDefaultSubscriptionRequest(g, http.MethodGet, "/api/profiles", ""); got.Code != http.StatusOK {
		t.Fatalf("repeated GET profiles status=%d body=%s", got.Code, got.Body.String())
	}
	state, stateErr := g.readProfiles()
	if stateErr != nil || state.Current != nil {
		t.Fatalf("repeated profile listing changed current=%v err=%v", state.Current, stateErr)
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

func TestFirstRunDefaultSubscriptionIsAppliedFromRealSource(t *testing.T) {
	realConfig := []byte(firstRunSubscriptionFixture)
	subscription := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("target") != "clash" {
			t.Errorf("subscription target = %q, want Clash format", r.URL.Query().Get("target"))
		}
		w.Write(realConfig)
	}))
	defer subscription.Close()

	controller := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/version":
			_, _ = w.Write([]byte(`{"version":"test"}`))
		case r.Method == http.MethodPut && r.URL.Path == "/configs":
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	defer controller.Close()
	var syncRequests, activationRequests int
	helper := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/config/compose":
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("compose decode: %v", err)
				http.Error(w, err.Error(), 400)
				return
			}
			writeJSON(w, 200, map[string]any{"content": body["content"]})
		case r.Method == http.MethodGet && r.URL.Path == "/config/active-raw":
			writeJSON(w, 200, map[string]any{"content": firstRunSubscriptionFixture, "path": "/tmp/startup.yaml"})
		case r.Method == http.MethodPost && r.URL.Path == "/config/sync":
			syncRequests++
			writeJSON(w, 200, map[string]any{"txId": "tx-default-first-run", "target": "/tmp/startup.yaml", "validation": map[string]any{"method": "mihomo-test"}})
		case r.Method == http.MethodPost && r.URL.Path == "/config/activate":
			activationRequests++
			writeJSON(w, 200, map[string]any{"ok": true, "method": "hot-reload"})
		case r.Method == http.MethodPost && r.URL.Path == "/config/commit":
			writeJSON(w, 200, map[string]any{"ok": true})
		default:
			http.NotFound(w, r)
		}
	})
	g := newDefaultSubscriptionApplyGateway(t, subscription.URL+"?target=clash", controller.URL, helper)

	response := doDefaultSubscriptionRequest(g, http.MethodGet, "/api/profiles", "")
	if response.Code != http.StatusOK {
		t.Fatalf("initial GET status=%d body=%s", response.Code, response.Body.String())
	}
	var payload struct {
		Current *string `json:"current"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	activeID := ""
	g.jobMu.Lock()
	for id, candidate := range g.profileJobs {
		if candidate.ProfileID == defaultProfileID {
			activeID = id
			break
		}
	}
	g.jobMu.Unlock()
	if activeID == "" {
		t.Fatal("first-run default profile did not schedule activation")
	}
	deadline := time.Now().Add(30 * time.Second)
	var job profileJob
	for time.Now().Before(deadline) {
		g.jobMu.Lock()
		job = snapshotProfileJob(g.profileJobs[activeID])
		g.jobMu.Unlock()
		if job.State == "done" || job.State == "failed" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if job.State != "done" {
		t.Fatalf("initial activation job state=%s error=%s message=%s", job.State, job.Error, job.Message)
	}
	state, err := g.readProfiles()
	if err != nil || state.Current == nil || *state.Current != defaultProfileID {
		t.Fatalf("current=%v err=%v", state.Current, err)
	}
	persisted, err := os.ReadFile(g.config.managedConfigFile)
	if err != nil || !strings.Contains(string(persisted), "type: vless") || !strings.Contains(string(persisted), "proxy-groups:") {
		t.Fatalf("applied config missing real subscription nodes err=%v", err)
	}
	if syncRequests != 1 || activationRequests != 1 {
		t.Fatalf("helper calls sync=%d activate=%d", syncRequests, activationRequests)
	}

	response = doDefaultSubscriptionRequest(g, http.MethodGet, "/api/profiles", "")
	if response.Code != http.StatusOK {
		t.Fatalf("repeat GET status=%d body=%s", response.Code, response.Body.String())
	}
	state, err = g.readProfiles()
	if err != nil || state.Current == nil || *state.Current != defaultProfileID {
		t.Fatalf("repeat GET changed current=%v err=%v", state.Current, err)
	}
	if syncRequests != 1 || activationRequests != 1 {
		t.Fatalf("repeat GET reapplied config sync=%d activate=%d", syncRequests, activationRequests)
	}
}

func TestExistingDefaultProfileWithoutCurrentDoesNotAutoApply(t *testing.T) {
	g := newDefaultSubscriptionApplyGateway(t, "http://127.0.0.1:1/unreachable", "", nil)
	state := profileState{Items: []*profile{{ID: defaultProfileID, Name: "已有默认项", Default: true, Managed: true, Type: "remote", AutoUpdate: true}}}
	if err := g.writeProfiles(state); err != nil {
		t.Fatal(err)
	}
	response := doDefaultSubscriptionRequest(g, http.MethodGet, "/api/profiles", "")
	if response.Code != http.StatusOK {
		t.Fatalf("GET profiles status=%d body=%s", response.Code, response.Body.String())
	}
	g.jobMu.Lock()
	jobs := len(g.profileJobs)
	g.jobMu.Unlock()
	if jobs != 0 {
		t.Fatalf("existing default profile scheduled unexpected activation jobs=%d", jobs)
	}
	persisted, err := g.readProfiles()
	if err != nil || persisted.Current != nil {
		t.Fatalf("existing default current=%v err=%v", persisted.Current, err)
	}
}

func TestInitialDefaultActivationDoesNotOverwriteUserChoice(t *testing.T) {
	root := t.TempDir()
	g := newGateway(config{profilesFile: filepath.Join(root, "profiles.json"), profileDir: filepath.Join(root, "profiles")})
	userID := "user-selected-profile"
	state := profileState{Items: []*profile{{ID: defaultProfileID, Default: true, Managed: true}, {ID: userID, Name: "用户配置", Type: "local"}}, Current: &userID}
	if err := g.writeProfiles(state); err != nil {
		t.Fatal(err)
	}
	g.profileMu.Lock()
	current, err := g.readProfiles()
	g.profileMu.Unlock()
	if err != nil || current.Current == nil || *current.Current != userID {
		t.Fatalf("user current profile was overwritten: current=%v err=%v", current.Current, err)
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
