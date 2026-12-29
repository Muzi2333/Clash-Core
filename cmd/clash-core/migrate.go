package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/Muzi2333/clash-core/internal/platform"
)

// 旧版数据迁移白名单（05 实施计划 §8 / G8）。
//
// 只迁移用户配置与运行状态，不搬内核二进制、wintun.dll、bundled-core.json、
// core-stage 缓存与历史日志——这些都由新壳按 bundled 资源重新 stage。
var (
	migrateEtcFiles = []string{
		"settings.json",
		"selected.json",
		"config.yaml",
		"config-meta.json",
		"profiles.json",
		"authorized-paths.txt",
		"rule-state.json",
		"core-mode.json",
		"managed-core-meta.json",
		"core-user-settings.json",
		"log-display.json",
		"log-retention.json",
	}
	migrateEtcDirs = []string{
		"backups",
		"profiles",
	}
	migrateVarFiles = []string{
		"traffic-totals.json",
		"traffic-history.json",
		"rules-snapshot.json",
	}
)

const (
	migrateReportName   = "migration-report.json"
	migrateMaxFileBytes = 32 << 20 // 单文件上限 32 MiB，防止误搬大文件
)

type migrateItem struct {
	Rel    string `json:"path"`
	Src    string `json:"-"`
	Bytes  int64  `json:"bytes"`
	SHA256 string `json:"sha256"`
	body   []byte
}

type migrateFileRecord struct {
	Path   string `json:"path"`
	Status string `json:"status"` // copied | skipped
	Bytes  int64  `json:"bytes,omitempty"`
	SHA256 string `json:"sha256,omitempty"`
	Reason string `json:"reason,omitempty"`
}

type migrateReport struct {
	From      string              `json:"from"`
	To        string              `json:"to"`
	CreatedAt string              `json:"createdAt"`
	DryRun    bool                `json:"dryRun"`
	Copied    int                 `json:"copied"`
	Skipped   int                 `json:"skipped"`
	Files     []migrateFileRecord `json:"files"`
}

type migrateOptions struct {
	from    string
	to      string
	dryRun  bool
	jsonOut bool
}

// cmdMigrate 实现 clash-core migrate --from <旧数据目录> [--to <新根目录>] [--dry-run] [--json]。
func cmdMigrate(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("migrate", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var opts migrateOptions
	fs.StringVar(&opts.from, "from", "", "旧版数据根目录（旧 Windows 壳默认 %APPDATA%\\com.clashmanager.desktop）")
	fs.StringVar(&opts.to, "to", "", "目标数据根目录（默认当前平台路径布局）")
	fs.BoolVar(&opts.dryRun, "dry-run", false, "只输出迁移清单，不写入目标目录")
	fs.BoolVar(&opts.jsonOut, "json", false, "以 JSON 输出迁移报告")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "migrate: 多余参数 %q\n", fs.Args())
		return 2
	}

	adapter, err := platform.Current()
	if err != nil {
		fmt.Fprintf(stderr, "migrate: 获取当前平台失败: %v\n", err)
		return 1
	}
	if opts.from == "" {
		opts.from = defaultLegacyDir(adapter.ID())
		if opts.from == "" {
			fmt.Fprintln(stderr, "migrate: 当前平台无已知旧数据目录，请显式指定 --from")
			return 2
		}
	}
	opts.from = filepath.Clean(opts.from)
	if opts.to == "" {
		paths := adapter.Paths()
		// 目标根目录由 ConfigDir / StateDir 的父目录推导；两者被分别覆盖时取 ConfigDir 的父级，
		// 实际写入仍以 paths.ConfigDir / paths.StateDir 为准。
		opts.to = filepath.Dir(paths.ConfigDir)
	} else {
		opts.to = filepath.Clean(opts.to)
	}

	report, err := runMigrate(opts)
	if err != nil {
		fmt.Fprintf(stderr, "migrate: %v\n", err)
		return 1
	}
	if opts.jsonOut || opts.dryRun {
		body, err := json.MarshalIndent(report, "", "  ")
		if err != nil {
			fmt.Fprintf(stderr, "migrate: 序列化报告失败: %v\n", err)
			return 1
		}
		fmt.Fprintln(stdout, string(body))
		return 0
	}
	fmt.Fprintf(stdout, "迁移完成: 复制 %d 项，跳过 %d 项（冲突或不存在）\n", report.Copied, report.Skipped)
	fmt.Fprintf(stdout, "来源: %s\n目标: %s\n报告: %s\n", report.From, report.To, filepath.Join(report.To, migrateReportName))
	for _, f := range report.Files {
		if f.Status == "copied" {
			fmt.Fprintf(stdout, "  + %s (%d bytes)\n", f.Path, f.Bytes)
		}
	}
	return 0
}

// defaultLegacyDir 按当前平台返回旧版数据根目录；不依赖 runtime.GOOS，
// 以保持 CI 对平台分支的门禁约束。
func defaultLegacyDir(id platform.PlatformID) string {
	switch id {
	case platform.Windows:
		appData := platform.EnvOr("APPDATA", filepath.Join(platform.UserHomeDir(), "AppData", "Roaming"))
		return filepath.Join(appData, "com.clashmanager.desktop")
	case platform.FnOS:
		return "/var/apps/clash-for-fnos"
	default:
		return ""
	}
}

