# Clash-Core 设计文档

> 定位：**Mihomo / Clash 的核心能力平台**。只做能力，不做界面；把代理核心管理的一切能力收敛为一个本地/局域网可调用的接口平台。
>
> 版本：v1.0 草案 · 2026-12-28 · 基于对 `Clash-Manager`(v1.7.4, commit `16771d1`) / `Clash-for-fnos`(commit `e37ee52`) / `Clash-Win`(本机 Windows 适配) 三份源码的逐层通读。

---

## 1. 背景与目标

### 1.1 现状问题（源码事实）

| 现状 | 证据 | 后果 |
|---|---|---|
| 业务、特权、平台分支混在一起 | `cmd/clash-for-fnos-web/` 15,621 行、`cmd/clash-for-fnos-helper/` 10,667 行；`platform_windows.go`、`tun_interface_windows.go`、`listen_windows.go` 等平台实现开始堆在业务目录里 | 每上一种新平台都要改上游业务目录，Windows 适配已经在改 `main.go` / `system.go` / `deployment.go` 等业务文件 |
| 前端与后端强耦合在同一个可执行体系里 | Vue 页面直接吃 `/api/*`，`runtime.ts` 用 `APP_PREFIX` 猜平台（无前缀即 `docker`） | 换外壳（Tauri / Android WebView / 浏览器）都要重新处理平台识别与能力开关 |
| 能力矩阵是硬编码的 | `deployment.go` 的 `runtimeCapabilities()` 只有 `native := platform == "fnos"`，5 个布尔能力 | 新平台（windows/android/macos/ios）只能不断打补丁 |
| 传输层绑定 Unix Socket | `privileged/client.go` 的 `DialContext` 写死 `"unix"`，Windows 才后补 `dial_windows.go` | 每个平台都要改同一个客户端文件 |
| 平台壳各自造轮子 | fnOS 用 bash 生命周期脚本（`fpk/cmd/main` 300+ 行），Windows 用 Tauri Rust 拉起两个 sidecar，流程和职责基本重复 | 维护 N 份启动/保活/升级逻辑 |

### 1.2 设计目标

1. **一个核心**：所有「管理 Mihomo」的能力都在 Clash-Core 里实现一次，任何平台壳零业务改动接入。
2. **三层边界清晰**：`能力 API`（对外 HTTP/JSON）、`平台适配 SPI`（每个平台各实现一份）、`特权执行层`（每个平台各实现一份）。
3. **无 UI**：Core 不提供页面、不假设前端框架；附带仅用于调试的只读文档页（OpenAPI）。
4. **可嵌入**：Core 以进程内库（Go module）+ 独立子进程（sidecar）两种形态存在，App 按平台能力自由选择。
5. **能力可声明**：`/api/v1/system/capabilities` 返回完整能力清单，App 据此展示或隐藏功能，而不是把平台判断写进业务代码。

### 1.3 非目标

- 不做订阅/节点分发服务（与上游一致：不提供线路）。
- 不做路由/防火墙的通用网络管理器，只做 Mihomo 代理链路的透明接管。
- 不强制要求 GUI；Core 自身必须可在纯命令行/headless 下完整运行。

---

## 2. 命名与仓库规划

> 用户原文「Clash-Croe」按 **Clash-Core** 命名（英文拼写修正）。仓库形态、品牌层级与 CI 构建决策详见 `04-命名与构建发布规范.md`。

| 仓库 | 职责 | 语言栈 | 产物 |
|---|---|---|---|
| `Clash-Core`（本文件） | 无 UI 能力平台：业务核心 + 平台适配 SPI + 特权执行层 + 接口服务 | Go 1.26+（主）/ Vue 不涉及 | ① Go module `clash-core`；② 统一二进制 `clash-core`（子命令：`serve` / `helper` / `probe` / `doctor`） |
| `Clash-App` | 多平台外壳：UI 适配、系统对接、打包分发 | Vue 3 + TS 共享 SPA；平台外壳按端选型（见 App 文档） | Windows NSIS、Linux DEB/AppImage、fnOS FPK、Android APK/AAB、macOS DMG、iOS IPA |
| `Clash-Core-UI`（可选，未来） | 独立 Web 管理面板（浏览器访问 Core） | Vue 3 + TS | 静态资源放入 Core 的 `web/` 即可，无需单独仓库 |

> 与现有 `Clash-Win` / `Clash-Manager-src` / `Clash-for-fnos` 的关系：前三者是**上游参照与 v1 迁移来源**。Clash-Core 第一版直接**抽取自 `Clash-Manager-src/backend`**，Clash-App 的 Windows 端直接抽取自 `Clash-Win`，fnOS 端抽取自 `Clash-for-fnos/fpk`。旧仓库保留为历史与对照，不继续演进。

---

## 3. 总体架构

