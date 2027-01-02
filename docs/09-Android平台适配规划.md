# 09 — Android 平台适配规划（可执行版）

> 状态：**执行中（2027-01-01）**。S-A1 核心链路（VpnService fd → 进程内 Mihomo/helper → 订阅/代理/断开恢复）已于模拟器与真机验证；SAF 导入已于 vivo 真机复验（选文件/取消/超 12 MiB 拒绝/导入成功）；移动端 UI、Android 更新下载/签名安装与 Release CI 未完成。
> 基线版本：Clash-App `v0.1.9` / Clash-Core `v0.1.9`（同号发布基线；工作树含未发布 Android 改动，Debug APK 不代表 Release）
> 适用范围：共享 Vue 3 SPA（`Clash-App/ui`）+ Core Go 能力平台（`Clash-Core`）+ Android 壳（`Clash-App/platforms/android`）
> 上位文档：`00-总览与路线图.md`（路线/能力矩阵）、`02-Clash-App-设计文档.md`（分层/壳设计）、`03-UI统一样式保障方案.md`（样式门禁）、`05-实施计划与里程碑.md`（门控/WBS/测验清单）
> 同步约定：本文档在 `Clash-Next/`、`Clash-App/docs/`、`Clash-Core/docs/` 三处保持一致，改一份必须同步三份。

---

## 1. 目标、边界与前置门控

### 1.1 目标

1. 把 Windows 端已验证的全部新增功能按 Android 能力模型平移到手机端：托管默认订阅、黑白名单标签输入、编辑节点「最终生效」、订阅官网与外链、更新设置 Release Catalog、统一更新弹窗、平台设置、可靠退出/网络清理、更新检查缓存与进度展示。
2. 完成共享 SPA 全部 9 个页面与公共组件在 `< 768px` 手机视口下的移动端适配（触摸、安全区、导航、弹窗、表单、长列表）。
3. 输出 S-A1 → A-C1（Core）→ A-U1/A-U2（UI 与功能整合）→ A-S1（壳）→ A-R1（发布与用户实测）的可直接执行 WBS、能力矩阵、兼容矩阵与验证清单。

### 1.2 不做（P2 范围内）

- 不重写 Compose 原生全套界面；先 WebView 复用共享 SPA，仅当实测不可接受时再对「代理节点/连接」等高频页做局部 Compose 化。
- 不实现 macOS/iOS、旁路由（nftables/Redir/TProxy）、桌面托盘/自启、Windows 注册表与 NSIS 逻辑。
- 不做 Android 系统级分应用的 VPN 规则精细化分流（首版按 `QUERY_ALL_PACKAGES` 可选能力预留，默认关闭）。

### 1.3 版本同步规则（与 Core/App 发布一致）

- `Clash-Core/VERSION`、`Clash-App/VERSION`、Core `internal/version.DefaultVersion`、App `build/core.lock:CORE_VERSION` 必须保持同一 SemVer；Android 壳版本跟随 `Clash-App/VERSION`，不得单独发号。
- 发版顺序：Core `vX.Y.Z` → `build/bump-core.sh vX.Y.Z` → App `vX.Y.Z`；双仓 CI 门禁 `build/check-version-sync.sh` 与 Core `release.yml` 校验同号，详见 `04-命名与构建发布规范.md` §3.4。
- S-A1 PoC 与本地开发构建可使用 `-dev` 后缀，但进入任何 GitHub Release 前必须与 Core 同号。

### 1.4 前置门控与 P2 启动顺序

沿用 `05-实施计划与里程碑.md` §2 / §9：

```
P1 Windows 已关门（v0.1.9 同号基线，无 P0/P1）
  → S-A1 PoC（3 天，AAR 嵌入 + VpnService fd 注入）
      —— 核心链路已通过；A/B 指标与撤销/卸载清理矩阵待补
  → A-C1 Core Android 适配（platform/android + capabilities + 生命周期/清理）
      —— 主体已落地；Release Catalog 已支持 APK 归类（`.aab` 未归类），清理/API 回归待补
  → A-U1 移动端 UI 适配（本文档 §3）
      —— 进行中：部分页面/样式已改，9 页与底部导航/安全区未全量验收
  → A-U2 新增功能整合（本文档 §2）
      —— 部分完成：外链/SAF/热重载等已接；更新流程与平台设置待补
  → A-S1 壳（Kotlin + WebView + ForegroundService + VpnService + SAF + APK 安装）
      —— 壳可运行；SAF 已真机复验，APK 更新/签名/Release CI 未完成
  → 用户实测（本文档 §5.3）→ P2 关门
```

---

## 2. 最近新增功能 → Android 整合映射

下表逐一映射 `v0.1.2`–`v0.1.8` 新增能力到 Android 平台，明确「沿用 / 改造 / 替代 / 禁用」与对应文件。该表是整合目标，不代表已经验收；实际完成度见 §6.1。

