package helper

import (
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// userAgent 是访问官方 GitHub / GEO 下载时使用的 User-Agent。
func (h *Server) userAgent() string {
	version := strings.TrimSpace(h.version)
	if version == "" {
		version = "dev"
	}
	return "clash-core/" + version
}

func sha256Hex(body []byte) string {
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])
}

func verifySHA256(body []byte, expected string) bool {
	return sha256Hex(body) == strings.ToLower(expected)
}

// safeStage 校验暂存路径位于 stageDir 内，防止路径穿越安装任意文件。
func safeStage(stage, root string) (string, error) {
	stage = filepath.Clean(stage)
	root = filepath.Clean(root)
	rel, err := filepath.Rel(root, stage)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", fail(400, "Core 暂存路径不安全")
	}
	return stage, nil
}

type officialRelease struct {
	TagName string `json:"tag_name"`
	Assets  []struct {
		Name               string `json:"name"`
		BrowserDownloadURL string `json:"browser_download_url"`
		Size               int64  `json:"size"`
		Digest             string `json:"digest"`
	} `json:"assets"`
}

// officialAssetNames 返回官方 Release 中当前平台对应的候选资产名。
// Windows 发行包为 .zip（内含 mihomo.exe），Linux 为 .gz；架构取自 GOARCH。
func (h *Server) officialAssetNames(tag string) []string {
	arch := hostArch()
	if h.isWindows() {
		if arch == "amd64" {
			return []string{
				"mihomo-windows-amd64-v2-" + tag + ".zip",
				"mihomo-windows-amd64-v1-" + tag + ".zip",
				"mihomo-windows-amd64-" + tag + ".zip",
			}
		}
		return []string{"mihomo-windows-" + arch + "-" + tag + ".zip"}
	}
	if arch == "amd64" {
		return []string{"mihomo-linux-amd64-v2-" + tag + ".gz", "mihomo-linux-amd64-" + tag + ".gz"}
	}
	return []string{"mihomo-linux-" + arch + "-" + tag + ".gz"}
}

// extractCoreArchive 把官方发布压缩包解压成原始 mihomo 二进制。
// Linux 为单文件 .gz；Windows 为 .zip，取其中任意 .exe 条目。
func (h *Server) extractCoreArchive(compressed []byte) ([]byte, error) {
	if h.isWindows() {
		reader, err := zip.NewReader(bytes.NewReader(compressed), int64(len(compressed)))
		if err != nil {
			return nil, err
		}
		for _, file := range reader.File {
			name := strings.ToLower(filepath.Base(file.Name))
			// Official Windows zips contain e.g. "mihomo-windows-amd64-v2.exe",
			// not a fixed "mihomo.exe". Accept any .exe entry.
			if !strings.HasSuffix(name, ".exe") {
				continue
			}
			rc, err := file.Open()
			if err != nil {
				return nil, err
			}
			binary, readErr := io.ReadAll(io.LimitReader(rc, 128<<20))
			rc.Close()
			if readErr != nil || len(binary) == 0 {
				return nil, errors.New("官方 Core 解压失败")
			}
			return binary, nil
		}
		return nil, errors.New("官方 Core 压缩包缺少 mihomo.exe")
	}
	reader, err := gzip.NewReader(bytes.NewReader(compressed))
	if err != nil {
		return nil, err
	}
	defer reader.Close()
	binary, err := io.ReadAll(io.LimitReader(reader, 128<<20))
	if err != nil || len(binary) == 0 {
		return nil, errors.New("官方 Core 解压失败")
	}
	return binary, nil
}

// githubMirrorPrefixes are public GitHub reverse proxies. Direct GitHub access
// is unreliable on some networks (notably mainland CN), so official Release
// metadata and Core downloads fall back to these mirrors.
var githubMirrorPrefixes = []string{"https://gh-proxy.com/", "https://ghproxy.net/", "https://gh-proxy.org/"}

func (h *Server) fetchOfficialRelease(ctx context.Context, apiURL string) (officialRelease, error) {
	candidates := []string{apiURL}
	if strings.HasPrefix(apiURL, "https://api.github.com/") {
		for _, prefix := range githubMirrorPrefixes {
			candidates = append(candidates, prefix+apiURL)
		}
	}
	var lastErr error
	for _, endpoint := range candidates {
		release, err := h.fetchOfficialReleaseOnce(ctx, endpoint)
		if err == nil {
			return release, nil
		}
		lastErr = err
		if ctx.Err() != nil {
			break
		}
	}
	if lastErr == nil {
		lastErr = errors.New("查询官方 Mihomo Release 失败")
	}
	return officialRelease{}, lastErr
}

