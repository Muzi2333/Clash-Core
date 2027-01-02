# Clash-Core

**Mihomo / Clash 核心能力平台** —— 无界面的代理核心管理服务，把订阅、配置、规则、代理、连接、日志、DNS、网络、TUN、系统代理、内核与 GEO 的全部管理能力收敛为一个统一接口平台；平台相关实现通过 SPI 隔离，Windows / Linux / fnOS / Android 等外壳（Clash-App）共用同一个核心。

> 状态：**P1 Windows 已交付；P2 Android 开发中**。Windows 侧完成 W1–W3 与后续发布（同号基线 `v0.1.9`）；Android 侧已落地 `platform/android`、嵌入式 helper、进程内 Mihomo 与 `mobile.StartWeb`（AAR 嵌入），模拟器与真机基础链路已验证；SAF 复验、移动端 UI、APK 更新与 Android Release 仍待完成（见 `docs/09-Android平台适配规划.md` §6.1）。`docs/00–05` 为设计基线，Android 执行规划见 `docs/09`；交付顺序见 `docs/05-实施计划与里程碑.md` §2。
>
> **免责声明**：本项目是独立开源项目，与 Clash 原作者（Dreamacro）及 MetaCubeX 官方无关；上游致谢见文末。

## 定位

| 项目 | 职责 |
|---|---|
| **Clash-Core**（本仓库） | 无 UI 能力平台：业务内核 + 平台 SPI + 特权 Helper + `/api/v1` 接口 |
| [**Clash-App**](https://github.com/Muzixy/Clash-App) | 多平台外壳：统一 UI、系统对接、打包发布（Windows / Linux / fnOS / Android / macOS / iOS） |

## 设计文档

| 文档 | 内容 |
|---|---|
| [docs/00-总览与路线图.md](docs/00-总览与路线图.md) | 两个项目的关系、现有三仓库源码去向、五条设计原则、Phase 0–7 路线图 |
| [docs/01-Clash-Core-设计文档.md](docs/01-Clash-Core-设计文档.md) | 核心平台完整设计：14 个业务模块、平台 SPI、特权执行层、API v1、各平台技术路线 |
| [docs/02-Clash-App-设计文档.md](docs/02-Clash-App-设计文档.md) | 多平台外壳与平台特化设计：共享 SPA、各端壳、职责边界、打包 |
| [docs/03-UI统一样式保障方案.md](docs/03-UI统一样式保障方案.md) | 所有平台统一样式的四道闸门：唯一 UI 源、引擎统一、样式契约、双引擎视觉回归 |
| [docs/04-命名与构建发布规范.md](docs/04-命名与构建发布规范.md) | 仓库形态（双仓 + 平台分目录）、命名/品牌层级、纯 CI 构建（本地零工具链）、Actions 骨架 |
| [docs/05-实施计划与里程碑.md](docs/05-实施计划与里程碑.md) | 平台交付顺序与门控（Windows→Android→FnOS→Linux）、DoD 与测验清单、W1–W7 WBS、契约治理、风险回退 |
| [docs/09-Android平台适配规划.md](docs/09-Android平台适配规划.md) | Android Core/VpnService、SAF、9 页移动适配、更新发布与验收清单 |

## 当前进度（P1 Windows 已交付 · P2 Android 进行中）

```
cmd/clash-core/                    入口：serve --role=web|helper / version / doctor / migrate
internal/helper/                   特权 helper 角色（W3c：白名单路由、Token 鉴权、配置/内核事务、SPI 调用）
internal/api/                      /api/v1 路由（health、runtime）+ 契约测试 + Legacy 回退挂载
internal/api/legacy/               旧 web 网关（W2b 迁入：31 文件，门面 Options/New/Handler/Start/Shutdown）
internal/privileged/               特权 helper 客户端（W2b 随迁，支持 socket 与进程内 Handler 传输）
internal/platform/                 SPI 接口（Adapter + Process/Fs/Tun/Proxy）、注册表、能力矩阵
internal/platform/platformunix/    Unix 共用 SPI（/proc 进程、access 可写判定）
internal/version/                  版本信息（ldflags 注入）
platform/{windows,linux,darwin,android}/  各平台 SPI 实现（数据目录、能力矩阵、进程/TUN/系统代理）
platform/android/patches/          Android 补丁与排障说明（sing_tun 错误定位）
mobile/                            gomobile 绑定（StartWeb/StopWeb、VpnService fd、嵌入 helper 与 Mihomo）
pkg/api/                           Go 契约类型 + openapi.yaml（唯一契约源）
internal/configyaml/               YAML 增强/校验（W2a，从 Clash-Manager 迁入）
internal/mihomo/                   Mihomo Controller 客户端（W2a）
internal/ruleimport/               规则导入解析（W2a）
internal/logstore/                 日志存储（W2a）
internal/appsettings/              应用设置存储（W2a）
internal/mihomolog/                日志流管理（W2a）
VERSION                            当前版本（0.1.9）
```

本地开发（Go 1.26.10）：

```sh
go vet ./... && go test ./...
go run ./cmd/clash-core serve --role=web --listen 127.0.0.1:17890
curl http://127.0.0.1:17890/api/v1/health
curl http://127.0.0.1:17890/api/v1/runtime
curl http://127.0.0.1:17890/api/health        # 旧 /api/* 兼容别名（W2 期间保留）
```

旧网关相关环境变量：`CORE_CONFIG_DIR` / `CORE_STATE_DIR`（数据目录，来自平台 SPI 亦可）、`CORE_PUBLIC_DIR`（静态资源）、`CORE_LOCAL_TRUSTED=0|1`（本机回环是否免登录，Windows 默认开启）、`CORE_AUTH_USER` / `APP_AUTH_PASSWORD`（远程访问口令）、`PRIV_SOCKET_PATH`（helper 本地 socket；Windows 亦可为 `host:port`）。

Helper 角色（需特权：Unix root / Windows UAC 提升；开发调试可设 `CLASH_HELPER_ALLOW_NON_ROOT=1`）：

```sh
go run ./cmd/clash-core serve --role=helper            # Unix: RuntimeDir/clash-core-priv.sock；Windows: 127.0.0.1:17891
CORE_HELPER_TOKEN=<token> go run ./cmd/clash-core serve --role=helper --listen 127.0.0.1:17891
curl --unix-socket <socket> http://localhost/status -H 'Authorization: Bearer <token>'
```

旧数据迁移（G8，从旧 Windows 壳 `%APPDATA%\com.clashmanager.desktop` 迁到 `%APPDATA%\Clash`）：

```sh
clash-core migrate --dry-run --json                     # 自动探测旧目录并输出清单
clash-core migrate --from <旧目录> [--to <新根目录>]     # 执行迁移，冲突跳过并写 etc/migration-report.json
```

接口契约：成功响应 `{ "data": ... }`；失败响应 `{ "error": { "code", "message", "retryable" } }`。详细阶段计划见 `docs/05-实施计划与里程碑.md`。

Android 嵌入 AAR（本地，需 Android NDK 与 `gomobile`；gvisor 栈与 cmfa 标签必需）：

```sh
GOFLAGS="-tags=cmfa,with_gvisor" gomobile bind -target=android/arm64,android/amd64 \
  -androidapi=26 -javapkg=com.muzixy.clashcore \
  -o ../Clash-App/platforms/android/app/libs/clash-core.aar ./mobile
```

## 核心设计摘要

- **一个二进制多角色**：`clash-core serve --role=web`（普通权限，业务 API）与 `clash-core serve --role=helper`（特权，白名单系统操作）。
- **平台分支归零**：业务内核只依赖 `platform` SPI 接口，`platform/<os>/` 提供各平台实现；业务代码中不出现 `if runtime.GOOS`。
- **能力驱动**：`/api/v1/runtime` 返回 `capabilities`，前端按能力显隐功能，不按平台判断。
- **品牌与显示名统一为 `Clash`**；平台差异只体现在包 ID / 进程名 / 产物文件名等技术标识（见 04 号文档 §2）。
- **安全**：Helper 只暴露白名单端点 + 路径守卫 + token 鉴权；默认仅本机回环可达。
- **构建发布**：`release.yml` 交叉编译 5 个目标（linux amd64/arm64、windows amd64、darwin amd64/arm64）+ `SHA256SUMS.txt`，产物挂 GitHub Release，App 按 `core.lock` 下载使用；Android 以 `gomobile` AAR 由移动端构建流程单独产出，尚未纳入该 release 矩阵。

## 迁移来源

| 来源 | 说明 |
|---|---|
| `Clash-Manager` v1.7.4（`16771d1`） | 业务核心、Web API、配置事务、订阅增强、日志、GEO 等逻辑的真实实现 |
| `Clash-for-fnos`（`e37ee52`） | fnOS 生命周期、旁路由、应用中心更新等宿主集成逻辑 |
| 本机 `Clash-Win` | Windows 平台实现（wintun、UAC、自启、内核更新、深链、托盘）的先行验证 |

## 许可证

[GPL-3.0](LICENSE)。Mihomo 内核与其他第三方组件遵循各自许可证。

## 致谢

- [MetaCubeX/mihomo](https://github.com/MetaCubeX/mihomo) — Mihomo Core
- [chenpingonline/Clash-Manager](https://github.com/chenpingonline/Clash-Manager) — 公共 Vue / Go 实现与设计基础
- [chenpingonline/Clash-for-fnos](https://github.com/chenpingonline/Clash-for-fnos) — fnOS 宿主集成
