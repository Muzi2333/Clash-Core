# sing_tun.New nil-Close 上游 bug 诊断补丁

`metacubex/mihomo v1.19.36` 的 `listener/sing_tun/server.go:333-338` 在 New 失败路径
直接 `l.Close()` 而 l 可能为 nil，panic 会吞掉真实错误（真机 Android 17 上曾以此掩盖
`` "`auto-route` is required by `auto-redirect`" ``）。

调试方法（本地 fork 已放在 `Clash-Core/local-mihomo/`，不入库）：
1. go.mod 临时追加 `replace github.com/metacubex/mihomo v1.19.36 => ./local-mihomo`
2. fork 内 server.go 已修复 nil Close 并打印真实错误（含日志）
3. 正常 gomobile bind 构建即可在 GoLog 中看到 `[TUN] sing_tun.New failed: <真实错误>`

