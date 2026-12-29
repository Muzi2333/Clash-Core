//go:build !windows

package privileged

import (
	"context"
	"net"
	"time"
)

// dialHelper 在 Linux / macOS / fnOS 上通过 Unix domain socket 连接 helper。
func dialHelper(ctx context.Context, socketPath string) (net.Conn, error) {
	return (&net.Dialer{Timeout: 3 * time.Second}).DialContext(ctx, "unix", socketPath)
}