| # | 新增功能（当前实现） | Android 决策 | 需要调整的代码/接口 | 验收要点 |
|---|---|---|---|---|
| 1 | **托管默认订阅**：`clash-default-subscription`、列表置顶+高对比「默认」徽标、更多菜单「停用/启用」、停用后 `deactivateProfileLocked` 切空白配置 + `reconcileDisabledDefaultProfile` 启动对账、GitHub 清单 `website` 与旧缓存回填（`default_subscription.go` / `profiles.go` / `ProfilesPage.vue`） | **完全沿用** | Core `platform/android` 必须复用 `internal/api/legacy` 的默认订阅同步与停用清理，不得绕开 `config.yaml` compos e 流程；停用默认订阅时若 VPN 已连接，需确保运行配置切为 `MATCH,DIRECT` 且不残留默认代理组 | 手机端停用默认订阅后「代理节点」页不再出现默认节点/代理组，流量直连；重启 App 仍保持；启用后点击「应用」恢复 |
| 2 | **黑白名单标签输入**：`ProxyKeywordInput.vue`（Enter/英文逗号/粘贴多词/Backspace 删标签）、关键词签名 `applied-keywords.json` 自动重应用 | **沿用 + 触摸适配** | 移动端软键盘 Enter 键可能为「搜索/完成」，需 `@keydown` 兼容 `Enter` 与 `NumpadEnter`；chip 删除按钮 ≥ 44px；避免输入法组合态（`isComposing`）误提交 | 中文输入法输入拼音时回车不误生成标签；确认后生成 chip；黑名单节点从实际代理节点列表消失 |
| 3 | **编辑节点「最终生效」筛选**：`effectiveSequenceRows`（前置全部 + 未被排除且通过黑白名单的原始 + 后置全部），来源筛选末尾分隔线 +「最终生效」、预览文案区分口径 | **完全沿用 + 横向滚动** | `ProfileSequenceEditor.vue` 筛选按钮组在窄屏改为可横向滚动 + 选中项自动滚入可视区；说明文案在小屏换行不裁切 | 手机端可触达「最终生效」并与「编辑节点」预览口径一致 |
| 4 | **订阅官网字段**：`profile.website`（http/https 校验、自动按订阅 URL 识别域名、醒目「请确认官网地址」、列表「订阅充值官网 ↗」外链、placeholder「可选，例如：https://example.com」） | **沿用 + 外链通道替换** | `external-links.ts` 增加 Android 分支：通过 WebView JS Bridge `ClashAndroid.openExternalUrl(url)` 调用 `Intent.ACTION_VIEW`；`SettingsPage`/`ProfilesPage`/`ChangelogModal`/`DashboardPage`/`useAppUpdateFlow` 的外链全部走统一入口 | 点击「订阅充值官网」拉起系统浏览器；非法协议不弹出；留空不显示入口 |
| 5 | **更新设置页 Release Catalog**：仅列 Clash-App 各平台产物、当前客户端置顶、更新日志弹窗、GitHub 图标、列表小刷新+全局刷新、`GET /api/app/releases` 6h TTL/ETag/304/本地缓存种子、更新提示开关 | **沿用 + 平台过滤与渠道泛化** | ① 将 `SettingsPage.vue` 的 `nativeAppUpdater = platform === 'windows'` 泛化为 `appUpdateChannel: 'tauri' \| 'apk' \| 'app-center' \| 'core'`；② Android 入口指向 APK/AAB 产物（或自建更新清单），隐藏 Tauri 专有逻辑；③ `release_catalog.go` 增加 `android` 资产归类（`.apk` / `.aab`，忽略 `.sig`/`.sha256`/`SHA256SUMS`）；④ 首屏预置当前 Android 版本数据，缓存策略不变 | 无网时更新设置不空白；显示当前版本与最新 Android 包；「更新提示」开关控制启动检查 |
| 6 | **统一更新弹窗与进度**：`UpdateModal.vue` + `useAppUpdateFlow.ts` + `useWindowsUpdate.ts`；启动检查发现新版弹窗、确认后显示进度条/阶段/百分比/下载大小、设置页「立即更新」共用弹窗；Rust 累计分片字节修正（`AtomicU64`） | **沿用弹窗，替换下载器** | Android 不得调用 Tauri 命令；新增 `useApkUpdate.ts`（或合并进 `useAppUpdateFlow`）对接 Kotlin 下载管理器 / `DownloadManager` + 进度事件；`REQUEST_INSTALL_PACKAGES` + `FileProvider` 安装 APK，校验 SHA256/签名；下载/安装阶段复用 `UpdateModal` 的 `stageLabel`/`percent`/`detail` | 启动弹窗与设置页「立即更新」是同一弹窗；进度从 0→100% 连续递增，显示已下载/总大小；安装成功重启后版本号更新 |
| 7 | **平台设置与自启同步**：Windows「随 Windows 启动」开关与托盘「开机自启」注册表双向同步；按能力隐藏 fnOS-only 资源 | **替换为 Android 平台设置** | 隐藏 Windows 自启/系统代理/桌面图标项；新增：VPN 模式（TUN via VpnService）/仅代理模式、前台服务与通知权限状态、电池优化白名单引导、后台保活策略、深链授权、SAF 导入、清除数据说明；所有项由 capabilities 控制 | 平台设置只出现 Android 可用项；权限被拒绝时给出可跳转系统设置的引导，不静默失败 |
| 8 | **安装/卸载冲突 C→B→A 与关机快速清理**：NSIS 管理员模板 + `--clash-installer-stop=graceful\|force`、关机 `WM_QUERYENDSESSION` 同步关系统代理与 TUN | **概念沿用，实现全替换** | Android 对应生命周期清理：通知栏「停止」、App 内退出、`ForegroundService.onDestroy()`、`onTaskRemoved()`、VPN `onRevoke()` 必须按序「停 Core HTTP 服务 → 关闭 VpnService fd/路由 → 停前台服务 → 释放通知」，确保卸载/停用后立即恢复系统网络；不移植 NSIS 子命令 | 撤销 VPN 授权、强制停止、卸载后手机网络立即恢复；无残留通知与前台服务 |
| 9 | **更新检查缓存/预取/等待反馈**：60s 检查缓存、in-flight 去重、15s 超时提示、等待秒数 | **完全沿用** | 与 `useWindowsUpdate.ts` 等价的 `useApkUpdate.ts` 实现相同缓存/去重/超时策略；Release Catalog 刷新与检查更新互不阻塞 | 快速重复点击检查更新不重复请求；弱网 3s 后出现等待秒数，15s 给出明确提示 |
| 10 | **系统浏览器外链支持**：`open_external_url`（http/https 白名单） | **JS Bridge 替代** | Android WebView 注入 `ClashAndroid.openExternalUrl` + `shouldOverrideUrlLoading` 兜底拦截 `http(s)` 外链 | 所有外链（官网、GitHub、更新日志）均打开系统浏览器，不产生 WebView 内空白页 |
| 11 | **i18n 与样式门禁**：2383 条双语、i18n 覆盖检查、 stylesheet/colors 检查 | **沿用** | 新增 Android 平台文案进 `locales/zh-CN.json` + `en-US.json`（按 `check-i18n.mjs` 双语对齐）；平台专有文案可放 `locales/platform/android.json`；不得引入硬编码颜色 | `npm run check` 全绿 |

---

## 3. 所有 UI 界面移动端适配规划

### 3.1 全局布局与导航基线

| 项 | 现状 | 移动端目标 |
|---|---|---|
| 断点 | 已统一为 `< 768px` 手机（25 处 `680px` 媒体查询全部替换；768–1023px 平板、≥ 1024px 桌面不变），`< 768px` 隐藏侧栏 | 底部菜单栏 6 个入口：仪表盘、代理节点、订阅配置、连接、设置 + **「更多」按钮**（弹出底部抽屉，含配置文件/规则/日志/旁路由检查）；顶栏不再放「更多」，仅保留紧凑刷新图标。已真机验收 |
| 安全区 | `viewport-fit=cover` + `--safe-top/--safe-bottom/--safe-left/--safe-right`，底部菜单栏、Toast、更多抽屉、弹窗避让手势条与挖孔 | 已真机验收（vivo V2245A 底部手势条无遮挡）；软键盘弹出时底栏避让待单独验收 |
| 触摸目标 | 主要交互控件 `min-height: 44px`、输入 `font-size: 16px`；设置页固定 28px 按钮已覆盖；帮助类小图标以 `::after` 扩展到 ≥ 44px 触达区 | 360×640 / 390×844 两档审计无输入缩放、无主按钮 < 44px；高风险按钮二次确认待逐项核对 |
| 输入与键盘 | 桌面键盘快捷键、hover tooltip | 表单输入聚焦时页面可滚动到可视区；`HelpPopover`/tooltip 改为点击弹出；软键盘弹出时固定底栏不遮挡输入框 |
| 弹窗 | `BaseModal` 居中卡片 | `< 768px` 改为底部抽屉（最大高度 `90dvh`、可滚动、`overscroll-behavior: contain`）；`UpdateModal` 进度条与按钮在窄屏纵向排列 |
| 长列表 | 虚拟列表 `RuleVirtualList.vue` + 自定义滚动条 | 保留虚拟列表，启用 `-webkit-overflow-scrolling: touch`，移动端隐藏桌面滚动条，禁止影响纵向页面滚动的嵌套横向捕获 |

### 3.2 逐页面适配清单（9 页）

