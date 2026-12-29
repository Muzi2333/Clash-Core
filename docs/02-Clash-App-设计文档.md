# Clash-App 设计文档

> 定位：**Clash-Core 的多平台外壳与平台特化层**。把同一个「核心能力平台」交付到 Windows / Linux / fnOS / Android（以及未来的 macOS / iOS），负责各平台的系统对接、UI 适配与打包分发。
>
> 版本：v1.0 草案 · 2026-12-28 · 依赖 `Clash-Core`（见 `01-Clash-Core-设计文档.md`）

---

## 1. 目标与边界

### 1.1 目标

1. **一套 SPA，多端复用**：所有界面（8 个页面 + 旁路由等）只维护一份 Vue 3 + TypeScript 代码，按能力声明动态显隐，不按平台写 `if`。
2. **薄壳**：每个平台的壳只做三件事 —— 拉起并守护 Core、提供 WebView/窗口、做平台专属系统对接（托盘、通知、VPN、权限、更新）。
3. **打包即适配**：fnOS FPK、Linux DEB、Windows NSIS、Android APK/AAB、macOS DMG、iOS IPA 由统一的发布流水线产出。
4. **能力驱动**：Core 的 `/api/v1/runtime` capabilities 决定壳的钩子与界面显隐，新增平台不改业务与 UI 逻辑。

### 1.2 不做

- 不实现任何代理业务逻辑（订阅解析、规则、延迟、连接、日志全在 Core）。
- 不做自定义 Mihomo 内核分叉（使用官方 Mihomo 资产）。
- 不内置节点/订阅服务。

### 1.3 与现有仓库的关系

| 现有 | 抽取到 Clash-App 的部分 |
|---|---|
| `Clash-Win` | Windows 壳（Tauri：`sidecars.rs`、`tray.rs`、`deep_link.rs`、`updater.rs`、`core_control.rs`、`stale_cleanup.rs`）+ NSIS 构建脚本 `build-windows.sh` |
| `Clash-for-fnos` | fnOS 壳（`fpk/`：manifest、`cmd/main` 生命周期脚本、privilege 配置、图标与窗口入口、`scripts/fetch-upstream.sh`、`build-manual.sh`、`audit-fpk.py`） |
| `Clash-Manager` | 共享前端（`web/`）作为 App 的 `ui/` 基础，去掉平台分支改为能力驱动 |
| 新增 | Linux 壳（GTK/WebKit 或 Electron-lite 方案）、Android 壳（Kotlin + WebView + VpnService）、macOS/iOS 壳（未来） |

---

## 2. 分层架构

```
┌──────────────────────────────────────────────────────────────┐
│                     UI 层（共享 SPA）                          │
│  Vue 3 + TS：pages(Dashboard/Proxies/Profiles/Config/Rules/   │
│  Connections/Logs/Settings/Bypass) + 组件库 + 语言包           │
│  通过 /api/v1/* 与 Core 通信；按 capabilities 显隐功能          │
└───────────────────────────┬──────────────────────────────────┘
                            │ HTTP/JSON + SSE（127.0.0.1:随机端口）
┌───────────────────────────▼──────────────────────────────────┐
│                    Core 桥接层（各端不同）                      │
│  Windows/Linux/macOS：spawn clash-core 进程并管理              │
│  fnOS：FPK 生命周期脚本管理                                    │
│  Android：进程内 Go 库（gomobile）或本地端口                    │
└───────────────────────────┬──────────────────────────────────┘
                            │
┌───────────────────────────▼──────────────────────────────────┐
│                  平台壳（Platform Shell）                      │
│  ┌──────────┬──────────┬──────────┬──────────┬─────────────┐  │
│  │ Windows  │ Linux    │ fnOS     │ Android  │ macOS / iOS │  │
│  │ Tauri 2  │ GTK+WK2  │ FPK Shell│ Kotlin +  │ Swift/      │  │
│  │ (Rust)   │ or Tauri │ (bash)   │ WebView   │ SwiftUI/AppKit│  │
│  └──────────┴──────────┴──────────┴──────────┴─────────────┘  │
└──────────────────────────────────────────────────────────────┘
```

### 2.1 壳的职责矩阵