func (h *Server) fetchOfficialReleaseOnce(ctx context.Context, apiURL string) (officialRelease, error) {
	var release officialRelease
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiURL, nil)
	if err != nil {
		return release, err
	}
	req.Header.Set("User-Agent", h.userAgent())
	req.Header.Set("Accept", "application/vnd.github+json")
	response, err := (&http.Client{Timeout: 20 * time.Second}).Do(req)
	if err != nil {
		return release, err
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return release, fmt.Errorf("查询官方 Mihomo Release 失败: HTTP %d", response.StatusCode)
	}
	err = json.NewDecoder(io.LimitReader(response.Body, 4<<20)).Decode(&release)
	return release, err
}

func (h *Server) officialCoreAsset(ctx context.Context, tag string) (int64, string, error) {
	if !regexp.MustCompile(`^v\d+\.\d+\.\d+$`).MatchString(tag) {
		return 0, "", fail(400, "Mihomo 版本号无效")
	}
	release, err := h.fetchOfficialRelease(ctx, "https://api.github.com/repos/MetaCubeX/mihomo/releases/tags/"+tag)
	if err != nil {
		return 0, "", err
	}
	for _, name := range h.officialAssetNames(tag) {
		for _, asset := range release.Assets {
			if asset.Name != name {
				continue
			}
			digest := strings.TrimPrefix(strings.ToLower(asset.Digest), "sha256:")
			if !regexp.MustCompile(`^[a-f0-9]{64}$`).MatchString(digest) {
				return 0, "", errors.New("官方 Release 未提供有效 SHA-256")
			}
			return asset.Size, digest, nil
		}
	}
	return 0, "", fmt.Errorf("官方 Release 缺少 %s Core", hostArch())
}

func (h *Server) downloadLatestCore(ctx context.Context) (string, error) {
	ctx, finishDownload := h.beginCoreDownload(ctx)
	defer finishDownload()
	h.setBootstrap(map[string]any{"state": "checking", "mode": "managed", "message": "正在获取官方 Mihomo Core 版本", "progress": 0, "delivery": "online"})
	release, err := h.fetchOfficialRelease(ctx, "https://api.github.com/repos/MetaCubeX/mihomo/releases/latest")
	if err != nil {
		return "", err
	}
	if !regexp.MustCompile(`^v\d+\.\d+\.\d+$`).MatchString(release.TagName) {
		return "", errors.New("无法识别 Mihomo 最新版本")
	}
	selected := -1
	for _, name := range h.officialAssetNames(release.TagName) {
		for index := range release.Assets {
			if release.Assets[index].Name == name {
				selected = index
				break
			}
		}
		if selected >= 0 {
			break
		}
	}
	if selected < 0 {
		return "", fmt.Errorf("官方 Release 缺少 %s Core", hostArch())
	}
	asset := release.Assets[selected]
	h.setBootstrap(map[string]any{"state": "downloading", "mode": "managed", "message": "正在下载官方 Mihomo Core（0%）", "progress": 0, "delivery": "online"})
	digest := strings.TrimPrefix(strings.ToLower(asset.Digest), "sha256:")
	if !regexp.MustCompile(`^[a-f0-9]{64}$`).MatchString(digest) {
		return "", errors.New("官方 Release 未提供有效 SHA-256")
	}
	downloadURL, err := url.Parse(asset.BrowserDownloadURL)
	if err != nil || !(downloadURL.Hostname() == "github.com" || downloadURL.Hostname() == "objects.githubusercontent.com" || downloadURL.Hostname() == "release-assets.githubusercontent.com") {
		return "", errors.New("官方 Core 下载地址不安全")
	}
	candidates := []string{downloadURL.String()}
	for _, prefix := range githubMirrorPrefixes {
		candidates = append(candidates, prefix+downloadURL.String())
	}
	var compressed []byte
	var lastErr error
	for _, candidate := range candidates {
		req, reqErr := http.NewRequestWithContext(ctx, http.MethodGet, candidate, nil)
		if reqErr != nil {
			lastErr = reqErr
			continue
		}
		req.Header.Set("User-Agent", h.userAgent())
		response, err := (&http.Client{Timeout: 2 * time.Minute}).Do(req)
		if err != nil {
			lastErr = err
			if ctx.Err() != nil {
				break
			}
			continue
		}
		if response.StatusCode < 200 || response.StatusCode >= 300 {
			response.Body.Close()
			lastErr = fmt.Errorf("下载官方 Mihomo Core 失败: HTTP %d", response.StatusCode)
			continue
		}
		lastProgress := -1
		progressBody := &progressReader{reader: response.Body, total: asset.Size, update: func(read int64, total int64) {
			if total <= 0 {
				return
			}
			progress := coreDownloadPercent(read, total)
			if progress <= lastProgress {
				return
			}
			lastProgress = progress
			h.setBootstrap(map[string]any{"state": "downloading", "mode": "managed", "message": fmt.Sprintf("正在下载官方 Mihomo Core（%d%%）", progress), "progress": progress, "delivery": "online"})
		}}
		data, readErr := io.ReadAll(io.LimitReader(progressBody, (80<<20)+1))
		response.Body.Close()
		if readErr != nil {
			lastErr = readErr
			if ctx.Err() != nil {
				break
			}
			continue
		}
		if len(data) > 80<<20 || (asset.Size > 0 && int64(len(data)) != asset.Size) {
			lastErr = errors.New("官方 Core 大小校验失败")
			continue
		}
		compressed, lastErr = data, nil
		break
	}
	if lastErr != nil {
		return "", lastErr
	}
	h.setBootstrap(map[string]any{"state": "installing", "mode": "managed", "message": "正在校验并安装 Mihomo Core", "progress": 0, "delivery": "online"})
	if !verifySHA256(compressed, digest) {
		return "", errors.New("官方 Core SHA-256 校验失败")
	}
	binary, err := h.extractCoreArchive(compressed)
	if err != nil {
		return "", err
	}
	if err = atomicWrite(h.config.managedCore, binary, 0o755); err != nil {
		return "", err
	}
	return release.TagName, nil
}

