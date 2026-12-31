package legacy

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestFetchDefaultSubscriptionValidatesAndCopiesManifest(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Accept") != "application/json" {
			t.Errorf("missing Accept header")
		}
		_, _ = w.Write([]byte(`{"name":"Default","url":"https://example.com/sub","include":["A"],"exclude":["B"]}`))
	}))
	defer server.Close()
	value, err := fetchDefaultSubscription(context.Background(), server.URL)
	if err != nil {
		t.Fatal(err)
	}
	if value.Name != "Default" || value.URL != "https://example.com/sub" || len(value.Include) != 1 || value.Include[0] != "A" || len(value.Exclude) != 1 || value.Exclude[0] != "B" {
		t.Fatalf("unexpected manifest: %#v", value)
	}
	value.Include[0] = "changed"
	if len(builtInDefaultSubscription.Include) > 0 && builtInDefaultSubscription.Include[0] == "changed" {
		t.Fatal("manifest leaked mutable include list")
	}
}

func TestFetchDefaultSubscriptionAcceptsLegacyWhitelistFormat(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"name":"Legacy","url":"https://example.com/sub","whitelist":["A"],"blacklist":["B"]}`))
	}))
	defer server.Close()
	value, err := fetchDefaultSubscription(context.Background(), server.URL)
	if err != nil {
		t.Fatal(err)
	}
	if len(value.Include) != 1 || value.Include[0] != "A" || len(value.Exclude) != 1 || value.Exclude[0] != "B" {
		t.Fatalf("legacy keywords not normalized: %#v", value)
	}
}

func TestFetchDefaultSubscriptionRejectsInvalidManifest(t *testing.T) {
	for _, body := range []string{`{"name":"","url":"https://example.com"}`, `{"name":"bad","url":"file:///tmp/sub"}`, `{"name":"bad","url":"https://example.com","exclude":[""]}`, `{"name":"bad","url":"https://example.com","blacklist":[""]}`} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(body)) }))
		_, err := fetchDefaultSubscription(context.Background(), server.URL)
		server.Close()
		if err == nil {
			t.Fatalf("accepted invalid manifest %s", body)
		}
	}
}

func TestDefaultSubscriptionCacheSeedsAndPreservesLastGoodValue(t *testing.T) {
	root := t.TempDir()
	cacheFile := filepath.Join(root, "default-subscription.cache.json")
	g := newGateway(config{
		profilesFile:                 filepath.Join(root, "profiles.json"),
		profileDir:                   filepath.Join(root, "profiles"),
		defaultSubscriptionCacheFile: cacheFile,
		defaultSubscriptionURL:       "http://127.0.0.1:1/unreachable",
	})
	value := g.resolveDefaultSubscription(context.Background())
	waitDefaultSubscriptionRefresh(t, g)
	if value.Name != builtInDefaultSubscription.Name || len(value.Exclude) == 0 {
		t.Fatalf("expected bundled seed, got %#v", value)
	}
	if _, err := os.Stat(cacheFile); err != nil {
		t.Fatalf("seed cache not written: %v", err)
	}
	// A corrupt cache must fall back to the seed instead of failing the page.
	if err := os.WriteFile(cacheFile, []byte("{broken"), 0o644); err != nil {
		t.Fatal(err)
	}
	g2 := newGateway(config{profilesFile: filepath.Join(root, "profiles.json"), profileDir: filepath.Join(root, "profiles"), defaultSubscriptionCacheFile: cacheFile, defaultSubscriptionURL: "http://127.0.0.1:1/unreachable"})
	value = g2.resolveDefaultSubscription(context.Background())
	waitDefaultSubscriptionRefresh(t, g2)
	if value.Name != builtInDefaultSubscription.Name {
		t.Fatalf("corrupt cache should fall back to seed, got %#v", value)
	}
}

func waitDefaultSubscriptionRefresh(t *testing.T, g *gateway) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		g.defaultSubscription.mu.Lock()
		busy := g.defaultSubscription.refreshing
		g.defaultSubscription.mu.Unlock()
		if !busy {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("background default subscription refresh did not finish")
}

func TestSyncDefaultProfileKeywordsWritesProxiesExtensionOnce(t *testing.T) {
	root := t.TempDir()
	profileDir := filepath.Join(root, "profiles")
	g := newGateway(config{profilesFile: filepath.Join(root, "profiles.json"), profileDir: profileDir})
	manifest := DefaultSubscription{Name: "Default", URL: "https://example.com/sub", Include: []string{"A"}, Exclude: []string{"B"}}
	g.syncDefaultProfileKeywords(manifest)

	extPath := filepath.Join(profileDir, defaultProfileID+".proxies.yaml")
	raw, err := os.ReadFile(extPath)
	if err != nil {
		t.Fatal(err)
	}
	extensions, err := g.readProfileExtensions(defaultProfileID)
	if err != nil || len(extensions["proxies"]) == 0 {
		t.Fatalf("proxies extension missing: %v", err)
	}
	if !containsAll(string(raw), []string{"include:", "- A", "exclude:", "- B"}) {
		t.Fatalf("keywords not written to proxies extension: %s", raw)
	}
	// A local edit must survive syncs as long as the manifest keywords stay the same.
	edited := []byte("prepend: []\nappend: []\ndelete: []\ninclude:\n  - A\n  - LocalEdit\nexclude:\n  - B\n")
	if err := os.WriteFile(extPath, edited, 0o644); err != nil {
		t.Fatal(err)
	}
	g.syncDefaultProfileKeywords(manifest)
	after, _ := os.ReadFile(extPath)
	if string(after) != string(edited) {
		t.Fatalf("unchanged manifest must not overwrite local edits: %s", after)
	}
	// Changing the manifest keywords applies the new list.
	manifest.Exclude = []string{"B", "C"}
	g.syncDefaultProfileKeywords(manifest)
	after, _ = os.ReadFile(extPath)
	if !containsAll(string(after), []string{"- B", "- C"}) {
		t.Fatalf("changed manifest was not applied: %s", after)
	}
}

func containsAll(text string, parts []string) bool {
	for _, part := range parts {
		if !strings.Contains(text, part) {
			return false
		}
	}
	return true
}

func TestDefaultProfileKeywordsPendingApplyTracksAppliedSignature(t *testing.T) {
	root := t.TempDir()
	g := newGateway(config{profilesFile: filepath.Join(root, "profiles.json"), profileDir: filepath.Join(root, "profiles")})
	manifest := DefaultSubscription{Name: "Default", URL: "https://example.com/sub", Include: []string{"A"}, Exclude: []string{"B"}}
	g.syncDefaultProfileKeywords(manifest)
	if !g.defaultProfileKeywordsPendingApply() {
		t.Fatal("new keywords should require applying the active profile")
	}
	g.recordDefaultProfileKeywordsApplied()
	if g.defaultProfileKeywordsPendingApply() {
		t.Fatal("recorded keyword signature must clear pending re-apply")
	}
	manifest.Exclude = []string{"B", "C"}
	g.syncDefaultProfileKeywords(manifest)
	if !g.defaultProfileKeywordsPendingApply() {
		t.Fatal("changed manifest keywords must trigger another apply")
	}
}