| 职责 | Windows | Linux | fnOS | Android | macOS | iOS |
|---|---|---|---|---|---|---|
| 启动/停止 Core（web+helper） | ✅ Rust `sidecars.rs` | ✅ systemd/GTK 启动 | ✅ FPK `cmd/main` | ✅ 进程内/服务 | ✅ LaunchAgent/GRDB | ✅ 扩展 |
| 首启就绪探测 | ✅ 轮询 `/api/v1/health` | ✅ | ✅ socket 就绪 | ✅ | ✅ | ✅ |
| 窗口/WebView | Tauri WebView2 | WebKitGTK / Tauri | fnOS 窗口（iframe） | 系统 WebView | WKWebView | WKWebView |
| 系统托盘/菜单栏 | ✅ | ✅（StatusIcon） | fnOS 桌面图标 | 通知 | 菜单栏 | 无 |
| 深链 `clash://` | ✅ | ✅ | ✅ | ✅ Intent Filter | ✅ URL Scheme | ✅ URL Scheme |
| 开机自启 | 注册表 Run/计划任务 | systemd user unit | fnOS 自启 | BOOT_COMPLETED | LaunchAgent | 不支持 |
| 单实例 | ✅ | ✅ | fnOS | 单 Activity | ✅ | ✅ |
| 安装包自更新 | Tauri updater + NSIS | DEB 仓库/自更新 | fnOS 应用中心 | APK/商店 | Sparkle | App Store |
| 权限管理 | UAC manifest | root helper | fpk privilege | VpnService 授权 | SMJobBless/NE | NE 授权 |
| 平台系统对接 | 托盘/通知/代理/自启 | 托盘/通知/systemd | 图标/旁路由/飞牛应用 | VPN/前台服务/通知 | 菜单栏/代理/通知 | 隧道扩展 |

---

## 3. 共享 UI 层设计（UI 适配）

### 3.1 现状与问题

- `web/src/services/runtime.ts` 用 `APP_PREFIX` 猜平台，`RuntimeInfo.platform` 只有 `'fnos' | 'docker' | 'linux'`；之前 Windows 版被迫加 `?platform=windows` 与 `window.__CLASH_PLATFORM__` 注入。
- `deployment.go` 里 5 个能力是 `native := platform == "fnos"` 的硬编码。

### 3.2 新设计

```ts
// services/runtime.ts（Clash-App/ui/src）
export type RuntimeInfo = {
  platform: 'windows' | 'linux' | 'fnos' | 'docker' | 'android' | 'macos' | 'ios'
  displayName?: string
  version: string
  capabilities: {
    // Core 能力
    tun: boolean
    bypassRouter: boolean
    installedApps: boolean
    externalCore: boolean
    proxyAuth: boolean
    // 平台能力
    hostProxyEnvironment: boolean
    appIcons: boolean
    appUpdates: boolean
    nativeFolderAuthorization: boolean
    foreground: boolean
    autoStart: boolean
    deepLink: boolean
  }
}
```

- 所有功能显隐改为 `v-if="runtime.capabilities.tun"` 这种**能力判断**，而不是 `platform === 'windows'`。
- 平台常量只用于文案/图标等表现层（如 `displayName`），不再参与功能开关。
- 新增平台（macOS/iOS/Android）时：Core 端声明 capabilities → SPA 自动呈现；未声明的功能自动隐藏。

### 3.3 响应式与适配

| 断点 | 目标 | 处理 |
|---|---|---|
| ≥ 1024px | 桌面（Windows/Linux/macOS/fnOS） | 现有 1080×720 默认窗口，左侧导航 |
| 768–1023px | 平板/窄窗口 | 导航折叠、卡片两列 |
| < 768px | 手机（Android/iOS） | 底部 Tab/抽屉导航、单列、触摸优化、触达区 ≥ 44px、无 hover-only 交互、虚拟列表保留 |

- 现有 `proxies`/`rules` 虚拟列表（`RuleVirtualList.vue`）在移动端保留，避免长列表卡顿。
- 主题：`data-theme=dark|light` 沿用；新增平台主题优先级：fnOS（跟随宿主）→ 系统 `prefers-color-scheme` → 用户选择。

### 3.4 交互差异（按适配层注入）