| 页面 | 当前内容 | 移动端主要问题 | 适配方案 | 验收点 |
|---|---|---|---|---|
| **仪表盘 `DashboardPage.vue`** | 连接状态、流量图 `TrafficChart.vue`、快捷开关、内核/版本信息、Core 下载入口 | 指标网格拥挤；图表高度固定；快捷开关过小；`target="_blank"` 外链 | 顶部固定「连接/断开」大按钮 + 当前节点名；指标卡 2 列（`≤ 380px` 1 列）；流量图高度 `clamp(160px, 26dvh, 240px)`；快捷开关改为 44px 卡片；外链走 `openExternalUrl` | 360×640 首屏无横向滚动；一键连接/断开可达；图表不裁切 |
| **代理节点 `ProxiesPage.vue`** | 代理组卡片、节点列表、延迟测试、排序 `ProxySortSelect.vue`、筛选搜索、模式切换、选中弹窗 `GroupMembersModal.vue` | 卡片头部操作换行拥挤；多列节点网格；批量测延迟按钮密集；长按/点击易误触 | 节点列表单列 + 吸顶搜索/筛选栏；延迟徽标固定右对齐；「测延迟/全测」收纳进顶部操作菜单；`GroupMembersModal` 改底部抽屉；排序与筛选保留；连接状态用色块+文字双重标识（不依赖颜色） | 一键切换节点；1000 节点滚动流畅；误触率可控；延迟结果可见 |
| **订阅配置 `ProfilesPage.vue`** | 添加订阅、从文件/YAML 导入、置顶默认配置+「默认」徽标、停用/启用、更新/重新应用、官网外链、黑白名单、最近下载、高级选项 | 卡片信息多、进度条与按钮重叠；「更多」菜单在窄屏可能被裁；官网入口与状态文字挤压 | 每条配置改卡片式：首行「默认徽标 + 名称 + 当前使用 + 更多」，次行流量/到期，第三行最近下载与「订阅充值官网 ↗」；操作按钮纵向/两行均分；「更多」菜单固定定位避免裁切；添加订阅表单分步或折叠；黑白名单用 `ProxyKeywordInput` 全宽 chip | 默认徽标对比度清晰；停用默认订阅后节点页清空；官网可点击；黑白名单可回车添加 |
| **配置文件 `ConfigPage.vue`** | 本机 Mihomo 配置扫描、授权目录、YAML 上传、`YamlEditor.vue`/`ConfigEditor.vue`、配置来源 | 桌面目录授权模型不适用；路径文本过长；代码编辑器窄 | Android 用 **SAF（`ACTION_OPEN_DOCUMENT` / `OPEN_DOCUMENT_TREE`）** 替代本地文件夹授权；隐藏桌面路径输入与本机进程扫描；`YamlEditor` 横向滚动 + 字号自适应 + 关闭自动缩放；上传按钮全宽 | 可从「文件/下载」选择 YAML 导入；导入后可在配置列表看到；编辑器可用双指缩放/横向滚动 |
| **规则 `RulesPage.vue`** | 规则搜索、规则类型筛选、虚拟列表 `RuleVirtualList.vue`、规则序号编辑 | 规则行文本长、筛选栏多列溢出 | 筛选栏横向滚动 + 吸顶；规则行「类型标签 + 目标 + 策略」三段 flex，超长省略可点击展开；保留虚拟列表；序号编辑弹窗改底部抽屉 | 长规则名不撑破视口；筛选可用；滚动不掉帧 |
| **连接 `ConnectionsPage.vue`** | 连接筛选（域名/IP/端口/协议/进程/规则/代理链）、表格、关闭单个/全部连接 | 宽表格在手机上不可读；关闭全部误触风险高 | `< 768px` 表格改卡片列表（首行域名+关闭按钮，次行协议/规则/流量/代理链）；筛选收进可展开面板；「关闭全部」需二次确认并提示范围；进程列在 Android 无意义时隐藏（依 capabilities） | 卡片可见关键信息；筛选组合可用；关闭单条连接实时生效 |
| **日志 `LogsPage.vue`** | 日志级别、搜索、显示上限设置、虚拟滚动 | 工具条拥挤；日志行横向长文本 | 工具条两行布局，搜索框全宽；日志行 `overflow-wrap: anywhere` + 可点击展开详情；保留虚拟列表；显示上限设置进二级页 | 搜索与级别切换可用；长日志不横向撑破；滚动流畅 |
| **旁路由检查 `BypassPage.vue`** | 旁路由模式检查、防火墙规则、设备详情 | Android 无旁路由/nftables 场景 | `capabilities.bypassRouter = false` → 从导航与「更多」中完全隐藏；若后续启用「按应用分流」，另起 Android 应用分流页，不复用本页 | 手机端无旁路由入口；无相关 API 请求 |
| **设置 `SettingsPage.vue`** | 内核管理、网络与端口、DNS 与解析、虚拟网卡(TUN)设置、环境变量设置、平台设置、更新设置；设置搜索；全局刷新与语言 | 9 个顶部 Tab 在手机横向溢出；表单项密集；Windows 专属项（系统代理 env、随 Windows 启动、图标）不适用 | 手机端顶部 Tab 改为**分组卡片入口**（网络/DNS/TUN/平台/更新/其他），点击进入二级页并可返回；设置搜索保留且支持搜索分组；`capabilities` 隐藏 `hostProxyEnvironment=false`、`appIcons=false`、`autoStart=false` 的选项；更新设置复用 Release Catalog + Android APK 通道 + `UpdateModal`；平台设置按 §2 #7 新增 Android 项 | 所有设置项在手机可达；无 Windows/fnOS 选项残留；更新设置可展示 Release 与缓存；开关状态真实同步 |

### 3.3 关键公共组件适配清单

| 组件 | 调整 |
|---|---|
| `BaseModal.vue` | `< 768px` 底部抽屉、`dvh` 高度、拖拽手柄或明确关闭按钮、背景滚动锁定 |
| `UpdateModal.vue` | 窄屏版本号换行、更新日志 `max-height: 32dvh`、进度块与操作按钮纵向排列，`stageLabel`/百分比/已下载总大小不裁切 |
| `AppSelect.vue` / `PolicySelect.vue` / `RuleTypeSelect.vue` / `ProxySortSelect.vue` | 移动端原生 `<select>` 或底部操作表，避免下拉被裁切；选中项 ≥ 44px |
| `ProxyKeywordInput.vue` | chip 可换行、删除按钮 ≥ 44px、兼容中文输入法组合态、Enter/逗号提交 |
| `ToastHost.vue` | 底部安全区上方、最大宽度 `calc(100vw - 32px)`、批量错误可折叠 |
| `HelpPopover.vue` | hover → 点击切换，点击外部关闭，不依赖悬停 |
| `TrafficChart.vue` | 容器高度响应式、触摸提示（tooltip 改为点击/长按显示） |
| `RuleVirtualList.vue` | 移动端保留虚拟列表，item 高度稳定，避免图片/字体加载导致跳动 |
| `ChangelogModal.vue` | 底部抽屉 + 外链走 `openExternalUrl` |
| `LoginGate.vue` / `AsyncState.vue` / `ConfigErrorNotice.vue` | 全宽卡片、错误文案可换行、重试按钮 ≥ 44px |
| `PreflightBanner.vue` / `PortConflictHelp.vue` | Android 如无启动预检/端口冲突能力则隐藏（`capabilities` 驱动），相关文案不出现 |

