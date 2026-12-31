//go:build android

// Android 平台 GEO 资产保障：订阅配置普遍包含 GEOIP/GEOSITE 规则，内核解析
// 配置时需要 GeoIP/GeoSite 数据库；缺失时 mihomo 会尝试自动下载（默认走 GitHub，
// 国内网络不可达），导致配置校验/启动失败。这里在启动与校验前从可达镜像
// （与 helper /geo/download 同源）预下载缺失资产，失败时返回明确错误。
package android

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Muzi2333/clash-core/internal/version"
	"github.com/metacubex/mihomo/component/mmdb"
	"github.com/metacubex/mihomo/constant"
)

const maxGeoAssetSize = 64 << 20

type androidGeoAsset struct {
	label    string
	fileName func() string
	mirrors  []string
}

// androidGeoAssets 与 helper/geo.go 的镜像源保持一致。
// 文件名必须与 mihomo 的查找路径一致：
//   - 默认（geodata-mode=false）：GEOIP 规则读 homeDir/geoip.metadb（C.Path.MMDB()）；
//   - geodata-mode=true：读 C.Path.GeoIP()（GeoIP.dat）；
//   - GEOSITE 规则读 C.Path.GeoSite()（GeoSite.dat）。
var androidGeoAssets = []androidGeoAsset{
	{
		label:    "GeoIP MMDB",
		fileName: func() string { return "geoip.metadb" },
		mirrors: []string{
			"https://testingcf.jsdelivr.net/gh/MetaCubeX/meta-rules-dat@release/geoip.metadb",
			"https://fastly.jsdelivr.net/gh/MetaCubeX/meta-rules-dat@release/geoip.metadb",
			"https://cdn.jsdelivr.net/gh/MetaCubeX/meta-rules-dat@release/geoip.metadb",
		},
	},
	{
		label:    "GeoSite",
		fileName: func() string { return constant.GeositeName },
		mirrors: []string{
			"https://testingcf.jsdelivr.net/gh/MetaCubeX/meta-rules-dat@release/geosite.dat",
			"https://fastly.jsdelivr.net/gh/MetaCubeX/meta-rules-dat@release/geosite.dat",
		},
	},
}

// ensureGeoAssets 确保配置目录存在 GEO 资产；仅当配置中引用了对应规则时才下载。
// 下载失败不阻塞：返回告警信息由调用方决定是否致命（校验时 GEOIP 规则才会真正需要）。
func ensureGeoAssets(ctx context.Context, configDir, rawConfig string) error {
	needGeoIP := strings.Contains(rawConfig, "GEOIP") || strings.Contains(rawConfig, "geoip")
	needGeoSite := strings.Contains(rawConfig, "GEOSITE") || strings.Contains(rawConfig, "geosite")
	// geodata-mode: true 时 GEOIP 走 GeoIP.dat，否则走 geoip.metadb。
	lower := strings.ToLower(rawConfig)
	geodataMode := strings.Contains(lower, "geodata-mode") && strings.Contains(lower, "geodata-mode: true")
	var failures []string
	for _, asset := range androidGeoAssets {
		switch {
		case asset.fileName() == "geoip.metadb":
			if !needGeoIP || geodataMode {
				continue
			}
		case asset.fileName() == constant.GeositeName:
			if !needGeoSite {
				continue
			}
		}
		target := filepath.Join(configDir, asset.fileName())
		if info, err := os.Stat(target); err == nil && info.Size() > 4096 {
			continue
		}
		if err := downloadAndroidGeoAsset(ctx, asset, target); err != nil {
			failures = append(failures, err.Error())
		}
	}
	if len(failures) > 0 {
		return errors.New("GEO 数据下载失败（校验 GEOIP/GEOSITE 规则需要）：\n" + strings.Join(failures, "\n"))
	}
	return nil
}

func downloadAndroidGeoAsset(ctx context.Context, asset androidGeoAsset, target string) error {
	var lastErr error
	for _, source := range asset.mirrors {
		parsed, err := url.Parse(source)
		if err != nil || (parsed.Scheme != "https" && parsed.Scheme != "http") || parsed.Hostname() == "" {
			continue
		}
		err = downloadAndroidGeoFile(ctx, asset.label, source, target)
		if err == nil {
			return nil
		}
		lastErr = err
	}
	if lastErr == nil {
		lastErr = errors.New("无可用下载地址")
	}
	return fmt.Errorf("下载 %s 失败: %w", asset.label, lastErr)
}

func downloadAndroidGeoFile(ctx context.Context, label, source, target string) error {
	client := &http.Client{Timeout: 2 * time.Minute, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 8 {
			return errors.New("GEO 下载重定向次数过多")
		}
		return nil
	}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, source, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "clash-android/" + version.Get())
	response, err := client.Do(req)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return fmt.Errorf("HTTP %d", response.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, maxGeoAssetSize+1))
	if err != nil {
		return err
	}
	if len(body) > maxGeoAssetSize {
		return fmt.Errorf("%s 超过 64 MB 限制", label)
	}
	if len(body) < 4096 || strings.Contains(strings.ToLower(http.DetectContentType(body[:min(512, len(body))])), "text/html") {
		return fmt.Errorf("%s 下载内容无效", label)
	}
	// 部分 CDN 边缘节点会返回污染/损坏内容：落盘前先用 mihomo 的校验器验证，
	// 失败时由调用方切换下一个镜像。
	if label == "GeoIP MMDB" {
		verifyPath := target + ".verify"
		if err := os.WriteFile(verifyPath, body, 0o644); err != nil {
			return err
		}
		ok := mmdb.Verify(verifyPath)
		_ = os.Remove(verifyPath)
		if !ok {
			return errors.New("内容未通过 MaxMind 格式校验（CDN 内容异常）")
		}
	}
	temp := target + ".tmp"
	if err := os.WriteFile(temp, body, 0o644); err != nil {
		return err
	}
	return os.Rename(temp, target)
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
