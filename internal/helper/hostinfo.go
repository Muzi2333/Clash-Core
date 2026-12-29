package helper

import (
	"runtime"
)

// hostArch 返回当前进程的 CPU 架构（仅用于官方资产命名与诊断输出）。
func hostArch() string { return runtime.GOARCH }