// runMigrate 先只读收集并校验全部来源文件，再写入目标；任一阶段失败都不留下脏数据。
func runMigrate(opts migrateOptions) (*migrateReport, error) {
	info, err := os.Stat(opts.from)
	if err != nil {
		return nil, fmt.Errorf("读取旧目录 %s 失败: %w", opts.from, err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("旧路径 %s 不是目录", opts.from)
	}

	items, err := collectMigrateItems(opts.from)
	if err != nil {
		return nil, err
	}
	if len(items) == 0 {
		return nil, fmt.Errorf("旧目录 %s 中未发现可迁移的用户数据", opts.from)
	}

	etcDir := filepath.Join(opts.to, "etc")
	varDir := filepath.Join(opts.to, "var")
	if !opts.dryRun {
		for _, dir := range []string{etcDir, varDir} {
			if err := os.MkdirAll(dir, 0o750); err != nil {
				return nil, fmt.Errorf("创建目标目录 %s 失败: %w", dir, err)
			}
		}
	}

	report := &migrateReport{
		From:      opts.from,
		To:        opts.to,
		CreatedAt: time.Now().UTC().Format(time.RFC3339),
		DryRun:    opts.dryRun,
		Files:     make([]migrateFileRecord, 0, len(items)),
	}

	// 阶段二：写入目标。任何写入失败都回滚本次新建的文件（不触碰冲突的既有文件）。
	var created []string
	rollback := func() {
		for i := len(created) - 1; i >= 0; i-- {
			_ = os.Remove(created[i])
		}
	}
	for _, item := range items {
		dst := filepath.Join(opts.to, filepath.FromSlash(item.Rel))
		if _, err := os.Lstat(dst); err == nil {
			report.Skipped++
			report.Files = append(report.Files, migrateFileRecord{
				Path:   item.Rel,
				Status: "skipped",
				Reason: "target exists",
			})
			continue
		} else if !errors.Is(err, fs.ErrNotExist) {
			rollback()
			return nil, fmt.Errorf("检查目标文件 %s 失败: %w", dst, err)
		}
		report.Files = append(report.Files, migrateFileRecord{
			Path:   item.Rel,
			Status: "copied",
			Bytes:  item.Bytes,
			SHA256: item.SHA256,
		})
		if opts.dryRun {
			report.Copied++
			continue
		}
		if err := os.MkdirAll(filepath.Dir(dst), 0o750); err != nil {
			rollback()
			return nil, fmt.Errorf("创建 %s 父目录失败: %w", dst, err)
		}
		if err := os.WriteFile(dst, item.body, 0o600); err != nil {
			rollback()
			return nil, fmt.Errorf("写入 %s 失败: %w", dst, err)
		}
		created = append(created, dst)
		report.Copied++
	}

	if opts.dryRun {
		return report, nil
	}

	// 报告最后写入；失败则回滚本次迁移，保证「失败不动新目录」。
	body, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		rollback()
		return nil, fmt.Errorf("生成迁移报告失败: %w", err)
	}
	body = append(body, '\n')
	reportPath := filepath.Join(etcDir, migrateReportName)
	if err := os.WriteFile(reportPath, body, 0o600); err != nil {
		rollback()
		return nil, fmt.Errorf("写入迁移报告 %s 失败: %w", reportPath, err)
	}
	return report, nil
}

// collectMigrateItems 只读收集白名单内的文件，全部校验通过后才返回。
func collectMigrateItems(from string) ([]migrateItem, error) {
	var items []migrateItem
	addFile := func(rel, src string) error {
		info, err := os.Lstat(src)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil // 旧版本可能没有该文件
			}
			return fmt.Errorf("读取 %s 失败: %w", src, err)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("跳过符号链接 %s（拒绝迁移链接目标）", src)
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		if info.Size() > migrateMaxFileBytes {
			return fmt.Errorf("文件 %s 超过 %d bytes 上限，已中止迁移", src, migrateMaxFileBytes)
		}
		body, err := os.ReadFile(src)
		if err != nil {
			return fmt.Errorf("读取 %s 内容失败: %w", src, err)
		}
		sum := sha256.Sum256(body)
		items = append(items, migrateItem{
			Rel:    rel,
			Src:    src,
			Bytes:  int64(len(body)),
			SHA256: hex.EncodeToString(sum[:]),
			body:   body,
		})
		return nil
	}

	for _, name := range migrateEtcFiles {
		if err := addFile("etc/"+name, filepath.Join(from, "etc", name)); err != nil {
			return nil, err
		}
	}
	for _, name := range migrateVarFiles {
		if err := addFile("var/"+name, filepath.Join(from, "var", name)); err != nil {
			return nil, err
		}
	}
	for _, dir := range migrateEtcDirs {
		base := filepath.Join(from, "etc", dir)
		info, err := os.Lstat(base)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			return nil, fmt.Errorf("读取目录 %s 失败: %w", base, err)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return nil, fmt.Errorf("跳过符号链接目录 %s", base)
		}
		if !info.IsDir() {
			continue
		}
		err = filepath.WalkDir(base, func(path string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if d.Type()&os.ModeSymlink != 0 {
				return fmt.Errorf("跳过符号链接 %s", path)
			}
			if d.IsDir() {
				return nil
			}
			rel, err := filepath.Rel(from, path)
			if err != nil {
				return err
			}
			return addFile(filepath.ToSlash(rel), path)
		})
		if err != nil {
			return nil, err
		}
	}

	sort.Slice(items, func(i, j int) bool { return items[i].Rel < items[j].Rel })
	return items, nil
}