---

## 4. Android Capabilities 与 Core 接口约定

### 4.1 建议 capabilities（由 `platform/android` SPI 输出，`/api/v1/runtime` 返回）

| 字段 | 值 | 说明 |
|---|---|---|
| `tun` | `true` | 通过 `VpnService.Builder` 建立 fd 并注入 Mihomo Tun |
| `bypassRouter` | `false` | 无旁路由/nftables 场景，隐藏 BypassPage |
| `installedApps` | `true`（能力声明与 01 §5.3 一致；运行时按权限降级） | `QUERY_ALL_PACKAGES` 受 Play 政策限制，无权限时页面提示并隐藏应用列表，不视为故障 |
| `externalCore` | `false` | Core 嵌入 APK，不允许替换外部内核二进制 |
| `proxyAuth` | `true` | 代理认证为纯配置能力，沿用 |
| `hostProxyEnvironment` | `false` | 不写系统 HTTP 代理注册表/env；VPN 模式为主 |
| `appIcons` | `true` | Android 自适应图标；与 01 §5.3 / `internal/platform/spi.go` 能力矩阵一致 |
| `appUpdates` | `true` | APK/AAB 应用内更新通道（与 Windows Tauri、fnOS 应用中心并列） |
| `nativeFolderAuthorization` | `false` | 以 SAF 文件选择器替代桌面目录授权 |
| `foreground` | `true` | ForegroundService 常驻通知，显示连接状态/节点/流量 |
| `autoStart` | `true`（仅代理模式） | 与 01 §5.3 一致；VPN 模式受 Android 限制不可静默自连，UI 明确标注限制；`BOOT_COMPLETED` 仅作用于仅代理模式 |
| `deepLink` | `true` | `clash://` 接入 `AndroidManifest.xml` intent-filter |
| `uiLanguage` | `true` | 沿用 SPA 双语与跟随系统主题 |

前端只需按 `runtime.capabilities.*` 控制显隐；`platform === 'android'` 仅用于文案、Android 专用设置与 JS Bridge 接入，不作为功能开关（遵循 `02-Clash-App-设计文档.md` §3.2）。

### 4.2 Core / 壳接口约束

- **已落地（2027-01-01）**：Core 以 `gomobile` AAR 嵌入 App 进程，`mobile.StartWeb` 在进程内启动本地回环 HTTP 服务，WebView 加载该地址并继续使用共享 SPA；不存在独立 helper 或外部 Mihomo 子进程。
- **进程内调用**：嵌入式 helper 通过 `privileged.Client.Handler` 进程内通道调用，不监听 helper socket；`/api/core/*` 等接口与桌面使用同一套 helper 实现。独立进程 + 本地端口（早期方案 B）未采用为运行形态。
- **Android 数据目录**：`filesDir/etc`、`filesDir/var`、`filesDir/run`，与 Core 的 `--config-dir/--data-dir` 对应；默认订阅缓存 `default-subscription.cache.json` 与 Release 缓存 `release-cache.json` 随私有目录持久化。
- **VpnService fd 传递**：`VpnService.Builder.establish()` 返回 `ParcelFileDescriptor`，以 fd 号传给 Mihomo Tun；Core 需支持在 Android 环境下不创建 wintun/utun 而直接使用传入 fd，并处理 `protect()` 防回环。
- **生命周期**：移动端无 Windows helper 特权进程，Core 与 WebView 同进程或同 UID；退出/撤销 VPN/系统杀进程时按 §2 #8 顺序清理，不留半开 tun。

---

## 5. 调整 / 兼容 / 验证 / 规划四类事项清单

### 5.1 需要调整（代码改造，按执行顺序）

> 下表的模块为设计拆分；完成状态以 §6.1 为准。

| 序 | 模块 | 具体改动 | 责任层 |
|---|---|---|---|
| A1 | `Clash-Core/platform/android`（新增） | Paths、Process（同进程/本地服务）、Tun（VpnService fd + protect）、Proxy（空实现）、Capabilities（§4.1）、Notify（前台服务通知回调） | Core |
| A2 | `Clash-Core/internal/api/legacy` | 新增 Android platform 分支下默认订阅/停用空白配置、SAF 导入结果落盘路径、`/api/app/releases` 增加 Android 资产归类；不改动桌面 API 契约 | Core |
| A3 | `Clash-App/ui/src/services/runtime.ts` + `capabilities` 检查 | 补齐 `appUpdateChannel` 概念（或 `capabilities.appUpdates` 细分），去除任何 `platform === 'windows'` 的功能性判断残留（仅保留桥接通道选择） | UI |
| A4 | `Clash-App/ui/src/services/external-links.ts` | 新增 `android` 分支调用 JS Bridge `ClashAndroid.openExternalUrl`；WebView 侧 `shouldOverrideUrlLoading` 兜底 | UI + 壳 |
| A5 | `Clash-App/ui/src/composables/useApkUpdate.ts`（新增） | 对齐 `useWindowsUpdate.ts` 的缓存/去重/超时/进度语义；对接 Kotlin APK 下载与安装结果；供 `useAppUpdateFlow.ts` 分发 | UI + 壳 |
| A6 | `Clash-App/ui/src/pages/SettingsPage.vue` | 泛化更新通道、隐藏 Windows/env/icons/自启、新增 Android 平台设置分组、手机端二级页导航 | UI |
| A7 | `Clash-App/ui/src/styles.css` + `tokens.css` | 断点统一 `< 768px`、底部 Tab 与抽屉、安全区 token、44px 触达区、`dvh`、输入 ≥ 16px；保持颜色/样式门禁通过 | UI |
| A8 | 逐页组件（§3.2 / §3.3） | 9 页 + 公共组件移动端适配；`ProfilesPage`/`ProxiesPage`/`SettingsPage` 为高优先级 | UI |
| A9 | `Clash-App/platforms/android`（新增） | Kotlin壳：`MainActivity`（WebView + Bridge + 深链）、`ClashForegroundService`（VPN + 通知 + 流量）、`VpnService` 实现、`SAF` 导入、`DownloadManager`/安装器、崩溃日志与权限引导 | Android 壳 |
| A10 | CI / 发布 | Core 增加 `linux/amd64` 交叉编译及 Android 可复用的 Go 产物；App 增加 Android build job（JDK/Gradle/NDK、签名、AAB/APK、SHA256SUMS、Release 资产与 `release_catalog.go` 归类对齐） | CI |

### 5.2 兼容性矩阵