```
┌──────────────────────────────────────────────────────────────────────┐
│                          Clash-App（各平台壳）                        │
│  Windows(Tauri) / Linux(GTK+WebKit) / fnOS(FPK Shell) /               │
│  Android(WebView+原生) / macOS / iOS                                  │
└───────────────┬───────────────────────────────┬──────────────────────┘
                │ HTTP/JSON (127.0.0.1:随机端口)   │ 事件流 SSE（可选）
                │ 或 进程内 Go 调用（Android）      │
┌───────────────▼───────────────────────────────▼──────────────────────┐
│                          Clash-Core（单一二进制）                      │
│ ┌──────────────────────────────────────────────────────────────────┐ │
│ │  API 层  /api/v1/*  (REST + SSE + 安全鉴权 + 幂等/长任务)          │ │
│ ├──────────────────────────────────────────────────────────────────┤ │
│ │  业务内核 (platform-agnostic)                                     │ │
│ │  profile / config / rules / proxies / delay / connections /      │ │
│ │  logs / dns / listeners / system-proxy / tun / core / geo /      │ │
│ │  profile-extensions / rule-state / traffic / exit-location       │ │
│ ├──────────────────────────────────────────────────────────────────┤ │
│ │  平台适配 SPI  (platform adapter interface)                       │ │
│ │  Process / Fs / Net / Tun / Proxy / Firewall / InstalledApps /   │ │
│ │  Paths / Elevation / Notify                                     │ │
│ ├──────────────────────────────────────────────────────────────────┤ │
│ │  特权执行层 (elevated helper)                                     │ │
│ │  受白名单约束的系统操作：内核进程管理、TUN 设备、系统代理写入、     │ │
│ │  防火墙/旁路由、安装包/图标、文件读写边界                         │ │
│ └──────────────────────────────────────────────────────────────────┘ │
│              │                        │                             │
│         Mihomo Controller         Mihomo 进程（托管 / 外部）          │
└──────────────┴────────────────────────┴─────────────────────────────┘
```

### 3.1 关键决策

| 决策 | 选择 | 理由 |
|---|---|---|
| Core 是一个二进制还是两个 | **一个二进制 + 多子命令**（`web`/`helper` 合并为 `clash-core serve --role=web\|helper`，或同一二进制按参数降权启动） | 避免两份二进制重复发布；特权实例可用同一二进制以提权令牌启动，减少签名/校验负担 |
| Core↔App 传输 | **本机回环 HTTP + JSON（+ SSE 事件流）**，端口由 App 启动时注入；Android 可用进程内调用 | 与现有 `/api/*` 契约一致，迁移成本最低；SSE 复现现有一堆 `/api/stream/*` |
| 特权通道 | 物理上独立（Unix socket / 命名管道 / 回环 TCP / Android AIDL/Unix socket），**契约统一为 JSON** | 当前 Windows 已用回环 TCP；后续可把回环 TCP 收口为命名管道加固 |
| 前端资源 | Core 不内置 UI，但支持 `--public-dir` 挂载静态资源（向前兼容现有内置前端） | Core 保持无 UI 定位；浏览器管理面板作为可选挂载 |
| 版本 | 语义化版本 `vX.Y.Z`；`/api/v1` 前缀 | 与现有版本注入机制（`VERSION` + `sync-version.sh`）衔接 |

### 3.2 双进程模型（沿用并强化现有设计）

```
App 进程（普通权限）
  └─ spawn ─> clash-core serve --role=web   （普通权限，业务 API + 前端/SPI 调用）
                  └─ IPC ─> clash-core serve --role=helper （特权，仅白名单系统操作）
                                └─ exec ─> mihomo（托管内核）
```

- **web 角色**：只做业务与聚合；不直接碰系统级资源，所有特权动作走 helper。
- **helper 角色**：只用白名单 API，拒绝任意命令执行；每个端点标注所需特权等级。
- **降权原则**：能不用特权就不进 helper。当前 `config.go` 的配置事务、备份、校验、`geo.go` 的 GEO 下载校验等纯文件操作放在 web；仅「写系统目录/系统设置、启停内核进程、建 TUN」进 helper。

---

## 4. 模块划分（对现有源码的归并）