| 场景 | 桌面 | 移动 |
|---|---|---|
| 复制 YAML/订阅 | Ctrl+C / 按钮复制 | 长按复制 + Toast |
| 文件导入（本地配置） | 文件对话框 | SAF 文件选择器 |
| 拖拽排序 | 拖拽手柄 | 长按拖动 + 上移/下移按钮 |
| 退出应用 | 托盘菜单 | 停止 VPN + 通知栏入口 |
| 键盘快捷键 | 保留现有 | 无 |

### 3.5 深链与外部唤起

- 统一协议 `clash://`：`clash://install?url=<订阅链接>`、`clash://open?profile=<id>`。
- Core 不解析深链；由 App 壳捕获后转给 SPA（`clash-deep-link` 事件，沿用 `Clash-Win` 的实现），SPA 解析后预填表单由用户确认（不自动导入，防误操作）。

### 3.6 国际化

沿用现有 `locales/zh-CN.json`、`en-US.json` 与 `check-i18n.mjs`；新增文案全部双语。平台专有文案放 `locales/platform/<os>.json` 覆盖，不污染公共词表。

---

## 4. 各平台壳设计

### 4.1 Windows（Tauri 2）— 已有，收编

保留 `Clash-Win/src-tauri` 的实现并将依赖改为 Clash-Core：

```
Clash-App/
├── platforms/windows/src-tauri/
│   ├── src/main.rs        单实例 + 插件注册 + 拉起 Core
│   ├── src/sidecars.rs    启动 clash-core web/helper，注入环境变量
│   ├── src/tray.rs        托盘（显示/隐藏/开关内核/自启/检查更新/退出）
│   ├── src/core_control.rs 托盘直连 Core 控制内核
│   ├── src/deep_link.rs   clash:// 捕获
│   ├── src/updater.rs     自更新骨架
│   └── windows-app-manifest.xml  requireAdministrator
```

- W5 A1 落地（`Clash-App/platforms/windows`）：单 sidecar `clash-core` 以两个角色启动，环境变量全部为 Core 实际读取的 `CORE_*`：
  ```
  # helper：clash-core serve --role=helper   （clash-core 默认 127.0.0.1:17891）
  # web   ：clash-core serve --role=web --listen 127.0.0.1:17890
  CORE_CONFIG_DIR=%APPDATA%\Clash\etc
  CORE_STATE_DIR=%APPDATA%\Clash\var
  CORE_APP_DIR=%APPDATA%\Clash            （bundled core / wintun.dll 根）
  CORE_PUBLIC_DIR=<bundle>/resources/public  （静态 UI）
  CORE_HELPER_TOKEN=<getrandom 32 字节 hex>   （helper 与 web 共用；托盘直连 helper 也带此 token）
  ```
  - 不再注入 `APP_PLATFORM` / `PUBLIC_DIR` / `LISTEN_ADDR` / `CLASH_HELPER_ALLOW_NON_ROOT`；`?platform=windows` 查询参数已随 W4 移除。
  - 数据根目录对齐 Core 默认 `%APPDATA%\Clash`（旧 `%APPDATA%\com.clashmanager.desktop` 由 G8 迁移处理）。
  - 外壳 manifest 仍为 `requireAdministrator`，helper 继承提升令牌；纯 `cargo build` 默认无安装包（W6 出 NSIS）。
- 窗口：`1080×720` 默认、最小 `800×600`（已定）；标题/显示名 `Clash`。
- 标识：identifier `Muzi2333.Clash`、二进制 `clash.exe`、协议 `clash://`（与 04 §2.3 一致）。
- 内核资产：`platforms/windows/resources/core/bundled-core.json` + `mihomo-windows-amd64-v2-*.zip`（构建脚本复制或按校验下载，不入库）+ `wintun.dll`（入库）。

### 4.2 Linux（新）

| 项 | 方案 |
|---|---|
| 壳技术 | **首选 GTK4 + WebKitGTK（Wails 或纯 GTK）**，避免引入 Electron 体积；次选 Tauri（Linux 版用 WebKitGTK，同样可行） |
| 进程 | systemd user unit 跑 `clash-core serve --role=web`；root helper 用 systemd system 或 polkit 授权启动 |
| 安装包 | DEB（沿用 `Clash-Manager/packaging/deb`）+ AppImage 可选 |
| 系统托盘 | StatusNotifierItem（libappindicator） |
| 系统代理 | env 文件（`/etc/environment` 等），由 Core 的 linux SPI 完成 |
| 旁路由 | 保留（nftables），与 fnOS 同类 |
| 自启 | `~/.config/autostart/*.desktop` 或 systemd user |

