// Package api 定义 Clash-Core 对外 HTTP 契约（/api/v1）的共享类型与常量。
//
// 本包是 Go 侧契约的唯一来源；OpenAPI 规范见同目录 openapi.yaml，
// Clash-App 的 shared/ 类型由该规范生成。修改契约的顺序：
// 改 openapi.yaml → 改本包 / internal/api 实现 + 契约测试 → 生成 App 侧类型。
package api

// 接口版本与基础路径。
const (
	APIVersion = "v1"
	BasePath   = "/api/v1"
)

// 平台标识（与 platform SPI 的 PlatformID 取值一致）。
const (
	PlatformWindows = "windows"
	PlatformLinux   = "linux"
	PlatformFnOS    = "fnos"
	PlatformDocker  = "docker"
	PlatformAndroid = "android"
	PlatformMacOS   = "macos"
	PlatformIOS     = "ios"
)

// 健康检查状态。
const HealthStatusOK = "ok"

// 错误码。
const (
	CodeNotFound            = "not_found"
	CodeMethodNotAllowed    = "method_not_allowed"
	CodeInternalError       = "internal_error"
	CodePlatformUnavailable = "platform_unavailable"
)

// Capabilities 是平台能力声明，同时用于 SPI 与 /api/v1/runtime 契约。
// 前端按能力显隐功能，不得按平台名做条件分支。
type Capabilities struct {
	AppIcons             bool `json:"appIcons"`
	AppUpdates           bool `json:"appUpdates"`
	HostProxyEnvironment bool `json:"hostProxyEnvironment"`
	FolderAuth           bool `json:"nativeFolderAuthorization"`
	ExternalCore         bool `json:"externalCore"`
	Tun                  bool `json:"tun"`
	BypassRouter         bool `json:"bypassRouter"`
	InstalledApps        bool `json:"installedApps"`
	Foreground           bool `json:"foreground"`
	AutoStart            bool `json:"autoStart"`
	DeepLink             bool `json:"deepLink"`
	ProxyAuth            bool `json:"proxyAuth"`
	UILanguage           bool `json:"uiLanguage"`
}

// Envelope 是所有成功响应的统一外层结构：{ "data": ... }。
type Envelope[T any] struct {
	Data T `json:"data"`
}

// HealthData 是 GET /api/v1/health 的 data 字段。
type HealthData struct {
	Status  string `json:"status"`
	Version string `json:"version"`
}

// RuntimeInfo 是 GET /api/v1/runtime 的 data 字段。
type RuntimeInfo struct {
	Platform     string       `json:"platform"`
	Version      string       `json:"version"`
	DisplayName  string       `json:"displayName"`
	Capabilities Capabilities `json:"capabilities"`
}

// ErrorBody 是错误响应的 error 字段。
type ErrorBody struct {
	Code      string `json:"code"`
	Message   string `json:"message"`
	Retryable bool   `json:"retryable"`
}

// ErrorResponse 是所有失败响应的统一外层结构：{ "error": { ... } }。
type ErrorResponse struct {
	Error ErrorBody `json:"error"`
}