| Core 模块 | 来源（现有源码） | 平台无关性 | 说明 |
|---|---|---|---|
| **M1 profile 订阅配置** | `web/profiles.go`、`web/profile_sequence_editor.go`、`internal/configyaml/*`、`web/delay_settings.go` | 纯逻辑 | 订阅增删改查、导入、更新、增强（规则/节点/代理组/覆写/脚本）、全局规则、订阅 UA |
| **M2 config 配置文件** | `web/config_editor.go`、`web/config_reload.go`、`helper/config.go` 的校验/备份部分 | 纯逻辑 + 路径 | YAML 读取/校验/备份/应用；事务状态机保留，但「写启动配置」是平台路径决策 |
| **M3 rules 规则** | `web/rule_state.go`、`web/rule_toggle.go`、`web/rules_snapshot.go`、`internal/ruleimport/*` | 纯逻辑 | 规则查看、运行时开关、规则集更新、导入 |
| **M4 proxies 代理** | `web/delay_batch.go`、`internal/mihomo/delay.go`、`web/exit_location.go` | 纯逻辑 | 代理组/节点、延迟测试（批处理流）、出口位置 |
| **M5 connections/logs 连接与日志** | `web/dashboard_stream.go`、`web/traffic_history.go`、`web/traffic_totals.go`、`web/logs.go`、`internal/logstore/*`、`internal/mihomolog/*` | 纯逻辑 | 实时流量、连接统计、日志流与历史 |
| **M6 dns/network 网络** | `web/system.go` 的 network 部分、`helper/network_ports.go`、`web/independent_listeners.go`、`internal/configyaml/{lan,dns_hijack,independent_listeners,proxy_auth}.go` | 纯逻辑 + 平台 SPI | 端口、局域网访问、IPv6、DNS/Fake IP、独立监听入口、代理认证 |
| **M7 system-proxy 系统代理** | `helper` 的 `/system/proxy-environment/*`、`web` 的 `SystemProxyCard` 后端 | **平台 SPI** | 各平台差异最大：Linux 环境变量、Windows 注册表+WinHTTP、Android VPN、macOS networksetup |
| **M8 tun 透明代理** | `helper/tun_*.go`、`helper/tun_platform_*.go`、`web/tun_state.go` | **平台 SPI** | 内核侧配置通用；设备探测/权限/路由各平台不同 |
| **M9 core 内核管理** | `helper/operations.go`、`helper/startup.go`、`helper/bundled_upgrade.go`、`helper/geo.go`、`web/core_download.go`、`web/core_update_progress.go`、`web/release_fetch.go` | 进程 SPI | 托管/外部模式、下载校验、版本检查、安装/回滚、自动启动 |
| **M10 app-update 应用更新** | `web/system.go` 的 app update 部分、`internal/appupdate/*`、`helper/app_update.go` | **平台 SPI** | fnOS 走应用中心，Windows 走安装包/updater，Android 走商店/自更新 |
| **M11 installed-apps 已安装应用** | `internal/fnosapps/*` | **平台 SPI** | 仅 fnOS 有「排除飞牛应用」；其他平台按需实现（macOS/Windows 可枚举已装程序） |
| **M12 bypass 旁路由** | `helper/bypass_*.go`、`helper/firewall_rules.go`、`web/bypass_setup.go` | **平台 SPI（可选能力）** | 目前仅 Linux/fnOS 有；作为可选能力声明，其他平台隐藏 |
| **M13 auth 鉴权** | `web/auth.go`、`web/app_install_csrf.go` | 纯逻辑 + 策略 | 本地 shell 启动可免登录（免密）；远程/浏览器访问保留账号密码 |
| **M14 settings/appsettings 设置** | `internal/appsettings/store.go`、`web/main.go` 的 settings 段 | 纯逻辑 | 通用设置、代理环境变量、延迟设置等 |

### 4.1 现有 Web API 收敛（v1 契约草案）

保留现有路径习惯，统一加 `/api/v1` 前缀，并补充「系统/能力/任务」三组：

```
# 系统与能力
GET  /api/v1/health
GET  /api/v1/runtime            # 版本/平台/显示名/能力清单
POST /api/v1/runtime/reload     # 配置热重载（原 /api/config/reload 等）

# 订阅与配置
GET|POST /api/v1/profiles                    GET|PUT|DELETE /api/v1/profiles/{id}
POST     /api/v1/profiles/{id}/update        POST /api/v1/profiles/{id}/apply
GET|PUT  /api/v1/profiles/{id}/extensions/{kind}   # 规则/节点/代理组 增强
GET|PUT  /api/v1/config/raw    POST /api/v1/config/validate   POST /api/v1/config/apply
GET      /api/v1/config/backups              POST /api/v1/config/backups/{id}/restore

# 运行态
GET /api/v1/status              GET /api/v1/proxies            PUT /api/v1/proxies/{group}
GET /api/v1/rules               PATCH /api/v1/rules/disable    GET|PUT /api/v1/rule-providers
GET /api/v1/connections         DELETE /api/v1/connections/{id} DELETE /api/v1/connections
GET /api/v1/delays              POST /api/v1/delays            GET /api/v1/delays/{id}/stream
GET /api/v1/logs/history        GET /api/v1/stream/logs        GET /api/v1/stream/traffic
GET /api/v1/stream/dashboard    GET /api/v1/stream/memory

# 网络与 TUN
GET|PUT /api/v1/network/settings     GET /api/v1/network/tun/state
GET     /api/v1/network/tun/diagnostics   POST /api/v1/network/tun/repair
PUT     /api/v1/network/tun          GET|PUT /api/v1/independent-listeners
GET|PUT /api/v1/system-proxy         POST /api/v1/system-proxy/sync

# 内核与 GEO
GET  /api/v1/core                    POST /api/v1/core/start|stop|restart
POST /api/v1/core/update             GET  /api/v1/core/update/progress
GET  /api/v1/geo/status              POST /api/v1/geo/update|download

# 可选能力（按 capabilities 暴露）
GET|POST /api/v1/bypass/*            GET|PUT /api/v1/installed-apps/*
```

> 迁移策略：v1 发布期同时提供旧 `/api/*` 别名（重定向/转发），Clash-App 的共享 SPA 只需替换 `api.ts` 的基础前缀即可完成迁移。

### 4.2 SSE 事件流

现有 `dashboard_stream.go` 等多路流合并为统一事件主题，避免每加一项就多开一条 SSE：

```
GET /api/v1/stream/events?topics=traffic,memory,dashboard,logs,delay:{id},tun,core,profiles
```

事件格式统一为 `{topic, ts, data}`，App 按订阅的 topic 渲染。