### 4.3 fnOS（FPK）— 已有，收编

抽取 `Clash-for-fnos/fpk` 为 `platforms/fnos/`：

```
platforms/fnos/
├── fpk/
│   ├── manifest           版本源
│   ├── cmd/main           生命周期：拉起 Core web/helper、就绪等待、PID 锁
│   ├── config/privilege   特权配置
│   ├── app/ui/            桌面图标与窗口入口
│   └── wizard/uninstall
└── scripts/               fetch-core.sh / build-fpk.sh / audit-fpk.py
```

- 生命周期脚本从「编译两个 Go 二进制」改为「打包 Clash-Core 二进制（按架构）」；其余逻辑（PID 锁、30s 就绪等待、清理、旁路由规则、图标同步）保留。
- 更新渠道：fnOS 应用中心本机接口（沿用现有 `app_update.go` 的实现，归属 Core 的 `UpdateAdapter` + fnOS SPI）。
- 架构包：x86_64 / arm64 内置 Core；`all` 通用包在线下载。

### 4.4 Android（新）— 关键平台

**目标**：手机端独立可用，TUN（VPN）为主、代理模式为辅，能导入订阅、切换节点、看延迟与日志。

| 组件 | 方案 |
|---|---|
| UI | Kotlin（Compose 或 XML）+ 系统 WebView 加载共享 SPA；或直接 Compose 重写（成本高，先 WebView 复用） |
| 进程 | **Core 以 Go 库嵌入**（gomobile AAR）：`ClashCore.Start(config)` / `Stop` / `Proxies` / `Delay`；不做子进程 |
| TUN | `VpnService.Builder` 创建 fd → 交给嵌入的 Mihomo `Tun`（`fd` + `mtu` + `dns`）；`protect(socket)` 防止代理回环 |
| 代理模式（仅代理） | 可选：应用内 HTTP/SOCKS 代理 + 部分应用内引导（不依赖 VPN，耗电低）；默认推荐 VPN 模式 |
| 前台服务 | `ForegroundService`（`specialUse` 或 `dataSync`），常驻通知显示「已连接 / 节点名 / 流量」 |
| 通知 | 连接状态、异常、节点切换 |
| 自启 | 仅「仅代理模式」支持 `BOOT_COMPLETED`；VPN 模式不自动连（Android 限制） |
| 数据 | `filesDir/etc`、`filesDir/var`；订阅保存到私有目录；导入走 SAF |
| 仓库 | `platforms/android/`：Kotlin module + `libs/clash-core.aar` + `webview assets` |

**与 Core 的接口形态**（Android 特殊）：
- 方案 A（推荐）：`gomobile bind` 暴露 `Core` 结构，提供 `ServeHTTP(port)`（可选）与直接方法调用；Kotlin 通过生成的类调用。
- 方案 B（备选）：Core 作为本地服务跑在 `127.0.0.1:随机端口`，Kotlin 通过 HTTP 访问（WebView 直接加载该端口页面）。此方案实现最接近桌面端，但需处理进程存活。
- **建议**：先用方案 B 跑通（与桌面 UI 零差异），再评估 A 的性能/内存收益。

**权限**：`INTERNET`、`FOREGROUND_SERVICE`、`FOREGROUND_SERVICE_SPECIAL_USE`、`POST_NOTIFICATIONS`（13+）、`QUERY_ALL_PACKAGES`（可选，用于按应用分流）；VPN 需用户授权 `VpnService.prepare()`。

### 4.5 macOS（未来）

- 壳：Swift（AppKit/SwiftUI）或 Tauri 2（macOS 版）；推荐 Swift 原生以更好接入 NetworkExtension。
- 权限：TUN 需 `NEPacketTunnelProvider`（需开发者证书 + 系统扩展授权）或提权 helper + `utun`；系统代理 `networksetup`。
- 分发：DMG + 公证 + Sparkle 更新；或 Mac App Store（受限，TUN 需 NE 权限）。
- Core：新增 `platform/darwin`（Process 复用 Unix、Tun 新增 utun 探测、Proxy 新增 networksetup）。