func (h *Server) beginCoreDownload(parent context.Context) (context.Context, func()) {
	ctx, cancel := context.WithCancel(parent)
	h.coreDownloadMu.Lock()
	h.coreDownloadCancel = cancel
	h.coreDownloadMu.Unlock()
	return ctx, func() {
		h.coreDownloadMu.Lock()
		if h.coreDownloadCancel != nil {
			h.coreDownloadCancel = nil
		}
		h.coreDownloadMu.Unlock()
		cancel()
	}
}

func (h *Server) cancelCoreDownload() (map[string]any, error) {
	h.coreDownloadMu.Lock()
	defer h.coreDownloadMu.Unlock()
	if h.coreDownloadCancel == nil {
		return nil, fail(http.StatusConflict, "当前没有正在下载的 Core")
	}
	snapshot := h.bootstrapSnapshot()
	state, _ := snapshot["state"].(string)
	if state != "checking" && state != "downloading" {
		return nil, fail(http.StatusConflict, "Core 已进入安装阶段，无法停止下载")
	}
	progress, _ := snapshot["progress"]
	result := h.setBootstrap(map[string]any{"state": "canceling", "mode": "managed", "message": "正在停止 Core 下载…", "progress": progress, "delivery": "online"})
	h.coreDownloadCancel()
	return result, nil
}

type progressReader struct {
	reader io.Reader
	total  int64
	read   int64
	update func(read int64, total int64)
}

func coreDownloadPercent(read, total int64) int {
	if total <= 0 || read <= 0 {
		return 0
	}
	percent := int(read * 100 / total)
	if percent > 100 {
		return 100
	}
	return percent
}

func (r *progressReader) Read(buffer []byte) (int, error) {
	n, err := r.reader.Read(buffer)
	r.read += int64(n)
	if n > 0 && r.update != nil {
		r.update(r.read, r.total)
	}
	return n, err
}