---

## 5. 平台适配 SPI（核心中的核心）

### 5.1 接口定义（Go 侧，示意）

```go
// 平台标识
type PlatformID string // "windows" | "linux" | "fnos" | "docker" | "android" | "macos" | "ios"

// 能力声明：App 与 Core 两侧共用
type Capabilities struct {
    AppIcons     bool `json:"appIcons"`
    AppUpdates   bool `json:"appUpdates"`
    HostProxyEnv bool `json:"hostProxyEnvironment"`
    FolderAuth   bool `json:"nativeFolderAuthorization"`
    ExternalCore bool `json:"externalCore"`
    // v1 新增
    Tun          bool `json:"tun"`          // 支持 TUN 设备创建
    BypassRouter bool `json:"bypassRouter"` // 支持旁路由透明代理
    InstalledApps bool `json:"installedApps"`
    Foreground   bool `json:"foreground"`   // 移动端前台服务
    AutoStart    bool `json:"autoStart"`    // 开机自启
    DeepLink     bool `json:"deepLink"`     // 外部深链唤起
    ProxyAuth    bool `json:"proxyAuth"`    // 代理认证账号
    UILanguage   bool `json:"uiLanguage"`   // 内置界面语言包（App 也可自带）
}

type Adapter interface {
    ID() PlatformID
    Capabilities() Capabilities

    // 路径与身份
    Paths() PathLayout          // ConfigDir / StateDir / AppDir / RuntimeDir
    Elevation() Elevation       // Required / Optional / None；当前是否已提权

    // 进程与内核
    Process() ProcessManager    // 启动/停止/存活探测/优雅终止/进程组
    CoreBinaryName() string     // mihomo.exe / mihomo / ...
    Tun() TunAdapter            // 设备探测/创建/权限/诊断
    Proxy() ProxyAdapter        // 系统代理写入/清除/状态读取
    Firewall() FirewallAdapter  // 可选：旁路由规则（含 nftables/route/wfp）
    InstalledApps() AppFinder   // 可选：已安装应用枚举

    // 平台杂项
    Notify() NotifyAdapter      // 托盘/通知（可选）
    Update() UpdateAdapter      // 应用更新渠道（可选）
    DeepLink() DeepLinkAdapter  // 深链（可选）
}
```

### 5.2 现有 v1.7.4 平台的 SPI 映射（迁移清单）

| SPI | linux/fnos（当前实现位置） | windows（Clash-Win 已实现） | android（新） | macos（未来） | ios（未来） |
|---|---|---|---|---|---|
| Paths | `TRIM_PKGETC/TRIM_PKGVAR` 或 `APP_CONFIG_DIR/APP_STATE_DIR` | `%APPDATA%\com.clashmanager.desktop\{etc,var}` | App 私有目录 + SAF 共享 | `~/Library/Application Support/...` | App 沙盒 |
| Elevation | root helper（`os.Geteuid()==0`） | `processElevated()`（UAC） | 不需要（VpnService 自带权限模型） | 需要授权弹窗（`AuthorizationExecuteWithPrivileges` / SMJobBless） | 无特权概念（NetworkExtension 授权） |
| Process | `os/exec` + `syscall` 信号 | `platform_windows.go`（`OpenProcess`/`TerminateProcess`/`CTRL_BREAK_EVENT`） | 不单独起进程：Mihomo 以 Go 库（mihomo package）嵌入 Android（见 8.3） | `os/exec` + 信号（同一 Unix 实现） | 同 Android 嵌入 |
| Transport | `unix` socket | 回环 TCP（后续可收口命名管道） | Unix socket + Binder/本地端口 | unix socket | 进程内 |
| Tun | `tun_device_linux.go`（/dev/net/tun + ioctl） | `tun_interface_windows.go`（`GetAdaptersAddresses` + wintun.dll） | `VpnService`（Android 只提供 fd，Mihomo 用 `Tun` 入 fd 模式） | `utun` 设备 | `NEPacketTunnelProvider`（只提供 tun fd） |
| Proxy | `/etc/environment`、`/etc/profile`、`/etc/bash.bashrc` | 注册表 Internet Settings + WinHTTP | 不适用（VPN 接管全流量；可提供"代理模式"仅写 Wi-Fi 代理，默认关） | `networksetup`（HTTP/HTTPS/SOCKS） | 不适用 |
| Firewall/旁路由 | nftables + iproute2（`bypass_*`） | 不支持（capability=false） | 不适用 | 可选（pf） | 不适用 |
| InstalledApps | fnOS 应用发现（`fnosapps`） | 可枚举已装程序（可选） | PackageManager | /Applications 扫描（可选） | 无 |
| Update | fnOS 应用中心本机接口 | Tauri updater + NSIS | 应用内下载 APK / 商店 | Sparkle / 自更新 | App Store |
| Notify | fnOS 图标/窗口 | 托盘（`tray.rs`） | 通知渠道 + 前台通知 | 菜单栏 | 无（系统） |
| DeepLink | `clash://` | `clash://`（`deep_link.rs`） | `clash://` Intent Filter | `clash://` URL Scheme | `clash://` URL Scheme |

### 5.3 能力矩阵（`/api/v1/runtime` 返回）