### 4.6 iOS（未来）

- 壳：SwiftUI；网络只能走 `NEPacketTunnelProvider` 扩展，Mihomo 以库嵌入扩展。
- Core：退化为库模式（`gomobile` / XCFramework），不启 HTTP 服务；UI 通过进程内调用或 App Group 共享状态。
- 限制：扩展内存上限严格（需裁剪日志、GEO、规则集）；无系统代理、无后台常驻（仅 VPN 扩展存活）；分发仅 App Store。
- 排期：最后做，先做 macOS 验证 NE/utun 路径。

---

## 5. 应用侧平台对接清单（与 Core SPI 的边界）

> 原则：**凡涉及「系统全局状态」的，归 Core 的 SPI + helper；凡涉及「应用窗口/外壳行为」的，归 App 壳。**

| 能力 | 归属 | 说明 |
|---|---|---|
| 内核进程启停/守护 | Core helper | App 只在启动时拉起 helper，之后由 Core 自行管理内核 |
| 系统代理写入 | Core helper（SPI） | App 只显示开关与状态 |
| TUN 设备创建 | Core helper（SPI） | App 提供权限申请（UAC / VPN 授权） |
| 开机自启 | App 壳 | 注册表/systemd/LaunchAgent/BOOT_COMPLETED |
| 托盘/通知/菜单 | App 壳 | Core 通过 SSE 推送状态，壳渲染 |
| 单实例/深链 | App 壳 | 捕获后转给 SPA 或 Core |
| 应用更新 | App 壳 + Core 的 `UpdateAdapter` | fnOS：Core 调用应用中心接口；Windows：Tauri updater；Android：APK/商店 |
| 窗口尺寸/主题/DPI | App 壳 | 1080×720 默认、最小 800×600 |
| 已安装应用枚举（按应用分流） | Core helper（SPI） | fnOS/Android/Windows 可选实现 |

---

## 6. 目录结构（建议）

```
Clash-App/
├── ui/                       共享前端（唯一 UI 源，自 Clash-Manager/web 演化）
│   ├── src/pages/  components/  services/  composables/  locales/
│   └── vite.config.ts        支持 VITE_APP_BASE 变量（禁用 Git Bash 自动改写：MSYS_NO_PATHCONV=1）
├── platforms/                各平台壳（技术栈不同才各占一个目录）
│   ├── windows/              Tauri 2（Rust）+ WebView2 + NSIS/MSI
│   ├── linux/                GTK4 + WebKitGTK 或 Tauri + DEB/AppImage
│   ├── fnos/                 FPK 工程（manifest/cmd/privilege/图标）
│   ├── android/              Gradle：Kotlin + WebView + VpnService（渠道用 productFlavors）
│   ├── macos/                Swift + WKWebView + NE + 公证/Sparkle
│   └── ios/                  SwiftUI + NE 扩展（未来）
├── shared/                   壳公共契约：环境变量名、端口策略、就绪探测、深链协议、capability 定义
├── build/                    统一构建脚本 + core.lock（锁定 Core 版本与 sha256）
├── resources/                图标、许可证、wintun.dll 等平台资源
├── docs/                     各端说明与验证记录
└── .github/workflows/        CI（按路径过滤）+ 发布矩阵（见 04 号文档）
```

> 说明：`shells/<os>` 统一改名 `platforms/<os>`；`scripts/` 合并进 `build/`。
> 渠道变体（华为/小米/Play 商店、NSIS/MSI、直装/App Store）**不新建目录**，用 Gradle `productFlavors` 或同一壳的构建目标表达。

---

## 7. 构建与发布

> 决策：**全部在 GitHub Actions 完成，本地零工具链**（硬盘空间约束，详见 `04-命名与构建发布规范.md` 第 3–4 节）。本地只保留 `git` + 编辑器；需要的安装包一律从 Release 下载。

### 7.1 流水线（CI 侧）

