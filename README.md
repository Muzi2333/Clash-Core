# Clash-Core

**Mihomo / Clash 核心能力平台** —— 无界面的代理核心管理服务，把订阅、配置、规则、代理、连接、日志、DNS、网络、TUN、系统代理、内核与 GEO 的全部管理能力收敛为一个统一接口平台；平台相关实现通过 SPI 隔离，Windows / Linux / fnOS / Android 等外壳（Clash-App）共用同一个核心。

> 状态：**设计阶段**（v0.1 代码待迁移）。本仓库当前包含设计文档与许可证，源实现源自上游 [chenpingonline/Clash-Manager](https://github.com/chenpingonline/Clash-Manager)（v1.7.4）与 [chenpingonline/Clash-for-fnos](https://github.com/chenpingonline/Clash-for-fnos)。

## 定位

| 项目 | 职责 |
|---|---|
| **Clash-Core**（本仓库） | 无 UI 能力平台：业务内核 + 平台 SPI + 特权 Helper + `/api/v1` 接口 |
| **Clash-App** | 多平台外壳：统一 UI、系统对接、打包发布（Windows / Linux / fnOS / Android / macOS / iOS） |

## 设计文档

| 文档 | 内容 |
|---|---|
| [docs/00-总览与路线图.md](docs/00-总览与路线图.md) | 两个项目的关系、现有三仓库源码去向、五条设计原则、Phase 0–7 路线图 |
| [docs/01-Clash-Core-设计文档.md](docs/01-Clash-Core-设计文档.md) | 核心平台完整设计：14 个业务模块、平台 SPI、特权执行层、API v1、各平台技术路线 |
| [docs/02-Clash-App-设计文档.md](docs/02-Clash-App-设计文档.md) | 多平台外壳与平台特化设计：共享 SPA、各端壳、职责边界、打包 |
| [docs/03-UI统一样式保障方案.md](docs/03-UI统一样式保障方案.md) | 所有平台统一样式的四道闸门：唯一 UI 源、引擎统一、样式契约、双引擎视觉回归 |

## 核心设计摘要

- **一个二进制多角色**：`clash-core serve --role=web`（普通权限，业务 API）与 `clash-core serve --role=helper`（特权，白名单系统操作）。
- **平台分支归零**：业务内核只依赖 `platform` SPI 接口，`platform/<os>/` 提供各平台实现；业务代码中不出现 `if runtime.GOOS`。
- **能力驱动**：`/api/v1/runtime` 返回 `capabilities`，前端按能力显隐功能，不按平台判断。
- **安全**：Helper 只暴露白名单端点 + 路径守卫 + token 鉴权；默认仅本机回环可达。
- **可嵌入**：桌面/服务端为子进程模型；Android / iOS 以库形态（gomobile AAR / XCFramework）嵌入。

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
