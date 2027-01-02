<div align="center">

<img src="resources/icon.png" width="128" alt="desktop-agent" />

# desktop-agent

**桌面端 AI 助手 — 原生 UI，无 WebView，纯 Go**

[![Go](https://img.shields.io/github/go-mod/go-version/minhyannv/desktop-agent?logo=go&logoColor=white)](go.mod)
[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg)](LICENSE)
[![Platform](https://img.shields.io/badge/platform-Windows%20%7C%20macOS%20%7C%20Linux-blue)](docs/releasing.md)
[![CI](https://github.com/minhyannv/desktop-agent/actions/workflows/ci.yml/badge.svg)](https://github.com/minhyannv/desktop-agent/actions/workflows/ci.yml)

一站式代理工作台：agent loop、工具调用、权限控制、hooks、计划（todo）、子代理、Skill、上下文压缩、跨会话记忆、错误恢复、定时任务、MCP 插件与桌面集成。

[English](README.en.md) | 简体中文

</div>

---

<!-- 界面截图：截取对话页、设置页、子代理/插件页各一张，放到 resources/screenshots/ 后取消注释即可
<p align="center">
  <img src="resources/screenshots/chat.png" alt="对话界面" width="800" />
</p>
-->

## 特性

- **原生 UI 流式对话** — 纯 Go 绘制（`mygo` + `onevra`，无 WebView、无 cgo）。模型输出逐块实时渲染，工具调用之间的多段文本全部保留；流式失败自动重试且不留半截文本，端点不支持流式时降级为普通请求。
- **完整代理能力** — 27 个内置工具（文件与执行、产物、技能与记忆、协作与上下文、网络、定时任务），同一轮多个工具调用并发执行、结果按原顺序回填；MCP 支持 stdio / sse / http，动态注册为 `mcp__{server}__{tool}`。清单见 [内置工具](docs/tools.md)。
- **会话与持久化** — 多工作区各自维护任务列表，同一工作区可同时运行多个会话；对话历史（含失败回合、工具步骤、计划快照、思考与引导）整体落盘，重启恢复；支持导出 Markdown、图片多模态输入（最多 8 张，单张 ≤10MB）。
- **产物版本管理** — 模型可把文本或工作区文件按会话保存为产物，同名自动递增版本、保留历史，存放在数据目录 `artifacts/` 下而不污染工作区；单版本上限 10MB，删除不可恢复。
- **上下文压缩与错误恢复** — 逼近上下文上限时按四层流水线压缩（大结果落盘、裁剪、占位替换、LLM 摘要兜底）；瞬时错误指数退避重试，`max_tokens` 截断自动升级上限并限次续写。
- **记忆与人格** — 纯文件 Markdown：跨会话记忆 `.memory/MEMORY.md`（上限 8KB）与人格 `SOUL.md`（上限 4KB），可在界面直接编辑，每回合注入主 Agent 系统提示。
- **Skill 与技能插件** — 严格按 agentskills.io 规范解析 `SKILL.md`，内置 `skill-creator`（`go:embed` 打包，只读挂载）；插件只包含技能，支持官方与自定义市场（本地目录、GitHub `owner/repo`、http(s) Git），安装/更新采用暂存替换与失败回滚。详见 [插件文档](docs/plugins.md)。
- **具名子代理** — 用户自定义子代理，可用工具、技能、MCP 服务器全部显式勾选、默认零权限；模型可跟随默认或单独指定；不可递归，全局停用项不可选且运行时不加载。
- **定时任务** — 周期（5 字段 cron）与一次性任务，创建时显式绑定工作区；支持执行准入、重叠跳过、超时与运行历史；定时任务及其派生的子代理无人值守，需审批的工具自动拒绝。
- **权限与 Hook** — 三层审批：不可配置的硬拒绝 + 工具审批（每次 / 本会话 / 无需审批）+ 越界审批；内置安全 hook 固定先行，用户脚本 hook 覆盖 8 类生命周期事件，协议见 [Hooks 指南](docs/hooks.md)。
- **多模型与 Provider** — 按 Provider 分组管理模型，支持 OpenAI Chat Completions / Responses、Anthropic Messages 与 Azure OpenAI；API Key 由系统钥匙串托管（不可用时回退 0600 私有文件），支持会话级模型切换、默认子代理模型与模型健康状态。
- **桌面集成** — 单实例锁与托盘常驻、全局快捷键唤起快速提问、系统通知、主题跟随系统、跟随系统界面语言（简体中文 / English）、配置与数据备份（自动剔除密钥）、多工作区管理（路径经符号链接/junction 校验；Git 工作区可为任务创建独立 worktree 隔离，合并前确认并自动提交未提交改动）。

## 安装

**下载安装包**（普通用户）

从 [GitHub Releases](https://github.com/minhyannv/desktop-agent/releases) 获取对应平台产物：Windows 安装器、macOS 磁盘镜像、Linux 压缩包与 `.deb` / `.rpm` / Arch `PKGBUILD`。产物清单、签名与首次分发注意事项见 [构建、分发与签名](docs/releasing.md)。

> Releases 暂无对应平台产物时，请按下方从源码运行或构建。

**从源码运行**（开发者）

需要 [Go 1.27.4+](https://go.dev/dl/) 与 [MyGo](https://github.com/egoist/mygo) CLI v0.9.0（与 `go.mod` 保持一致）。不需要 Node/Bun，不需要 WebView，也不需要 cgo / C 编译器。

```sh
# 安装 MyGo CLI（之后可直接使用 mygo 命令；也可用 go run github.com/egoist/mygo/cmd/mygo@v0.9.0 <command> 代替）
go install github.com/egoist/mygo/cmd/mygo@v0.9.0

git clone https://github.com/minhyannv/desktop-agent.git
cd desktop-agent
mygo dev
```

`mygo dev` 编译并启动开发版（窗口标题带 `Dev` 后缀，包标识 `io.github.minhyannv.desktop-agent.dev`，数据与正式版隔离），修改 Go 代码、配置、图标或资源后自动重新编译并重启。首次启动不预置任何 Provider、模型或 MCP 服务器，会自动打开设置页：选择服务商并点「+ 添加 Provider」，填写模型名称、模型 ID、API 地址与 Key 后保存即可对话。

正式版构建命令 `mygo build`、多平台参数、版本号注入与签名公证见 [构建、分发与签名](docs/releasing.md)。

## 文档

| 文档 | 内容 |
|------|------|
| [配置参考](docs/configuration.md) | `config.json` 字段：模型、权限审批、SMTP、联网搜索、时区、敏感词、MCP、子代理与开关 |
| [内置工具](docs/tools.md) | 27 个内置工具的分组、用途与可用范围（主 Agent / 定时任务 / 子代理） |
| [Hooks 指南](docs/hooks.md) | 用户脚本 hook 的配置、8 类事件、stdin/stdout 协议与返回语义 |
| [插件与子代理](docs/plugins.md) | 技能插件包格式、插件市场来源、具名子代理配置与安全边界 |
| [架构与目录职责](docs/architecture.md) | 分层架构、关键设计、各目录职责 |
| [数据与安全](docs/security.md) | 数据目录布局、原子落盘、路径校验、网络外发约束等安全边界 |
| [构建、分发与签名](docs/releasing.md) | 多平台打包产物、版本号注入、macOS Developer ID 签名与公证、Windows 代码签名 |
| [贡献指南](CONTRIBUTING.md) | 开发环境、测试与检查命令、提交规范、PR 流程 |
| [安全策略](SECURITY.md) | 漏洞报告方式与支持范围 |
| [AGENTS.md](AGENTS.md) | 给 AI 编码代理的工程约束与架构边界 |

## 开发

```sh
go test ./...
CGO_ENABLED=0 go test ./...
go vet ./...
mygo vet .
```

`mygo vet` 检查原生 UI 的构建期生命周期与 goroutine 捕获等问题。修改前端 UI 前请先阅读 `.agents/skills/mygo-maintenance/SKILL.md`；更完整的开发约定、提交规范与已知限制见 [贡献指南](CONTRIBUTING.md)。

## 许可与致谢

本项目以 [MIT](LICENSE) 许可发布，版权归 desktop-agent Authors 所有。

- 界面与打包依赖 [MyGo](https://github.com/egoist/mygo) 及其配套的 [onevra](https://github.com/oneo-me/onevra)。
- 敏感词词库来自 [go-swd](https://github.com/kirklin/go-swd)，MCP 客户端基于 [MCP Go SDK](https://github.com/modelcontextprotocol/go-sdk)，其余依赖见 `go.mod`。
- 内置的 `skill-creator` 技能来自 [anthropics/skills](https://github.com/anthropics/skills)，以 Apache-2.0 许可使用，许可全文见 `resources/skills/skill-creator/LICENSE.txt`。