| 能力 | windows | linux | fnos | docker | android | macos | ios |
|---|---|---|---|---|---|---|---|
| `tun` | ✅（管理员） | ✅ | ✅ | ✅（host 模式） | ✅（VPN） | ✅ | ✅（隧道扩展） |
| `hostProxyEnvironment` | ✅（注册表） | ✅（env 文件） | ✅（env 文件） | ❌ | ❌（可选 Wi-Fi 代理） | ✅（networksetup） | ❌ |
| `bypassRouter` | ❌ | ✅ | ✅ | ❌（bridge） | ❌ | ❌（可选） | ❌ |
| `installedApps` | ❌（可选，P1 未实现） | ❌ | ✅ | ❌ | ✅ | ✅（可选） | ❌ |
| `appIcons` | ❌（用系统图标） | ❌ | ✅ | ❌ | ✅（自适应图标） | ❌ | ❌ |
| `appUpdates` | ❌（P1 暂未接入外壳更新，W6） | ✅（DEB） | ✅（应用中心） | ❌（拉镜像） | ✅（APK/商店） | ✅ | ✅（商店） |
| `externalCore` | ✅ | ✅ | ✅ | ✅ | ❌（内置嵌入） | ✅ | ❌ |
| `foreground` | ❌ | ❌ | ❌ | ❌ | ✅（前台服务保活） | ❌ | ❌ |
| `autoStart` | ✅（注册表 Run / 计划任务） | ✅（systemd） | ✅（fnOS） | ❌ | ✅（BOOT_COMPLETED → 仅代理模式） | ✅ | ❌ |
| `deepLink` | ✅ | ✅ | ✅ | ❌（无桌面壳） | ✅ | ✅ | ✅ |
| `nativeFolderAuthorization` | ❌ | ❌ | ✅（fnOS 访问权限） | ❌ | ❌ | ❌ | ❌ |
| `proxyAuth` | ✅ | ✅ | ✅ | ❌ | ✅ | ✅ | ✅ |
| `uiLanguage` | ✅ | ✅ | ✅ | ❌ | ✅ | ✅ | ✅ |

> 前端 `runtime.ts` 不再用 `platform === 'windows'` 判断显示哪些功能，而是**按 capability 字段**判断。这样新增平台不用改前端任何判断分支。
>
> 校验：`internal/platform` 的 `TestCapabilityMatrixMatchesDesignDoc` 会解析本表并与 `CapabilityMatrix` 逐项比对；改动任一方都会导致 CI 失败。
> 说明：Windows 的 `installedApps` 标注为「可选」，P1 阶段 helper 未实现 Windows 已装程序枚举（非 fnOS 平台返回 409），故能力矩阵按实际声明为 `false`；后续实现后再开启。

---

## 6. 特权执行层（Helper）设计

### 6.1 安全模型

| 原则 | 落地 |
|---|---|
| 最小权限 | helper 只暴露白名单端点（沿用现有 40+ 端点），不接受「执行任意命令」「任意路径写入」 |
| 仅本机可达 | Unix socket 权限 `0660`；Windows 回环 TCP（v2 收紧为命名管道 + 校验 App 进程 SID）；Android 用 `LocalSocket`（`SELinux` 隔离） |
| 调用方鉴权 | 现有 `PRIV_SOCKET_PATH` 无鉴权依赖「仅本机」；v1 增加 **一次性 token**（App 启动时注入 `CORE_HELPER_TOKEN`，helper 校验 `Authorization: Bearer`），防其他本机进程误调或滥用 |
| 操作边界 | 所有写路径经 `PathGuard`：白名单目录（Config/State/Runtime）+ 拒绝 `..` 与符号链接逃逸 |
| 幂等与回滚 | 配置事务：`prepare → validate → apply → commit/rollback`（沿用现有 `config.go` 的状态机），失败自动回滚 |
| 权限声明 | 每个端点声明 `RequiredCapability`，helper 启动时与自身能力对照，避免在无 capability 的平台误调 |

### 6.2 端点分层

| 层 | 端点（示例） | 说明 |
|---|---|---|
| 只读探测 | `/status`、`/bootstrap/status`、`/network/tun/diagnostics`、`/geo/status` | 任何平台都可有 |
| 进程与内核 | `/core/install`、`/core/select-mode`、`/core/start-managed`、`/core/stop-managed`、`/core/restart-managed`、`/core/rollback`、`/core/commit` | 需 `Process` SPI |
| 配置与文件 | `/config/sync`、`/config/activate`、`/config/validate`、`/config/rollback`、`/config/commit`、`/config/read-path`、`/config/inspect-path` | `PathGuard` 约束 |
| 网络 | `/network/tun`、`/network/tun/repair`、`/network/update`、`/network/bypass/*` | 需对应 SPI |
| 系统代理 | `/system/proxy-environment/*` | 需 `hostProxyEnvironment` |
| 平台可选 | `/app/icon/*`、`/app/update/*`、`/system/installed-apps` | 按平台 capability 关闭入口 |

### 6.3 与现有实现的兼容