| 维度 | 范围 | 处理策略 |
|---|---|---|
| Android 版本 | 最低 `API 26 (Android 8.0)`；重点验证 10 / 12 / 13 / 14 / 15 | `POST_NOTIFICATIONS` 13+ 动态申请；`FOREGROUND_SERVICE_SPECIAL_USE` 34+ 清单声明；`VpnService.prepare()` 每次连接前检查授权 |
| WebView | Android System WebView 与 Chrome 内核（2023+） | 避免实验性 CSS；`dvh` 用 `vh` 回退；JS Bridge 仅传白名单 URL；关闭 `domStorage`/`javaScript` 例外需明确 |
| 厂商 ROM | AOSP、小米/MIUI、华为/EMUI/HarmonyOS、OPPO/ColorOS、vivo/OriginOS | 前台服务保活、电池优化白名单引导页；禁止依赖后台常驻计时器；给用户明确「后台被杀需重连」提示 |
| 屏幕/形态 | 360×640、390×844、412×915、平板 768–1024、折叠屏展开/折叠、横竖屏切换 | `< 768px` 手机布局；768–1023px 平板双列；配置变更不丢 VPN 连接；`viewport-fit=cover` + 安全区 |
| 字体/缩放 | 系统字体 85%–200%、WebView `textZoom` | 使用 `rem`/`dvh`，禁止固定高度裁切文本；长文本可换行；布局不因放大出现横向滚动 |
| 主题 | 深色/浅色、跟随系统 | 沿用 `data-theme` 与 `prefers-color-scheme`，新增平台主题优先级按 `02` §3.3；状态栏颜色与主题同步 |
| 网络环境 | Wi-Fi / 5G / 弱网 / 无网 / 代理链路不通 | Release Catalog 与默认订阅缓存保证离线可打开；超时 15s 提示；连接失败不破坏 VPN 状态并给出重连入口 |
| 架构 | `arm64-v8a`（必选）、`armeabi-v7a`（可选） | Core/依赖按 ABI 打包；64 位强制要求下以 arm64 为主，PoC 记录包体差异 |

### 5.3 验证清单（可直接勾选执行）

> 状态说明（2027-01-01）：仅有证据的条目才勾选；其余保持未勾选，表示正式验收或归档尚未全部完成。已完成的真机证据见 `Clash-Next/spikes/S-A1.md` §2.6：小米 23113RKC6C / Android 17 上连接 VPN → fd 注入 → 应用订阅 → 33 节点 → 代理访问返回 204 → 强制停止后网络恢复；vivo V2245A / Android 15 上以 `adb install -r --no-streaming` 安装最新 Debug APK，完成 SAF 导入四项真机复验（选文件回传/取消/超 12 MiB 拒绝/导入后出现在配置列表）。

**S-A1 PoC 门槛（先于一切开发）**
- [x] 真机安装最小包：`VpnService.prepare()` → 授权 → `establish()` 获得 fd → Mihomo Tun 接管 → 访问外网成功（2027-01-01 小米真机：`tun0` gvisor + 代理流量 204）
- [x] `protect()` 防回环生效：代理节点为远端时不出现死循环/本机断网（`SocketProtector` + `addDisallowedApplication`，真机代理链路验证）
- [ ] 方案 A（gomobile AAR）与方案 B（本地端口）记录：APK 体积、常驻内存、启动耗时、稳定性，给出书面 A/B 结论（已有 AAR 22–23 MB、Debug APK 97 MB→约 390 MiB（最新构建 408.9 MB）等零散数据，正式 A/B 报告未归档）
- [ ] 撤销 VPN / 强制停止 / 卸载后手机网络立即恢复（已验强制停止后 0.8s 恢复；撤销授权与卸载场景待补）

**Core / API 回归**
- [ ] `go test ./...` 全绿（隔离 `APP_CONFIG_DIR`/`APP_STATE_DIR`）
- [ ] `/api/runtime` 的 `platform=android` 与 §4.1 capabilities 一致
- [ ] 默认订阅同步、黑名单关键词重应用、停用默认订阅切 `MATCH,DIRECT`、重启对账全部通过
- [ ] `/api/app/releases` 能正确归类 Android `.apk`/`.aab` 并忽略签名/校验文件；离线打开缓存不空白（已有实现：`.apk` 归类为 `android-arm64` 并有单测；`.aab` 尚未归类）

**UI 移动端回归（360×640 与 390×844 至少两档）**
- [x] 9 个页面 + 底部菜单栏（5 高频 + 更多抽屉）在 360×640 与 390×844 两档无页面级横向滚动、无安全区遮挡（2027-01-01 vivo V2245A CDP 审计 `hOverflow=0`；弹窗底部抽屉与部分组件内横向滚动/裁切仍待细化）
- [x] 所有主要点击目标 ≥ 44px；表单输入 `font-size: 16px` 不触发 WebView 自动缩放（两档审计 `smallInput=0`；帮助图标 `16×16` 通过 `::after` 扩展触达区至 44×44）
- [x] 所有界面触摸滚动与固定标题栏在 Android 真机通过基础验收（2027-01-01 vivo V2245A / 360px：Dashboard、代理、订阅实测触摸改变 scrollTop；配置编辑器、规则虚拟列表、连接表格、日志专用滚动容器均可滚动；标题工具按钮留在 x=10–350 屏内；详情记录见本节 23:46 真机记录）。尚待 390×844 与 Android IME 弹起回归。
- [ ] 黑白名单标签输入（中文输入法 Enter、逗号、粘贴、删除 chip）正确
- [ ] 编辑节点「最终生效」与代理节点页口径一致，黑名单节点不出现在真实列表
- [ ] 订阅官网外链、GitHub 图标、更新日志外链均拉起系统浏览器
- [ ] 默认订阅置顶/默认徽标对比度/停用启用/企业状态文案正确
- [ ] `npm run check`（i18n 2383+ / typecheck / stylesheet / colors / 304+ tests / Vite build）全绿

**功能与生命周期**
- [ ] 深链 `clash://install?url=...` 预填订阅表单（不自动导入）；`clash://open?profile=...`
- [x] SAF 导入 YAML / 配置文件成功并出现在配置列表（2027-01-01 vivo V2245A：选择 `saf-smoke.yaml` → 弹窗保留已选文件 → 导入成功出现 `saf-smoke` 配置；取消选择不报错且弹窗保持；超 12 MiB 文件提示「配置文件超过 12 MiB 限制」且弹窗保持。同时修复：窗口焦点恢复派发 `clash-vpn-state-changed` 触发 `refreshKey` 重建当前页，导致导入弹窗被冲掉、已选文件丢失；修复为原生状态去重 + `ProfilesPage`/`ProxiesPage` 暴露 `refreshPage` + 导入后重置已选文件）
- [ ] 前台服务通知显示连接状态/节点/流量；锁屏与切后台存活 ≥ 30 分钟
- [ ] 节点切换、延迟测试、代理模式切换、连接关闭、日志搜索、规则筛选可用
- [ ] 电池优化/通知权限/VPN 权限被拒时有明确引导且不崩溃
- [ ] 应用内检查更新 → 统一弹窗 → 进度 0→100% → 安装 → 重启后版本更新
- [ ] 连续开关 VPN 5 次、反复切节点 20 次无崩溃/无断网残留

**发布与合规**
- [ ] APK/AAB 签名（发布密钥独立保管）、SHA256SUMS 与 Release 资产对齐
- [ ] `REQUEST_INSTALL_PACKAGES` 说明与 Play 政策合规评估；若上商店则改用商店更新通道
- [ ] 崩溃日志与诊断信息脱敏（不含订阅 token/用户密码）

### 5.4 待规划与待决策事项

