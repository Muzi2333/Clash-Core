package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"time"

	"github.com/Muzi2333/clash-core/internal/api"
	"github.com/Muzi2333/clash-core/internal/platform"
	"github.com/Muzi2333/clash-core/internal/version"
)

const (
	defaultRole   = "web"
	defaultListen = "127.0.0.1:17890"
)

type serveOptions struct {
	role    string
	listen  string
	onReady func(addr string) // 就绪回调：仅测试使用，生产为 nil
}

func cmdServe(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var opt serveOptions
	fs.StringVar(&opt.role, "role", defaultRole, "运行角色：web（业务接口）或 helper（特权操作）")
	fs.StringVar(&opt.listen, "listen", defaultListen, "HTTP 监听地址（默认仅本机回环）")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if opt.role == "helper" {
		// helper 未显式指定 --listen 时使用平台默认地址（Unix socket 或 Windows 回环 TCP），
		// 不复用 web 的默认 TCP 端口。
		listenSet := false
		fs.Visit(func(f *flag.Flag) {
			if f.Name == "listen" {
				listenSet = true
			}
		})
		if !listenSet {
			opt.listen = ""
		}
	}
	switch opt.role {
	case "web":
		return runWeb(ctx, opt, stdout, stderr)
	case "helper":
		return runHelper(ctx, opt, stdout, stderr)
	default:
		fmt.Fprintf(stderr, "clash-core: 未知角色 %q（可选 web | helper）\n", opt.role)
		return 2
	}
}

func runWeb(ctx context.Context, opt serveOptions, stdout, stderr io.Writer) int {
	adapter, err := platform.Current()
	if err != nil {
		fmt.Fprintf(stderr, "clash-core: %v\n", err)
		return 1
	}

	ln, err := net.Listen("tcp", opt.listen)
	if err != nil {
		fmt.Fprintf(stderr, "clash-core: 监听 %s 失败: %v\n", opt.listen, err)
		return 1
	}

	gw := newLegacyGateway(adapter, opt)
	handler := api.New(api.Deps{Platform: adapter, Legacy: legacyDeps(gw)}).Handler()
	srv := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
	}

	bg, stopBackground := context.WithCancel(context.Background())
	defer stopBackground()
	gw.Start(bg)
	defer func() {
		stopBackground()
		gw.Shutdown(context.Background())
	}()

	fmt.Fprintf(stdout, "clash-core %s 已启动: http://%s (role=web, platform=%s)\n",
		version.Get(), ln.Addr().String(), adapter.ID())
	if opt.onReady != nil {
		opt.onReady(ln.Addr().String())
	}

	errCh := make(chan error, 1)
	go func() { errCh <- srv.Serve(ln) }()

	select {
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdownCtx)
		fmt.Fprintln(stdout, "clash-core 已停止")
		return 0
	case err := <-errCh:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			fmt.Fprintf(stderr, "clash-core: 服务异常退出: %v\n", err)
			return 1
		}
		return 0
	}
}
