package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"time"

	"github.com/Muzi2333/clash-core/internal/helper"
	"github.com/Muzi2333/clash-core/internal/platform"
	"github.com/Muzi2333/clash-core/internal/version"
)

// runHelper 实现 serve --role=helper：特权执行层（旧 cmd/clash-for-fnos-helper
// 收敛为 Clash-Core 的单二进制角色之一；平台差异走 platform SPI）。
func runHelper(ctx context.Context, opt serveOptions, stdout, stderr io.Writer) int {
	if err := helper.RequirePrivilege(); err != nil {
		fmt.Fprintf(stderr, "clash-core: %v\n", err)
		return 1
	}
	adapter, err := platform.Current()
	if err != nil {
		fmt.Fprintf(stderr, "clash-core: %v\n", err)
		return 1
	}
	address := opt.listen
	if address == "" {
		address = helper.DefaultHelperAddress(adapter)
	}
	srv, err := helper.New(adapter, helper.Options{Version: version.Get()})
	if err != nil {
		fmt.Fprintf(stderr, "clash-core: 初始化 helper 失败: %v\n", err)
		return 1
	}
	srv.ResetRunIntentOnLaunch()
	if err := srv.ApplyStandaloneStartupPorts(); err != nil {
		fmt.Fprintf(stderr, "clash-core: 应用启动端口失败: %v\n", err)
		return 1
	}
	ln, cleanup, err := helper.Listen(address)
	if err != nil {
		fmt.Fprintf(stderr, "clash-core: helper 监听 %s 失败: %v\n", address, err)
		return 1
	}
	defer cleanup()
	defer ln.Close()
	if _, syncErr := srv.ReconcileProxyEnvironmentOnStartup(); syncErr != nil {
		log.Printf("Proxy environment startup sync failed: %v", syncErr)
	}
	bg, stopBackground := context.WithCancel(context.Background())
	defer stopBackground()
	if err := srv.RefreshLogPolicy(); err != nil {
		log.Printf("Core log retention initialization failed: %v", err)
	}
	go srv.MaintainCoreLogs(bg)
	go func() {
		if err := srv.RestoreStartup(bg, []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second, 15 * time.Second}); err != nil {
			log.Printf("Mihomo bootstrap failed: %v", err)
		}
	}()

	httpSrv := &http.Server{Handler: srv, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute, MaxHeaderBytes: 1 << 20}
	fmt.Fprintf(stdout, "clash-core %s 已启动: %s (role=helper, platform=%s)\n", version.Get(), ln.Addr().String(), adapter.ID())
	if opt.onReady != nil {
		opt.onReady(ln.Addr().String())
	}
	errCh := make(chan error, 1)
	go func() { errCh <- httpSrv.Serve(ln) }()
	select {
	case <-ctx.Done():
		stopBackground()
		srv.StopManaged()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		_ = httpSrv.Shutdown(shutdownCtx)
		fmt.Fprintln(stdout, "clash-core 已停止")
		return 0
	case err := <-errCh:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			fmt.Fprintf(stderr, "clash-core: helper 异常退出: %v\n", err)
			return 1
		}
		return 0
	}
}