| 项 | 决策点 | 建议 |
|---|---|---|
| 更新分发渠道 | GitHub Release APK vs 自建 APK 仓库 vs 应用商店 | 首版沿用 GitHub Release + `release_catalog.go` 归类；通过 `REQUEST_INSTALL_PACKAGES` + FileProvider 安装；上架时切商店更新通道，关闭自装 |
| Core 嵌入形态 | 方案 A gomobile AAR vs 方案 B 独立进程/本地端口 | 已采用 AAR 嵌入 + 进程内 `mobile.StartWeb` 本地回环（SPA 零改造）；A/B 性能对比待归档 |
| 按应用分流 | 是否申请 `QUERY_ALL_PACKAGES` | 能力位与 `01`/`spi.go` 保持一致声明 `true`；GitHub 分发版可申请权限并提供独立「应用分流」页，Play 上架版按政策降级隐藏列表并给出提示 |
| 局部原生化 | WebView 是否局部改 Compose | 仅在移动端实测长列表/手势不可接受时，对代理节点/连接页做局部 Compose 化，其余仍复用 SPA |
| 后台保活 | 前台服务 `foregroundServiceType` 选型 | `specialUse`（或 `dataSync`）按 Android 14+ 要求声明，配合电池优化白名单引导 |
| 崩溃/诊断 | 是否引入崩溃上报 | P2 可先本地崩溃日志 + 用户手动导出，避免隐私合规复杂度 |
| 多语言/主题 | 跟随系统 vs 内置选择 | 沿用 SPA 现有语言与主题设置，新增 Android 平台文案放 `locales/platform/android.json` |

---

## 6. 执行排期（WBS）与门控

| 阶段 | 目标 | 交付物 | 依赖 | 门控/验收 |
|---|---|---|---|---|
| **S-A1 PoC**（3 天） | 验证 VpnService fd 注入与 Core 嵌入可行性 | 真机 PoC、A/B 对比报告 | 无 | §5.3 PoC 门槛全部勾选 |
| **A-C1 Android Core 适配** | `platform/android` + capabilities + 生命周期清理 + Release Catalog Android 归类 | Core 代码与单测、API 契约通过 | S-A1 | `go test ./...` 绿；`/api/runtime` 能力正确；默认订阅停用清空生效 |
| **A-U1 移动端 UI 适配** | 全局导航/安全区/触摸 + 9 页 + 公共组件 | `styles.css`/`tokens.css`、页面与组件改动、视觉基线截图 | A-C1（可按 mock 并行） | §5.3 UI 移动端回归全绿；`npm run check` 全绿 |
| **A-U2 新增功能整合** | §2 的 11 项功能逐项落地 Android | `external-links.ts`、`useApkUpdate.ts`、SettingsPage 通道泛化、UpdateModal 复用 | A-U1 + 壳接口 | §2 全部验收点通过 |
| **A-S1 Android 壳** | Kotlin + WebView + Bridge + ForegroundService + VpnService + SAF + 深链 + APK 安装 | `Clash-App/platforms/android/` 可安装 APK/AAB | A-C1 / A-U2 | §5.3 功能与生命周期全绿；保活 ≥ 30 分钟 |
| **A-R1 发布与用户实测** | GitHub Release 资产、更新通道、用户测验 | 签名 APK/AAB + SHA256SUMS + 发布说明 | A-S1 | 用户按 `05` §3.4 Android 清单实测通过；无 P0/P1 → P2 关门 |

**门控规则**：任一阶段未通过门控不进入下一阶段；P2 用户实测通过后才启动 P3 FnOS（沿用 `00`/`05` 既定顺序）。

### 6.1 当前状态（2027-01-01）

| 阶段 | 状态 | 已完成 | 未完成 / 阻塞 |
|---|---|---|---|
| **S-A1 PoC** | 部分通过 | AAR 22–23 MB、Debug APK 可构建；模拟器与小米真机完成连接 → 订阅 → 33 节点 → 代理 204 → 断开恢复；vivo V2245A 上 `adb install -r --no-streaming` 可安装 Debug APK，SAF 四项复验通过 | A/B 内存/冷启动/稳定性报告未归档；撤销授权与卸载后恢复待补 |
| **A-C1 Core Android 适配** | 部分完成 | `platform/android`、嵌入式 helper、进程内 Mihomo（fd 注入 + protect + gvisor）、嵌入式校验/GEO 预下载、`config/effective` 启动配置定位、GLOBAL 选择与运行态修正；Release Catalog 已支持 Android `.apk` 归类（`android-arm64`） | Release Catalog 尚未归类 `.aab`；嵌入式生命周期清理与 API 回归未系统验收 |
| **A-U1 移动端 UI 适配** | 主体完成，细项基本完成 | 断点统一 `< 768px`；底部菜单栏 6 入口（5 高频 +「更多」按钮打开底部抽屉，顶栏移除「更多」）；`viewport-fit=cover` + 安全区 token；44px 触达与 16px 输入；标题栏按 `标题栏.csv` 验收并在 2027-01-02 定型（Dashboard 主行占满 + 摘要 10px 双侧间距 + 刷新槽 44px，快照备份「目前阶段最满意的样式-202701021230」）；原生 VPN 按钮配色 2027-01-02 调整为主题面板背景 `#232425` + 状态文字色（连接绿色 `#43D17B` / 断开橙色 `#FFBF5B`），含按压/悬停 `#2F3033` 反馈；360×640 与 390×844 两档九页 CDP 审计无横向滚动、无输入缩放；`BaseModal` 移动端底部抽屉、焦点输入滚动与底部安全区；关闭全部连接/删除配置/重启 Core/清理更新记录改为 App 内确认；Android 仪表盘隐藏独立 TUN 开关（VPN 连接即为 TUN 生命周期入口） | 软键盘真实弹起（系统 IME）与黑白名单中文输入法/外链/徽标逐项验收、视觉基线截图；桌面端危险操作回归 |
| **A-U2 新增功能整合** | 部分完成 | 外链 Bridge、深链、SAF 文件选择器（已真机复验）、配置应用后重启 VPN（deferred-restart）、退出登录隐藏等已接入 | APK 下载/校验/安装、`useApkUpdate`、Android 平台设置、更新通道泛化未实现 |
| **A-S1 Android 壳** | 进行中 | Kotlin/WebView/VpnService/ForegroundService/嵌入式内核与深链可运行；Debug APK 可产出；SAF 回传修复已真机复验（`pending result` + 250ms 轮询 + 焦点恢复不再重建页面） | 保活 30 分钟、权限拒绝与跨 ROM 矩阵未验证 |
| **A-R1 发布与用户实测** | 未开始 | 无 | App `release.yml` 的 Android 仍为占位；无签名 APK/AAB、无 Release 资产与 SHA256SUMS；未做完整用户验收 |

**2027-01-01 根滚动与标题栏修复记录（vivo 真机复验阻塞）**：