- 现有 Windows 的 `platform_windows.go` / `listen_windows.go` / `dial_windows.go` / `tun_interface_windows.go` / `proxy_windows.go` / `processes_windows.go` / `lock_windows.go` / `parentwatch` 全部**归位到 `platform/windows/` 包**，不再散落在业务目录。
- 现有 helper 的 `switch path { case ... }` 路由框架保留，作为 helper 的 HTTP handler；核心逻辑按模块拆入 `internal/` 下各包，业务文件不再有 `if runtime.GOOS == "windows"` 分支。
- Unix 信号与 Windows 控制台事件统一由 `ProcessManager.Signal(pid, sigProbe|sigTerm|sigKill)` 表达，调用方不感知平台。

---

## 7. 数据与目录约定

| 目录 | 内容 | 平台取值 |
|---|---|---|
| ConfigDir | settings、profiles、config、rule-state、backups | Windows `%APPDATA%\Clash\etc`；Linux `~/.config/clash-core` 或 `/etc/clash-core`；fnOS `TRIM_PKGETC`；Android `filesDir/etc` |
| StateDir | managed-core、mihomo.log、runtime 状态、临时下载 | Windows `%APPDATA%\Clash\var`；Linux `~/.local/share/clash-core` 或 `/var/lib/clash-core`；fnOS `TRIM_PKGVAR`；Android `filesDir/var` |
| RuntimeDir | socket / pid / lock（可短命） | Linux `/run/clash-core`；Windows 用命名管道 + `%LOCALAPPDATA%\Clash\runtime`；Android 私有目录 |
| AppDir | 应用资源根（bundled core、wintun.dll、静态 UI 回退） | Windows `%APPDATA%\Clash`（`CORE_APP_DIR` 可覆盖） |

> 环境变量覆盖：`CORE_CONFIG_DIR` / `CORE_STATE_DIR` / `CORE_RUNTIME_DIR` / `CORE_APP_DIR`（优先级高于平台默认路径）。

**迁移兼容**：Core 首次启动检测现有 `Clash-Manager`/`Clash-Win` 数据目录（`%APPDATA%\com.clashmanager.desktop`、`/var/apps/clash-for-fnos`），提供一次性「导入既有数据」命令 `clash-core migrate --from <dir>`，避免用户重配订阅。

---

## 8. 各平台技术路线（Core 侧）

### 8.1 Windows
- 进程：普通权限 `clash-core serve --role=web`；管理员 `clash-core serve --role=helper`（App 通过 UAC 启动）。
- 内核：`mihomo-windows-amd64-v2-*.zip`（已实现）+ 内置 `wintun.dll`（已实现）。
- TUN 探测：`GetAdaptersAddresses` 匹配 `Meta` 适配器（已实现）。
- 系统代理：注册表 `HKCU\...\Internet Settings`（ProxyEnable/ProxyServer/ProxyOverride）+ WinHTTP（已实现）。
- 传输：现有回环 TCP（`127.0.0.1:17891`）；v2 收紧为命名管道 `\\.\pipe\clash-core-helper`。

### 8.2 Linux / fnOS
- 保持现有 unix socket + root helper；systemd / fnOS 生命周期脚本属于 App 层（见 App 文档），Core 只提供 `serve` 命令。
- `tun` 走 `/dev/net/tun`；旁路由走 nftables（可选 capability）。
- Linux 发行版：systemd unit 由 App 安装包提供，exec `clash-core serve --role=web` + `clash-core serve --role=helper`。

### 8.3 Android（关键差异）
- **不起子进程**：Android 10+ 对可执行文件限制严格，方案是 **Core 以 Go 库（`clash-core` 的 `internal/` + `cmd` 去掉 main）嵌入 Android 进程**，或使用 `gobind`/`gomobile` 生成 AAR。Mihomo 本身是 Go，可作为库直接嵌入（Mihomo 官方支持 `Mihomo` Go 包 + `Tun` fd 注入）。
- **TUN**：`VpnService.Builder` 创建 fd → 交给嵌入的 Mihomo（`tun` 走 fd 而非 wintun/utun）。
- **保活**：前台服务 `specialUse`/`dataSync` + 常驻通知；`ACTION_QUERY_PACKAGE_RESTART`/`BOOT_COMPLETED` 按需自启（仅「仅代理模式」）。
- **数据**：`Context.filesDir` 下的 `etc/var`；订阅文件通过 SAF 授权。
- **Core 角色**：Android 上 `serve --role=web` 以本地 HTTP（`127.0.0.1:随机端口`）提供给 WebView，或直接进程内调用 Go 库，省掉 IPC。

### 8.4 macOS（未来）
- 权限：TUN 需 `NetworkExtension`（`utun`）或 `Sparkle`/`SMJobBless` 提权 helper；系统代理 `networksetup`。
- 分发：DMG + 公证（notarization）+ Sparkle 更新。
- Core 代码几乎无改动：`Process` 复用 Unix 实现（信号、`os/exec`），`Tun` 新增 `utun` 探测，`Proxy` 新增 `networksetup` 适配。

### 8.5 iOS（未来）
- **限制最多**：不允许子进程，必须用 `NetworkExtension`（`NEPacketTunnelProvider`）提供 tun fd，Mihomo 以库嵌入扩展；内存上限严格（扩展 ~15–30MB），需裁剪配置与日志。
- Core 在 iOS 上退化为「库模式」：不启 HTTP 服务，App 直接调用 Go 导出的 `Core.Start/Stop/Reload/Proxies...` API（gomobile 绑定）。
- 系统代理不可设；只做 TUN（VPN 模式）。
- 分发仅 App Store。