```
.github/workflows/
├── ci.yml            push/PR：ui 的 npm run check（typecheck + vitest + i18n + stylelint + 硬编码色门禁）
│                     + （按路径触发）视觉回归 chromium+webkit
└── release.yml       tag v* 或手动 workflow_dispatch：
                     ① 按 core.lock 拉取 Clash-Core 产物并校验 sha256
                     ② 各平台矩阵构建（fail-fast: false，互不阻塞）
                     ③ 产物命名带平台/架构后缀 + SHA256SUMS.txt → GitHub Release
```

各平台构建入口（在 CI 中调用，本地一般不用）：

```
build/
├── build-ui.sh            构建共享 SPA（VITE_APP_BASE=/，强制 MSYS_NO_PATHCONV=1）
├── build-windows.sh       SPA + Tauri → NSIS (+ debug exe)
├── build-linux.sh         SPA + DEB/AppImage
├── build-fnos.sh          SPA + FPK（沿用 audit-fpk.py）
├── build-android.sh       SPA + Gradle → APK/AAB
├── build-macos.sh         SPA + 公证 DMG（未来）
└── release.sh             汇总产物 + SHA256SUMS + 版本清单
```

### 7.2 版本与锁

- App 仓库维护 `core.lock`（锁定 Clash-Core 的版本 + commit SHA），对应现有 `upstream.lock` 模式；CI 按锁定的版本下载 Core 产物（不再本地编译 Core）。
- 版本注入：SPA `VITE_APP_VERSION`、壳版本、Core `VERSION` 三处由脚本同步。
- 产物：每端一个安装包 + 对应 SHA-256；`release.sh` 生成 `SHA256SUMS.txt`。
- 产物命名与包名规范、渠道后缀（`Clash Dev`）见 `04-命名与构建发布规范.md` 第 2 节。

### 7.3 分支与发布节奏

| 通道 | 内容 |
|---|---|
| `main` | 开发分支，CI 跑 UI/Core/壳单测 |
| `release/x.y` | 发布分支，只进修复 |
| 制品 | GitHub Releases：每端附件 + 校验和；Android 可选自建 APK 仓库 |
| 签名 | 私钥只存 GitHub Secrets（清单见 04 号文档 §3.4），公开仓库严禁提交证书 |

### 7.4 三个不可避免的例外

1. **签名**需 Secrets 注入，不可在公开仓库落盘。
2. **真机验证**（TUN 接管、VpnService、NSIS 安装）只能本地/真机做，CI 只保证「编得出来、装得上」。
3. **iOS/Xcode** 计费高且需开发者账号 → 仅 `workflow_dispatch` 手动触发，不进每次 tag。

---

## 8. 测试与验收

| 层级 | 端 | 方式 |
|---|---|---|
| UI 单测 | 共享 | vitest（现有 47 文件 294 项基线）+ typecheck + i18n check |
| UI 契约测试 | 共享 | 对 Core `/api/v1/*` 的 mock 契约（沿用现有 `api-contracts.test.ts`） |
| Core 集成 | 各端 | Core 的 `doctor` + 真实内核（隔离配置目录） |
| 壳冒烟 | Windows | 启动 → 就绪 → 关窗留托盘 → 重开 → 内核仍在 |
| 壳冒烟 | fnOS | 安装 FPK → 应用中心启停 → 图标入口 → 应用内更新 |
| 壳冒烟 | Linux | systemd 启停 / 自启 |
| 壳冒烟 | Android | 安装 → 授权 VPN → 连上 → 锁屏保活 → 断开 |
| 能力驱动验证 | 所有 | 每端 capabilities 与预期矩阵一致（见 Core 文档 5.3） |

---

## 9. 迭代计划（路线图）

> **平台顺序已由用户定稿**：Windows(P1) → Android(P2) → FnOS(P3) → Linux(P4)，macOS/iOS 暂缓。下表阶段编号仅保留作能力模块索引；实际执行顺序、门控条件、WBS 与测验清单以 `05-实施计划与里程碑.md` 为准（P1 为 W1–W7，后续平台细节在各阶段启动前另写 `06-<平台>-实施计划.md`）。

