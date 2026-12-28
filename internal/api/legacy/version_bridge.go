package legacy

import coreversion "github.com/Muzi2333/clash-core/internal/version"

// coreVersion 统一读取 Clash-Core 的版本号（旧 web 包原自带 "dev" 占位变量）。
func coreVersion() string { return coreversion.Get() }