- 定位原因：移动端媒体查询原先只将 `#app` 切为 flex column，但 `.main` 继承 desktop 的 `height:calc(100vh - var(--workspace-gap))` 与 `min-height:0`；此前 A-U1 补丁又新增 `.main{min-height:100dvh}`，其最小高度超过视口（测得 1074px > 690px），`#app`/`body` 的 `overflow:hidden` 把溢出裁掉，`.content` 被撑成 `scrollHeight==clientHeight`，没有真实滚动范围。
- 修复：`.main` 使用 `height:100dvh; min-height:0; flex:1 1 0%`；普通 `.content` 明确 `overflow-y:auto`、`-webkit-overflow-scrolling:touch`、`touch-action:pan-y pinch-zoom`；日志/配置子滚动容器与规则视口补齐 touch/overscroll 属性。
- 标题栏：手机端标题/搜索/语言放主行，页面操作放第二行；刷新为 44×40 紧凑图标，工具区独立横滑、`overscroll-behavior-x:contain`，不扩大页面宽度；设置页不再把标题、搜索、语言、刷新挤在单行；长工具栏可横向滑动不与操作按钮叠压。
- 初次更新时 vivo 将启动拦到「应用使用时间限制」Activity；随后系统回到桌面，重新启动 Clash 并通过 vivo 安装确认后，最新 APK 已安装（409,011,516 B，23:39）。
- **真机滚动验收通过**：360×690 vivo WebView 下，Dashboard（VPN 连接后内容 1381/584）、代理节点（1487/578）、订阅配置（1018/584）实测触摸滑动 scrollTop 改变（Dashboard 0→332→716，代理 0→312）；配置编辑器 `.cm-scroller` 1252/504、规则虚拟列表 `.rule-viewport` 500202/500、连接表格与日志 `.logs-full` 2628/476 均存在独立可滚动区域。日志滚动容器纵向滚动可用；连接表格保留横向滚动；页面根横向宽度仍严格等于视口。
- **标题栏真机检查通过（360px）**：代理页策略/展开/延迟测试/刷新按钮均在 x=10–350 范围，宽 44–62px、高 44px（页内筛选 select 34px）；配置页 5 个工具按钮 + 刷新均在屏内；连接页搜索 215px，关闭全部 68px、刷新 44px；日志页 100行/级别筛选各104×34、刷新44×44；设置页标题/语言/刷新无重叠，工具按钮未超 x=350；更多抽屉位于底栏上方并可导航。
- 安装后重新运行 `npm run check`：i18n 2399、49 文件/305 tests 全绿；Android `assembleDebug` 成功（最终 APK 409,011,516 B，23:39）。

**2027-01-01 真机复验记录（vivo V2245A / Android 15，ADB `10ACCL1LLZ000YN`）**：