---

## 9. 接口契约细则

### 9.1 响应约定
- 成功：`{ "data": ... }` 或直接对象（保持现有兼容，v1 统一为 `{ "data": ... }`，用适配层兼容旧读取）。
- 错误：`{ "error": { "code": "core_not_running", "message": "...", "retryable": true } }`，HTTP 状态码语义化。
- 长任务：`POST` 返回 `202 { "jobId": "..." }`，`GET /api/v1/jobs/{id}` 查进度，`/api/v1/jobs/{id}/stream` 订阅（替代现有 `core_update_progress` 等零散进度接口）。

### 9.2 幂等与并发
- 写操作支持 `Idempotency-Key` 头（同 key 72h 内返回首次结果）。
- 配置事务全局串行（沿用现有锁），并明确返回 `409 conflict` 与当前事务状态。

### 9.3 鉴权
- `--role=web`：`APP_AUTH_USER/PASSWORD` 或「本地壳启动的免登录 token」。口令仅非本地环境启用（沿用现有 Windows 免登录思路，但改为**策略配置**而不是 `platform == "windows"` 硬编码）。
- `--role=helper`：`CORE_HELPER_TOKEN` 必需。
- 远程访问（局域网）默认关闭，需显式 `--listen 0.0.0.0:17890` + 强密码。

---

## 10. 仓库结构

```
Clash-Core/
├── go.mod                     module github.com/Muzi2333/clash-core
├── cmd/clash-core/main.go     子命令：serve / migrate / doctor / probe / version
├── internal/
│   ├── api/                   HTTP 路由 + 中间件（鉴权、幂等、任务）
│   ├── core/                  业务内核（platform 无关）
│   │   ├── profile/  config/  rules/  proxy/  connection/  log/
│   │   ├── dns/      network/  tun/    sysproxy/ coremgr/  geo/
│   │   └── bypass/   appupdate/  installedapps/
│   ├── platform/              SPI 接口定义 + 注册表（adapter.go）
│   ├── helper/                特权执行层（白名单端点，按平台注册）
│   ├── transport/             unix / tcp / pipe / local（Android）
│   ├── mihomo/                Controller 客户端（复用 internal/mihomo）
│   ├── configyaml/  ruleimport/  logstore/  appsettings/  parentwatch/
│   └── version/
├── platform/                  SPI 的 Go 实现（顶层目录，按 OS 分 + build tags）
│   ├── windows/  linux/  fnos/  android/  darwin/
├── pkg/api/                   /api/v1 契约（OpenAPI + Go 类型，App 的 shared/ 由它生成）
├── resources/core/            内置 Mihomo 资产（按平台/架构）
├── assets/geodata/            基础 GEO 数据
├── docs/                      设计文档 + 接口说明
└── .github/workflows/         ci.yml（vet/test/无平台分支检查）+ release.yml（交叉编译矩阵）
```

> 平台目录放在顶层 `platform/<os>/`（与 App 的 `platforms/<os>/` 对齐命名语义）；`internal/platform` 只保留 SPI 接口定义与注册表，避免循环依赖。

### 10.1 依赖约束
- `internal/core/*` **禁止** import `platform/<具体平台>`，只能 import `platform` 包的接口。
- `platform/<os>` 只依赖标准库 + `golang.org/x/sys`（必要时）。
- `internal/helper` 的每个端点必须声明能力依赖，用 `//go:build` 或运行期能力检查。

---

## 11. 构建、发布与版本

| 产物 | 平台 | 说明 |
|---|---|---|
| `clash-core`（linux-amd64 / arm64 / armv7、windows-amd64、darwin-amd64/arm64） | 服务端/桌面 | 纯 Go 交叉编译，`CGO_ENABLED=0`（走纯 Go 实现；Android/iOS 用 `-tags` 嵌入） |
| `clash-core.aar`（Android） | 移动 | `gomobile bind` 生成的库 + JNI 包装 |
| `ClashCore.xcframework`（iOS） | 移动 | `gomobile bind` 或 cgo 包装 |

- 版本来源：仓库根 `VERSION` + `git describe`；`--version` 输出 `{version, commit, mihomoVersion, platform}`。
- 兼容策略：`/api/v1` 内只做向后兼容的字段追加；破坏性变更升 `/api/v2`，旧版保留至少 2 个小版本。
- **构建全部在 GitHub Actions 完成（本地零工具链）**：`release.yml` 用 `GOOS/GOARCH` 矩阵交叉编译并生成 `SHA256SUMS.txt`，产物挂 GitHub Release；App 构建按 `core.lock` 下载并校验 sha256，不在本地编译 Core。详见 `04-命名与构建发布规范.md`。

---

## 12. 安全与合规