| 阶段 | 对应平台 | 目标 | 主要工作 | 验收 |
|---|---|---|---|---|
| **A0 抽壳** | P1 Windows（W4） | 共享 SPA + 能力驱动 | 把 `Clash-Manager-src/web`（含 Clash-Win 增量）迁入 `Clash-App/ui`；`runtime.ts` 改为 capability 驱动；替换平台硬编码 | UI 单测/契约通过；Windows 功能不回退 |
| **A1 Windows 收编** | P1 Windows（W5） | 现有 Windows 版切到 Core | 用 Clash-Core 替换旧 sidecar；更新启动脚本与 NSIS；核对功能对等 | 与 `Clash-Win` 现有行为一致（免登录、自动启内核、TUN、托盘、深链） |
| **A4 Android MVP** | P2 Android | 手机可用 | WebView 壳 + Core 嵌入/本地端口 + VpnService + 前台服务 + SAF 导入 | 连 VPN、切节点、看延迟、保活 |
| **A2 fnOS 收编** | P3 FnOS | FPK 改用 Core | 改 `fpk/cmd/main` 拉 Core；保留生命周期与图标；`build-fnos.sh` | 安装/启停/升级/旁路由/应用更新可用 |
| **A3 Linux 新壳** | P4 Linux | 新增 Linux 桌面 | GTK+WebKit 壳 + DEB + systemd + 托盘 + 自启 | 安装、启动、代理、TUN、旁路由可用 |
| **A5 发布体系** | 随每平台落地 | 自动发布 | CI 矩阵构建、签名、校验、更新通道（P1 的 W6 先落 Windows） | 一键发布各端制品 |
| **A6 macOS** | 暂缓 | 未来 | NE/utun + networksetup + DMG/公证 | 系统代理与 TUN 可用 |
| **A7 iOS** | 暂缓 | 未来 | NE 扩展 + 库模式 + App Store | 仅 VPN 模式可用（功能对齐限制说明） |

### 执行顺序（用户决策，2026-12-28）

1. **P1 Windows**：W1 Core 骨架 → W2 业务搬迁 → W3 SPI 化 → W4 UI 迁入 → W5 壳收编 → W6 发布 → W7 用户测验；通过后才开 P2。
2. **P2 Android**：先做 S-A1 PoC（gomobile AAR vs 本地端口），再做 Core C4 + A4。
3. **P3 FnOS**：复用 `Clash-for-fnos` FPK 流程，成本最低。
4. **P4 Linux**：先做 S-L1 壳选型 spike（GTK+WebKit vs Tauri），再做 A3。
5. **macOS / iOS**：本期不排期。

---

## 10. 风险与待验证

| 风险 | 影响 | 缓解 |
|---|---|---|
| Android WebView 内复用桌面 SPA 的体验（小屏/触摸） | 体验不佳 | 先做响应式与触摸优化；评估是否需要 Compose 原生重写关键页 |
| Android Core 嵌入（gomobile）体积与稳定性 | 包体大/崩溃 | 先跑通方案 B（本地端口）；AAR 作为优化项 |
| Android 后台保活（厂商 ROM） | 断连 | 前台服务 + 电池优化白名单引导 + 失败重连；必要时提供「仅代理模式」 |
| iOS 扩展内存/NE 权限 | 可能不可行或功能受限 | 尽早做 PoC；若受限则 iOS 只做「远程管理入口」或暂时不支持 |
| TUN 各端真机差异（路由冲突/权限） | 用户侧开关失败 | Core 的 `doctor` + 诊断端点（现有 `tun_diagnostics` 经验）；灰度验证 |
| GPL-3.0 与分发 | 闭源/签名受限 | 立项确定授权模式；与 Core 保持同许可 |
| 多平台维护成本 | 壳分散 | 让壳尽量只做「拉起 + 系统钩子」，通用能力全部下沉到 Core 的 SPI |

---

## 11. 验收标准（App v1）

- [ ] 共享 SPA 在所有端零平台 `if` 判断，功能显隐由 capabilities 驱动。
- [ ] Windows / Linux / fnOS 三端用同一 Core 版本与同一 SPA 产物完成主要流程。
- [ ] Android MVP 可安装、授权 VPN、连接并保持前台存活 ≥ 30 分钟（厂商 ROM 至少 AOSP/主流之一）。
- [ ] 每个端一个构建脚本 + 一个产物 + SHA-256；CI 可重复构建。
- [ ] 深链 `clash://` 在桌面端与 Android 均可用。
