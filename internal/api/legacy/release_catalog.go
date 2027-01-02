package legacy

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"runtime"
	"strconv"
	"strings"
	"time"
)

const (
	clashAppRepo           = "Muzixy/Clash-App"
	clashAppRepoURL        = "https://github.com/Muzixy/Clash-App"
	releaseCatalogSchema   = 1
	releaseCatalogTTL      = 6 * time.Hour
	releaseCatalogTimeout  = 12 * time.Second
	releaseCatalogPerPage  = 30
	releaseCatalogBodyCap  = 64 << 10
	releaseCatalogCacheCap = 256 << 10
)

type releaseCatalogAsset struct {
	Name string `json:"name"`
	URL  string `json:"url"`
	Size int64  `json:"size"`
}

type releaseCatalogItem struct {
	ID          string               `json:"id"`
	Name        string               `json:"name"`
	Badge       string               `json:"badge"`
	Platform    string               `json:"platform"`
	Arch        string               `json:"arch"`
	Current     bool                 `json:"current"`
	Version     string               `json:"version,omitempty"`
	Tag         string               `json:"tag,omitempty"`
	Changelog   string               `json:"changelog,omitempty"`
	PublishedAt string               `json:"publishedAt,omitempty"`
	ReleaseURL  string               `json:"releaseUrl,omitempty"`
	GitHubURL   string               `json:"githubUrl"`
	Asset       *releaseCatalogAsset `json:"asset,omitempty"`
}

type releaseCatalogSnapshot struct {
	SchemaVersion int                  `json:"schemaVersion"`
	Repo          string               `json:"repo"`
	FetchedAt     int64                `json:"fetchedAt"`
	Stale         bool                 `json:"stale"`
	Source        string               `json:"source"`
	CurrentID     string               `json:"currentId"`
	Items         []releaseCatalogItem `json:"items"`
}

type releaseResourceDef struct {
	ID       string
	Name     string
	Badge    string
	Platform string
	Arch     string
}

// clashAppResourceDefs is the ordered catalog of Clash-App platform builds.
// Only resources present in a stable GitHub Release are rendered, plus the
// current client which is always pinned first.
var clashAppResourceDefs = []releaseResourceDef{
	{"windows-x64", "Clash for Windows", "x64", "windows", "x64"},
	{"windows-arm64", "Clash for Windows", "arm64", "windows", "arm64"},
	{"linux-x64", "Clash for Linux", "x64", "linux", "x64"},
	{"linux-arm64", "Clash for Linux", "arm64", "linux", "arm64"},
	{"android-arm64", "Clash for Android", "arm64", "android", "arm64"},
	{"fnos-x64", "Clash for fnOS", "x86_64", "fnos", "x64"},
	{"fnos-arm64", "Clash for fnOS", "arm64", "fnos", "arm64"},
	{"fnos-all", "Clash for fnOS", "all", "fnos", "all"},
}

func findReleaseResourceDef(id string) (releaseResourceDef, bool) {
	for _, def := range clashAppResourceDefs {
		if def.ID == id {
			return def, true
		}
	}
	return releaseResourceDef{}, false
}

// classifyClashAppAsset maps a release asset name to a catalog resource id.
// Auxiliary files (.sig, .sha256, latest.json, SHA256SUMS.txt) are ignored.
func classifyClashAppAsset(name string) (string, bool) {
	lower := strings.ToLower(strings.TrimSpace(name))
	switch {
	case strings.HasSuffix(lower, ".exe"):
		base := strings.TrimSuffix(lower, ".exe")
		if strings.Contains(base, "win-arm64") {
			return "windows-arm64", true
		}
		if strings.Contains(base, "win-x64") {
			return "windows-x64", true
		}
	case strings.HasSuffix(lower, ".apk"):
		return "android-arm64", true
	case strings.HasSuffix(lower, ".aab"):
		return "android-arm64", true
	case strings.HasSuffix(lower, ".fpk"):
		base := strings.TrimSuffix(lower, ".fpk")
		if strings.Contains(base, "arm64") {
			return "fnos-arm64", true
		}
		if strings.Contains(base, "x86_64") || strings.Contains(base, "amd64") {
			return "fnos-x64", true
		}
		return "fnos-all", true
	case strings.HasSuffix(lower, ".appimage") || strings.HasSuffix(lower, ".deb"):
		base := strings.TrimSuffix(strings.TrimSuffix(lower, ".appimage"), ".deb")
		if strings.Contains(base, "arm64") || strings.Contains(base, "aarch64") {
			return "linux-arm64", true
		}
		return "linux-x64", true
	}
	return "", false
}