| 项 | 措施 |
|---|---|
| 代码签名 | Windows Authenticode、macOS 公证、Android 签名、Linux 仓库签名 |
| 更新校验 | 下载资产必须校验 SHA-256（复用现有 `bundled-core.json` / Release digest 逻辑） |
| 许可 | **GPL-3.0**：Core 与 Mihomo 同为 GPL，衍生作品必须开源；Core 库可被闭源 App 链接的前提是 App 也遵守 GPL（需在立项时确认 App 的授权模式） |
| 敏感信息 | 订阅 URL、controller secret 不明文落日志；`secret` 仅存于 ConfigDir 且权限 `0600` |
| 越权防护 | Helper 白名单 + PathGuard + token；拒绝任意路径/任意命令 |
| 远程暴露 | 默认仅回环；开放局域网需显式配置 + 强密码 + 可选 IP 白名单 |

---

## 13. 测试策略

| 层级 | 方式 |
|---|---|
| 单元测试 | 每个 `internal/core/*` 包覆盖率目标 ≥ 70%；表驱动测试；配置文件用 `testdata/` |
| 平台 SPI 契约测试 | `platform/adaptortest` 提供公共契约用例（Paths/Process/Tun 模拟），每个平台实现跑一遍 |
| 集成测试 | `httptest` 起 Web 路由 + fake Mihomo Controller（复用现有 `main_test.go` 模式）；必须使用隔离的临时 ConfigDir/StateDir（避免历史踩坑：夹具污染真实配置） |
| 端到端 | 仅真机/VM：Windows 用管理员会话跑 `doctor`，Linux 用容器或 rootless 模拟；Android 用模拟器 + 真机 VPN |
| 性能 | 订阅解析大文件、1000+ 规则、延迟批量测试用基准测试（benchstat） |

---

## 14. 迁移路线（从 v1.7.4 抽取）

| 阶段 | 内容 | 产出 |
|---|---|---|
| **C0 骨架** | 建仓库、`go.mod`、`cmd/clash-core` 单二进制、`/api/v1/health`、配置/路径抽象、现有测试可跑 | 能启动的空壳 |
| **C1 业务搬迁** | 按模块搬 `internal/*` 与 `web` 业务文件到 `internal/core/*`，去掉平台分支；保留旧 `/api/*` 别名 | 功能等价的 Core（以 Windows 为等价基线） |
| **C2 SPI 化** | 引入 `platform` 接口全量定义；Windows 从 `Clash-Win` 归位实现、Linux 先行实现（fnOS 复用 Linux 实现）；能力矩阵改为 SPI 输出 | Windows/Linux 双平台 Core 可跑 |
| **C3 helper 收敛** | web/helper 合为单二进制双角色；加 token 鉴权、PathGuard、能力声明；`jobs` 统一进度 | 安全模型生效 |
| **C4 移动端** | Android 库模式 + VPN fd 注入；iOS 预留（XCFramework + 扩展） | Android Core 可用 |
| **C5 发布** | 多平台交叉编译流水线、版本注入、校验和、断点续传下载 | 可发布制品 |

> 每个阶段都要求：现有 `Clash-Manager` 的功能一个不丢；用同一套 Black-box 用例（HTTP 契约测试）回归。
> **执行顺序**：C0–C5 是能力阶段编号，**实际平台交付顺序与阶段门控以 `05-实施计划与里程碑.md` §2 为准**（P1 Windows → P2 Android → P3 FnOS → P4 Linux；macOS/iOS 暂缓）。C3 在 P1（Windows）阶段内随 W2/W3 一并收敛。

---

## 15. 风险与待验证

| 风险 | 影响 | 缓解 |
|---|---|---|
| GPL-3.0 传染性 | App 若闭源将违反许可 | 立项时确定 App 授权；或把 Core 保留 GPL、App 也 GPL；商业闭源则需与作者另行协商（上游不是我们） |
| Android 嵌入 Mihomo 的可行性/体积 | 需 `gomobile` + 裁剪 Mihomo 模块；Mihomo 依赖 `gVisor`/netstack 体积较大 | 先做技术验证（PoC）再排期；备选：Android 仍起子进程（部分 ROM 允许，需实机测） |
| iOS 内存限制 | 扩展内存受限，Mihomo 可能超限 | 裁剪日志/GEO/规则集；限制并发；真机压测 |
| Windows 命名管道 vs 回环 TCP | 回环 TCP 任何本机进程可探测 | v2 收紧为命名管道 + App SID 校验 |
| 用户数据迁移 | 老用户升级后找不到订阅 | `migrate` 命令 + App 首次启动引导 |
| 跨平台二进制签名成本 | Windows/macOS 证书与公证费用/流程 | 尽早申请证书；CI 里预置签名环节 |

---

## 16. 验收标准（Core v1）

- [ ] 三平台（Windows / Linux / fnOS）用同一二进制 + 同一 SPA 完成：订阅导入、规则开关、代理切换、延迟测试、连接/日志、TUN 开关、系统代理、内核更新。
- [ ] 业务代码中 `if runtime.GOOS` / `platform == "windows"` 的判断数为 **0**（全部收敛到 `platform/*`）。
- [ ] `/api/v1/runtime` 的 capabilities 驱动前端全部功能显隐。
- [ ] `clash-core doctor` 在三个平台均返回结构化健康报告（含权限、内核、TUN、系统代理、端口）。
- [ ] 迁移自 v1.7.4 的用户数据 100% 可用（订阅、配置、规则开关、TUN 设置）。
