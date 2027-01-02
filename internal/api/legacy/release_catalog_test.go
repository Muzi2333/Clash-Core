package legacy

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestClassifyClashAppAssetIgnoresAuxiliaryFiles(t *testing.T) {
	cases := map[string]string{
		"Clash-Setup-0.1.1-win-x64.exe":   "windows-x64",
		"Clash-Setup-0.1.1-win-arm64.exe": "windows-arm64",
		"Clash-for-Android-arm64.apk":     "android-arm64",
		"Clash-for-Android-0.1.9.aab":     "android-arm64",
		"clash-android-arm64.AAB":         "android-arm64",
		"Clash-for-fnos-1.0-x86_64.fpk":   "fnos-x64",
		"Clash-for-fnos-1.0-arm64.fpk":    "fnos-arm64",
		"Clash-for-fnos-1.0-all.fpk":      "fnos-all",
		"Clash-1.0-linux-x64.AppImage":    "linux-x64",
		"Clash-1.0-linux-arm64.AppImage":  "linux-arm64",
	}
	for name, want := range cases {
		got, ok := classifyClashAppAsset(name)
		if !ok || got != want {
			t.Fatalf("classify(%q) = %q, %v; want %q", name, got, ok, want)
		}
	}
	for _, name := range []string{"Clash-Setup-0.1.1-win-x64.exe.sig", "Clash-Setup-0.1.1-win-x64.exe.sha256", "latest.json", "SHA256SUMS.txt"} {
		if got, ok := classifyClashAppAsset(name); ok {
			t.Fatalf("auxiliary file %q should be ignored, got %q", name, got)
		}
	}
}

func TestBuildReleaseCatalogItemsPinsCurrentAndPicksNewestStable(t *testing.T) {
	releases := []githubReleaseEntry{
		{TagName: "v0.2.0-dev.1", Prerelease: true, Body: "dev notes", Assets: []githubAsset{{Name: "Clash-Setup-0.2.0-dev.1-win-x64.exe", Size: 1}}},
		{TagName: "v0.1.2", Body: "windows fix", HTMLURL: "https://example.test/releases/v0.1.2", PublishedAt: "2026-12-31T00:00:00Z", Assets: []githubAsset{
			{Name: "Clash-Setup-0.1.2-win-x64.exe", BrowserDownloadURL: "https://example.test/win.exe", Size: 2},
			{Name: "Clash-Setup-0.1.2-win-x64.exe.sig"},
		}},
		{TagName: "v0.1.1", Body: "old windows", Assets: []githubAsset{{Name: "Clash-Setup-0.1.1-win-x64.exe", Size: 3}}},
		{TagName: "v0.1.0", Body: "first release", Assets: []githubAsset{
			{Name: "Clash-for-fnos-1.0-x86_64.fpk", Size: 4},
			{Name: "Clash-for-Android-arm64.apk", Size: 5},
		}},
	}
	currentID, items := buildReleaseCatalogItems(releases, "windows", "amd64")
	if currentID != "windows-x64" {
		t.Fatalf("currentID = %q", currentID)
	}
	if len(items) < 3 {
		t.Fatalf("expected current + other resources, got %#v", items)
	}
	if !items[0].Current || items[0].ID != "windows-x64" || items[0].Tag != "v0.1.2" || items[0].Version != "0.1.2" || items[0].Changelog != "windows fix" {
		t.Fatalf("current row unexpected: %#v", items[0])
	}
	if items[0].Asset == nil || items[0].Asset.Name != "Clash-Setup-0.1.2-win-x64.exe" {
		t.Fatalf("current asset unexpected: %#v", items[0].Asset)
	}
	seen := map[string]releaseCatalogItem{}
	for _, item := range items {
		if item.Current {
			continue
		}
		seen[item.ID] = item
	}
	if seen["fnos-x64"].Tag != "v0.1.0" || seen["android-arm64"].Tag != "v0.1.0" {
		t.Fatalf("other resources unexpected: %#v", seen)
	}
	if _, exists := seen["windows-arm64"]; exists {
		t.Fatalf("resource without any asset must not be listed: %#v", seen)
	}
	// A platform with no matching asset still gets a pinned current row.
	_, macItems := buildReleaseCatalogItems(releases, "macos", "arm64")
	if len(macItems) == 0 || !macItems[0].Current || macItems[0].ID != "macos-arm64" || macItems[0].Version != "" {
		t.Fatalf("synthesized current row unexpected: %#v", macItems)
	}
}

func TestReleaseCatalogSnapshotSeedsAndReadsCache(t *testing.T) {
	root := t.TempDir()
	cacheFile := filepath.Join(root, "release-cache.json")
	g := newGateway(config{platform: "windows", profilesFile: filepath.Join(root, "profiles.json"), profileDir: filepath.Join(root, "profiles"), releaseCacheFile: cacheFile})
	seed := g.releaseCatalogSnapshot()
	if seed.Source != "seed" || !seed.Stale || seed.FetchedAt != 0 || seed.CurrentID != "windows-x64" {
		t.Fatalf("unexpected seed: %#v", seed)
	}
	if len(seed.Items) == 0 || !seed.Items[0].Current {
		t.Fatalf("seed must contain pinned current item: %#v", seed.Items)
	}
	if _, err := os.Stat(cacheFile); err != nil {
		t.Fatalf("seed cache not written: %v", err)
	}
	// A valid cache file is served directly without network access.
	cached := releaseCatalogSnapshot{SchemaVersion: releaseCatalogSchema, Repo: clashAppRepo, FetchedAt: 4102444800000, Source: "live", CurrentID: "windows-x64", Items: []releaseCatalogItem{{ID: "windows-x64", Current: true, Version: "9.9.9"}}}
	raw, _ := json.Marshal(cached)
	if err := os.WriteFile(cacheFile, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	got := g.releaseCatalogSnapshot()
	if got.CurrentID != "windows-x64" || len(got.Items) != 1 || got.Items[0].Version != "9.9.9" || got.Source != "cache" || got.Stale {
		t.Fatalf("unexpected cached snapshot: %#v", got)
	}
}