func (h *Server) installCore(ctx context.Context, stage, expected string, restart bool) (map[string]any, error) {
	stage, err := safeStage(stage, h.config.stageDir)
	if err != nil {
		return nil, err
	}
	expectedSize, expectedDigest, err := h.officialCoreAsset(ctx, expected)
	if err != nil {
		return nil, err
	}
	compressed, err := os.ReadFile(stage)
	if err != nil {
		return nil, err
	}
	if len(compressed) == 0 || len(compressed) > 80<<20 || (expectedSize > 0 && int64(len(compressed)) != expectedSize) {
		return nil, fail(409, "官方内核压缩包大小不匹配")
	}
	actualDigest := sha256Hex(compressed)
	if actualDigest != expectedDigest {
		return nil, fail(409, "官方内核 SHA-256 校验失败")
	}
	binary, err := h.extractCoreArchive(compressed)
	if err != nil {
		return nil, err
	}
	candidate := stage + ".verified"
	if err = atomicWrite(candidate, binary, 0o755); err != nil {
		return nil, err
	}
	defer os.Remove(candidate)
	out, err := exec.CommandContext(ctx, candidate, "-v").CombinedOutput()
	if err != nil || !strings.Contains(string(out), strings.TrimPrefix(expected, "v")) {
		return nil, fmt.Errorf("新内核版本不匹配: %s", strings.TrimSpace(string(out)))
	}
	proc := h.primary()
	target := h.config.managedCore
	if proc != nil && proc.Exe != "" {
		target = proc.Exe
	}
	if !filepath.IsAbs(target) {
		return nil, fail(409, "Mihomo 二进制路径不安全")
	}
	backup := ""
	oldVersion := ""
	if fileExists(target) {
		oldVersion = readVersion(target)
		backup = filepath.Join(h.config.backupDir, "core", "mihomo-"+strings.TrimPrefix(oldVersion, "v")+"-"+safeStamp())
		if err = copyFile(target, backup, 0o755); err != nil {
			return nil, err
		}
	}
	stoppedForReplace := false
	if h.isWindows() && proc != nil && proc.Managed {
		// Windows locks a running executable against replacement; stop the
		// managed Core first, then swap the binary.
		h.StopManaged()
		stoppedForReplace = true
	}
	if err = copyFile(candidate, target, 0o755); err != nil {
		if stoppedForReplace {
			_, _ = h.startManaged()
		}
		return nil, err
	}
	id := randomID()
	tx := &transaction{Target: target, Backup: backup, CreatedAt: time.Now(), Restart: restart}
	h.mu.Lock()
	h.coreTx[id] = tx
	h.mu.Unlock()
	restarted := false
	restartError := ""
	if restart && proc != nil && proc.Managed {
		if !stoppedForReplace {
			h.StopManaged()
		}
		_, err = h.startManaged()
		restarted = err == nil
		if err != nil {
			restartError = err.Error()
		}
	}
	return map[string]any{"ok": true, "txId": id, "target": target, "backup": nullable(backup), "oldVersion": oldVersion, "newVersion": expected, "versionOutput": string(out), "officialSha256": actualDigest, "restarted": restarted, "restartError": nullable(restartError), "restartRequired": !restarted}, nil
}

func (h *Server) rollbackCore(ctx context.Context, id string, restart bool) (map[string]any, error) {
	h.mu.Lock()
	tx := h.coreTx[id]
	h.mu.Unlock()
	if tx == nil {
		return nil, fail(409, "内核回滚事务不存在或已失效")
	}
	stoppedForReplace := false
	if h.isWindows() && tx.Target == h.config.managedCore {
		h.StopManaged()
		stoppedForReplace = true
	}
	if tx.Backup != "" {
		if err := copyFile(tx.Backup, tx.Target, 0o755); err != nil {
			return nil, err
		}
	} else if err := os.Remove(tx.Target); err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	restarted := false
	if restart && tx.Target == h.config.managedCore {
		if !stoppedForReplace {
			h.StopManaged()
		}
		_, err := h.startManaged()
		restarted = err == nil
	}
	h.mu.Lock()
	delete(h.coreTx, id)
	h.mu.Unlock()
	return map[string]any{"ok": true, "target": tx.Target, "backup": nullable(tx.Backup), "restarted": restarted}, nil
}

func (h *Server) commitCore(id string) (map[string]any, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	tx := h.coreTx[id]
	if tx != nil {
		delete(h.coreTx, id)
		return map[string]any{"ok": true, "target": tx.Target, "backup": nullable(tx.Backup)}, nil
	}
	return map[string]any{"ok": true}, nil
}