- 安装：`adb install -r --no-streaming` 成功（旧 `Performing Streamed Install` 挂起问题不再复现；普通 streamed install 仍不可靠）。
- 发现并修复阻塞：选文件后 `MainActivity.onWindowFocusChanged()` 派发 `clash-vpn-state-changed`，前端 500ms 后 `refreshActivePage()` 因 `ProfilesPage` 未暴露 `refreshPage` 而执行 `refreshKey += 1`，`<component :key>` 重建页面 → 导入弹窗关闭、`selectedFile` 丢失（回传链路本身正常，事件与 `new File()` 均已执行）。
- 修复：Kotlin `lastPublishedVpnState` 去重（状态未变不派发）；`ProfilesPage`/`ProxiesPage` 新增 `defineExpose({ refreshPage })`；`importFile` 成功后重置 `selectedFile`/`fileName`。
- 复验项（全部通过）：选文件回传后弹窗保持并显示 `saf-smoke.yaml / 115 B`、名称变为 `saf-smoke`；点击导入后配置列表新增 `saf-smoke` 且 toast「已导入」；取消选择后弹窗保持、无报错；13 MiB 文件提示「配置文件超过 12 MiB 限制」且弹窗保持。
- 副作用确认：VPN 全程保持连接（`tun0` + `VpnNetworkProvider`）；测试配置与设备测试文件已清理。
- **AAR 落后导致 `/api/config/effective` 502（已修复并复验）**：Core 工作树 15:34 已在 `internal/helper/status.go` `activeRaw()` / `reconcileBootstrap()` / `systemStatus()` 增加 `h.kernel != nil` 嵌入式内核分支，但 `libs/clash-core.aar` 仍是 12:53 旧包，真机配置页报 `502 {"error":"无法定位 Mihomo 启动配置"}`。使用默认 GOCACHE（工作区 `toolchain-gocache` 存在 `Access is denied` 缓存项）重建 AAR（`GOFLAGS="-tags=cmfa,with_gvisor"`、`CGO_LDFLAGS="-Wl,-z,max-page-size=16384"`）并重建安装 Debug APK（409,005,985 B，21:12）后复验：未连 VPN 时仪表盘正确提示「VPN 未连接，请先启动 VPN」，连接后 `tun0` 路由生效、`/api/status` 返回 Mihomo 配置、`/api/config/effective` 返回 `200 /data/user/0/com.muzixy.clash/files/etc/config.yaml (managed, 457169 B)`、配置页正确显示当前生效配置内容。
- **A-U1 移动端导航与安全区（21:55 真机验收）**：`index.html` 加 `viewport-fit=cover`；25 处 `680px` 断点统一为 `768px`；`App.vue` 增加底部菜单栏（仪表盘/代理节点/订阅配置/连接/设置 +「更多」按钮）与更多抽屉（配置文件/规则/日志/旁路由检查），顶栏「更多」已移除；`ui-polish.css` 增加安全区 token、44px 触达与 16px 输入防缩放。`npm run check` 全绿（i18n 2394、49 文件/305 测试）。vivo V2245A 360×640 与 390×844 两档九页 CDP 审计：`hOverflow=0/9`、`smallInput=0/9`、主按钮触达达标（仅 16×16 帮助图标视觉尺寸小，已用 `::after` 扩至 44×44）。「更多」按钮打开抽屉 → 点「日志」→ 抽屉关闭并导航成功。
- **VPN 按钮配色（仅样式，2027-01-02 调整后为准）**：`MainActivity.kt` 的 `refreshVpnButton()` 两种状态统一使用主题面板背景 `#232425`（1px 描边 `#383A3D`、12dp 圆角，与其他按钮一致）；状态色改为文字色——未连接「▶ 连接 VPN」为绿色 `#43D17B`（主题 `--good`），已连接「■ 断开 VPN（内核运行中）」为橙色 `#FFBF5B`（主题 `--warn`）；按下/悬停背景过渡为 `#2F3033`（描边 `#464A4F`），松开恢复。文案、点击逻辑与布局不变。历史方案（未连接深绿 `#187D45`+白字、已连接琥珀 `#F5B942`+深墨字）已废弃，仅作追溯。
- **A-U1 细项（22:24 APK，vivo V2245A）**：`BaseModal` 在 `<768px` 改为贴底全宽抽屉、最大 `92dvh`、底部安全区、内部滚动与 overscroll contain；输入框聚焦监听 `visualViewport` 并滚动最近可滚动容器（只在低于可视底部时触发）。真机添加订阅弹窗 rect `(0,195)-(360,690)`、圆角 18px；键盘未弹起时输入框可见，真实 IME 挤压/滚动尚待手工确认。连接页关闭全部、配置删除、Core 重启、结果不明时清除更新记录改为 App 内二次确认；逐项取消不应调用 API（尚待交互测试）。Android 仪表盘隐藏独立 TUN 开关与设置弹窗，保留运行模式；VpnService 连接/断开作为 TUN 生命周期入口。
- **安装方式补充**：vivo V2245A 上 `adb install -r --no-streaming` 再次出现长时间挂起；改用 `adb push <apk> /data/local/tmp/app-debug.apk` + `adb shell pm install -r /data/local/tmp/app-debug.apk` 成功（本地/设备端/已装 base.apk 三方 MD5 一致，未清用户数据）。
- **标题栏 CSV 验收（2027-01-02 01:28，360/390px）**：四个单行页标题完整（仪表盘/订阅配置/旁路由检查/设置），刷新按钮固定右侧 44×44（360px x=306–350；390px x=336–380），高度 59–62px；五个双行页为代理节点/配置文件/规则/连接/日志，标题行+操作行，刷新在第二行最右；高度分别 82/89/82/82/85px。策略组与规则集按钮及同栏控制统一 36px 高，间距 6px。Dashboard “仪表盘”到“最终节点”外间距实测 10px；排除刷新按钮左移与单行标题被裁问题。真机截图已保存于 `.tmp/header-dashboard-final.png`、`header-profiles-final.png`、`header-settings-final.png`、`header-proxies-final.png`。
- **标题栏最终定型（2027-01-02 12:03）**：Dashboard 标题栏经多轮 flex/对齐调整后，最终回到并固化 11:04:42 那组规则为主行占满剩余宽度（`flex:1 1 0%; width:0`）、标题组与节点摘要 `gap:10px`、节点摘要容器同样占满（`flex:1 1 0%; width:0`）、刷新操作槽固定 44px 且左侧 10px、整行靠左；节点芯片/名称按可用空间自适应。该版本经用户确认并通过实机复验（小米 23113RKC6C，安装时间 12:03:57），对应样式文件快照已备份为「目前阶段最满意的样式-202701021230」（见 `.tmp/titlebar-backup-202701021230/`）。此前 10:21–11:08 的多轮改动（主行 `max-content` 收缩、整行左/右对齐切换、`-1px` 边距、芯片 `max-content` 等）均被此版本取代。
- **小米复验通过（2027-01-02 14:03，用户确认）**：标题栏最终定版与 VPN 按钮新配色（主题面板背景 `#232425` + 状态文字色连接绿 `#43D17B` / 断开橙 `#FFBF5B`）在小米 23113RKC6C 上复验成功。
- **应用内更新链路与签名 CI 首次发布通过（2027-01-02 17:55）**：按同号规则发布 `Clash-Core v0.1.10`（含 Android 嵌入实现/`SetEmbeddedMode`/嵌入式状态对账/`.aab` 归类）→ Core release 五平台产物成功 → `bump-core.sh v0.1.10` 更新 core.lock → App `v0.1.10` Release CI 全绿（build android/fnos/linux/windows + release）。Release 资产含 `Clash-Android-0.1.10.apk`（126.8 MB）与 `Clash-Android-0.1.10.aab` + `SHA256SUMS.txt`；APK 签名经 `apksigner` 验证为 release 密钥库（SHA-1 `93ff94…`，DN `CN=Muzi, O=Muzi, C=CN`）。CI 期间修复：Core tag go.mod 缺 x/mobile 依赖、stdlib 输出目录不存在、误传 Windows aapt2 路径、Core tag 落后 main 7 提交（发 v0.1.10 解决）。
- **Android 图标统一（2027-01-02 19:10，v0.1.11）**：Android 应用图标改用 `Clash-App/assets/icon`（与 Windows/macOS 同源：深蓝 `#1348B8` 圆角方 + 纯白同心环，`clash-icon.svg`）。`assets/icon/render.py` 新增 `render_android`：同一份 SVG 重出 `mipmap-{mdpi..xxxhdpi}/ic_launcher.png`（48–192px）与 `drawable-{mdpi..xxxhdpi}/ic_launcher_foreground.png`（adaptive 108dp 画布，主体 66% 安全区）；adaptive 背景色 `#1348B8`；旧占位矢量盾牌已删。随 v0.1.11 发布并真机验证（vivo 桌面/最近任务图标显示新图标）。
- **vivo 安装 0.1.10 签名包阻塞（待用户解锁）**：按 ③ 卸载 vivo 上 debug 签名旧版（卸载成功）后，push+安装 0.1.10 签名 APK 时设备处于锁屏，系统返回 `INSTALL_FAILED_ABORTED: User rejected permissions`（vivo 安装确认需要解锁后点「继续安装」）。应用当前未装，**待用户解锁确认后继续安装与 ④ 应用内更新端到端验证**。
- **签名密钥与 Release CI 落地（2027-01-02 14:47–15:02）**：生成 release 密钥库 `clash-app.jks`（alias `clash-app`，`CN=Muzi, O=Muzi, C=CN`，SHA-1 `93ff94…`）；本地签名 APK 验证通过（`app-release.apk` 385 MB，`apksigner verify` 证书 DN 一致）；GitHub Secrets 4 条已配置。`release.yml` 修正：签名由 CI 运行时写入 `~/.gradle/gradle.properties`（`clash.release.*`，不进仓库）→ `signingConfigs`（修复原先 `assembleRelease` 只产 unsigned 包）；加 `--no-daemon` + `-Pandroid.aapt2FromMavenOverride`（Windows AAPT2 daemon 启动失败规避）。`build.gradle.kts` 增加 release `signingConfig` 读取 `clash.release.*` / `CLASH_RELEASE_*`（未配置时仍 unsigned；Debug 构建不受影响，已验证）。

---

## 7. 风险与回滚

| 风险 | 影响 | 缓解与回滚 |
|---|---|---|
| 厂商 ROM 杀后台导致 VPN 断开 | 用户断网感知 | 前台服务 + 电池优化白名单引导 + 断开通知与一键重连；回滚为「仅代理模式」可选开关 |
| WebView 移动端体验不达标 | 交互卡顿/误触 | 先做响应式与触达优化；局部高频页 Compose 化；保留桌面 SPA 不变 |
| Core 嵌入包体/内存过大 | 安装失败/低配机卡顿 | S-A1 记录 A/B 数据；优先方案 B；必要时裁剪 GEO/非必需资源，按 ABI 分包 |
| Android 14+ 前台服务/安装权限限制 | 无法保活或无法安装更新 | 按版本动态申请与引导；商店渠道关闭 APK 自装 |
| JS Bridge / 外链安全 | 任意 URL 唤起 | 白名单仅 `http/https`、URL 编码与 `Intent` 校验；WebView 禁用 file:// |
| 共用 SPA 改动影响 Windows 已发布行为 | 桌面回归 | 所有平台差异走 `capabilities` 与更新通道分发；Windows `npm run check` + Rust `cargo check` 必跑；按 `v0.1.9` 基线回归 |

---

## 8. 文档联动更新记录

- 本文件为 P2 Android 的可执行适配规划，与 `02` §3/§4.4、`03`、`05` §3.4/§9 互为索引；三仓 `docs/` 同步一份。
- `05-实施计划与里程碑.md` §3.4 Android 测验清单扩充指向本文档 §5.3；§9 S-A1 输出增加「A/B 结论与移动端 UI 基线」。
- `00-总览与路线图.md` §4 能力矩阵与本文档 §4.1 对齐（Android：`installedApps=true` 运行时按权限降级，`autoStart=true` 仅代理模式，`bypassRouter=false`）。