func catalogArchLabel(goarch string) string {
	switch goarch {
	case "amd64":
		return "x64"
	case "arm64":
		return "arm64"
	default:
		return goarch
	}
}

// currentClashAppResourceID resolves the resource matching the running client.
func currentClashAppResourceID(platform, goarch string) string {
	arch := catalogArchLabel(goarch)
	switch platform {
	case "windows", "linux", "macos":
		return platform + "-" + arch
	case "fnos":
		if arch == "x64" {
			return "fnos-x64"
		}
		return "fnos-" + arch
	case "android":
		if arch == "arm64" {
			return "android-arm64"
		}
		return "android-" + arch
	default:
		return "current"
	}
}

type githubReleaseEntry struct {
	TagName     string        `json:"tag_name"`
	Name        string        `json:"name"`
	Body        string        `json:"body"`
	PublishedAt string        `json:"published_at"`
	HTMLURL     string        `json:"html_url"`
	Prerelease  bool          `json:"prerelease"`
	Draft       bool          `json:"draft"`
	Assets      []githubAsset `json:"assets"`
}

func fetchClashAppReleasesOnce(ctx context.Context, endpoint string, client *http.Client) ([]githubReleaseEntry, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("User-Agent", "Clash-App")
	request.Header.Set("Accept", "application/vnd.github+json")
	response, err := client.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GitHub Release HTTP %d", response.StatusCode)
	}
	var entries []githubReleaseEntry
	if err := json.NewDecoder(io.LimitReader(response.Body, 2<<20)).Decode(&entries); err != nil {
		return nil, err
	}
	return entries, nil
}

