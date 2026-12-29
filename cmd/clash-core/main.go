// Command clash-core 是 Clash-Core 的唯一二进制入口。
//
// 子命令：
//   - serve   启动服务（--role=web|helper；W1 仅实现 web）
//   - version 输出构建版本信息（--json）
//   - doctor  输出运行环境诊断报告（JSON）
//   - migrate 从旧版数据目录迁移配置与状态（--dry-run 预览）
package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

	"github.com/Muzi2333/clash-core/internal/version"
)

// 这两个变量由 release 构建通过
// -ldflags "-X main.Version=<ver> -X main.Commit=<sha>" 注入。
var (
	Version = ""
	Commit  = ""
)

func main() {
	version.Set(Version, Commit)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	os.Exit(run(ctx, os.Args[1:], os.Stdout, os.Stderr))
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		usage(stderr)
		return 2
	}
	switch args[0] {
	case "serve":
		return cmdServe(ctx, args[1:], stdout, stderr)
	case "version", "--version", "-v":
		return cmdVersion(args[1:], stdout, stderr)
	case "doctor":
		return cmdDoctor(args[1:], stdout, stderr)
	case "migrate":
		return cmdMigrate(args[1:], stdout, stderr)
	case "help", "--help", "-h":
		usage(stdout)
		return 0
	default:
		fmt.Fprintf(stderr, "clash-core: 未知子命令 %q\n\n", args[0])
		usage(stderr)
		return 2
	}
}

func usage(w io.Writer) {
	fmt.Fprint(w, `用法: clash-core <子命令> [选项]

子命令:
  serve     启动服务（--role=web|helper，--listen=127.0.0.1:17890）
  version   输出构建版本信息（--json）
  doctor    输出运行环境诊断报告（JSON）
  migrate   从旧版数据目录迁移配置与状态（--from <旧目录> [--dry-run]）
  help      显示本帮助
`)
}