func fetchClashAppReleases(ctx context.Context) ([]githubReleaseEntry, error) {
	endpoint := "https://api.github.com/repos/" + clashAppRepo + "/releases?per_page=" + strconv.Itoa(releaseCatalogPerPage)
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	defer transport.CloseIdleConnections()
	normal := &http.Client{Timeout: 10 * time.Second}
	direct := &http.Client{Transport: transport, Timeout: 10 * time.Second}
	entries, firstErr := fetchClashAppReleasesOnce(ctx, endpoint, normal)
	if firstErr == nil {
		return entries, nil
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	entries, err := fetchClashAppReleasesOnce(ctx, endpoint, direct)
	if err != nil {
		return nil, fmt.Errorf("获取 Release 列表失败：常规请求：%v；不使用 HTTP/HTTPS 代理重试：%v", firstErr, err)
	}
	return entries, nil
}

func truncateChangelog(body string) string {
	body = strings.TrimSpace(body)
	if len(body) <= releaseCatalogBodyCap {
		return body
	}
	cut := releaseCatalogBodyCap
	for cut > 0 && (body[cut]&0xC0) == 0x80 {
		cut--
	}
	return body[:cut] + "\n\n…（内容过长，请到 GitHub Release 查看完整更新日志）"
}

// buildReleaseCatalogItems picks the newest stable release that contains an
// asset for each resource, then pins the current client's resource first.
func buildReleaseCatalogItems(releases []githubReleaseEntry, platform, goarch string) (string, []releaseCatalogItem) {
	currentID := currentClashAppResourceID(platform, goarch)
	rows := map[string]releaseCatalogItem{}
	for _, release := range releases {
		if release.Draft || release.Prerelease {
			continue
		}
		tag := strings.TrimSpace(release.TagName)
		if tag == "" {
			continue
		}
		for _, asset := range release.Assets {
			id, ok := classifyClashAppAsset(asset.Name)
			if !ok {
				continue
			}
			if _, exists := rows[id]; exists {
				continue
			}
			def, _ := findReleaseResourceDef(id)
			entry := releaseCatalogItem{
				ID:          id,
				Name:        def.Name,
				Badge:       def.Badge,
				Platform:    def.Platform,
				Arch:        def.Arch,
				Version:     strings.TrimPrefix(tag, "v"),
				Tag:         tag,
				Changelog:   truncateChangelog(release.Body),
				PublishedAt: release.PublishedAt,
				ReleaseURL:  release.HTMLURL,
				GitHubURL:   clashAppRepoURL,
			}
			if asset.Name != "" {
				entry.Asset = &releaseCatalogAsset{Name: asset.Name, URL: asset.BrowserDownloadURL, Size: asset.Size}
			}
			rows[id] = entry
		}
	}

	items := make([]releaseCatalogItem, 0, len(rows)+1)
	if current, ok := rows[currentID]; ok {
		current.Current = true
		items = append(items, current)
		delete(rows, currentID)
	} else {
		current := releaseCatalogItem{ID: currentID, Current: true, Platform: platform, Arch: catalogArchLabel(goarch), GitHubURL: clashAppRepoURL}
		if def, ok := findReleaseResourceDef(currentID); ok {
			current.Name, current.Badge, current.Platform, current.Arch = def.Name, def.Badge, def.Platform, def.Arch
		} else {
			current.Name = "Clash"
			current.Badge = catalogArchLabel(goarch)
			if current.Platform == "" {
				current.Platform = platform
			}
		}
		items = append(items, current)
	}
	for _, def := range clashAppResourceDefs {
		if item, ok := rows[def.ID]; ok {
			items = append(items, item)
		}
	}
	return currentID, items
}

func (g *gateway) catalogPlatform() string {
	platform := strings.TrimSpace(g.config.platform)
	if platform == "" {
		platform = "fnos"
	}
	return platform
}

func (g *gateway) releaseCatalogSeed() releaseCatalogSnapshot {
	currentID, items := buildReleaseCatalogItems(nil, g.catalogPlatform(), runtime.GOARCH)
	return releaseCatalogSnapshot{
		SchemaVersion: releaseCatalogSchema,
		Repo:          clashAppRepo,
		FetchedAt:     0,
		Stale:         true,
		Source:        "seed",
		CurrentID:     currentID,
		Items:         items,
	}
}

func (g *gateway) readReleaseCatalogCache() (releaseCatalogSnapshot, bool) {
	if g.config.releaseCacheFile == "" {
		return releaseCatalogSnapshot{}, false
	}
	raw, err := os.ReadFile(g.config.releaseCacheFile)
	if err != nil || len(raw) > releaseCatalogCacheCap {
		return releaseCatalogSnapshot{}, false
	}
	var snapshot releaseCatalogSnapshot
	if json.Unmarshal(raw, &snapshot) != nil || snapshot.SchemaVersion != releaseCatalogSchema || len(snapshot.Items) == 0 {
		return releaseCatalogSnapshot{}, false
	}
	return snapshot, true
}

// releaseCatalogSnapshot returns cached data immediately; it never performs
// network I/O so the settings page can always paint from local state.
func (g *gateway) releaseCatalogSnapshot() releaseCatalogSnapshot {
	if snapshot, ok := g.readReleaseCatalogCache(); ok {
		snapshot.Stale = snapshot.FetchedAt <= 0 || time.Since(time.UnixMilli(snapshot.FetchedAt)) > releaseCatalogTTL
		snapshot.Source = "cache"
		if len(snapshot.Items) == 0 || snapshot.CurrentID == "" {
			seed := g.releaseCatalogSeed()
			snapshot.CurrentID = seed.CurrentID
			snapshot.Items = seed.Items
		}
		return snapshot
	}
	seed := g.releaseCatalogSeed()
	if raw, err := json.MarshalIndent(seed, "", "  "); err == nil && g.config.releaseCacheFile != "" {
		_ = writeAtomicFile(g.config.releaseCacheFile, raw)
	}
	return seed
}

func (g *gateway) refreshReleaseCatalog(ctx context.Context) (releaseCatalogSnapshot, error) {
	g.releaseCatalogRefreshMu.Lock()
	defer g.releaseCatalogRefreshMu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, releaseCatalogTimeout)
	defer cancel()
	releases, err := fetchClashAppReleases(ctx)
	if err != nil {
		return releaseCatalogSnapshot{}, err
	}
	currentID, items := buildReleaseCatalogItems(releases, g.catalogPlatform(), runtime.GOARCH)
	snapshot := releaseCatalogSnapshot{
		SchemaVersion: releaseCatalogSchema,
		Repo:          clashAppRepo,
		FetchedAt:     time.Now().UnixMilli(),
		Stale:         false,
		Source:        "live",
		CurrentID:     currentID,
		Items:         items,
	}
	raw, err := json.MarshalIndent(snapshot, "", "  ")
	if err != nil {
		return releaseCatalogSnapshot{}, err
	}
	if g.config.releaseCacheFile != "" {
		if err := writeAtomicFile(g.config.releaseCacheFile, raw); err != nil {
			return releaseCatalogSnapshot{}, err
		}
	}
	return snapshot, nil
}
