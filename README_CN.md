<div align="center">

![ATLR-Agent](landing/og-image.png)

# ATLR-Agent

**轻量、快速的 Windows 桌面 AI Agent —— 单个 EXE、免安装、数据全部留在本机。**

[![Release][release-shield]][releases] [![Downloads][downloads-shield]][releases] [![License: MIT][license-shield]][license] [![Platform][platform-shield]](#下载) [![Go][go-shield]](https://go.dev)

**[官网](https://octo-agent.dev)** · [发布页][releases] · [English](README.md)

</div>

> **声明**：本项目在开发过程中大量使用 AI 辅助。内置的美术素材与音乐版权归原作者所有（音乐来自哔哩哔哩），详见 [NOTICE.md](NOTICE.md)。
>
> **平台支持**：仅 Windows —— 便携单 EXE 与按用户安装的安装包。`packaging/` 与 `scripts/` 下的 macOS / Linux 打包仅作参考保留，本仓库不构建也不测试，如有需要请自行适配。

## 一眼认识这个 Agent

![ATLR-Agent 界面](landing/octo-intro-poster.jpg)

上游 Octo Agent 的全部能力 —— TUI、CLI、Web UI、技能、MCP 服务器、子代理、记忆、**浏览器自动化**、IM 通道 —— 外加本构建独有的：哔哩哔哩音乐播放器与加密数据备份/恢复。

- **单个自包含 EXE**（Windows x64）—— 无需 Node / Python / Ruby，首次运行会在旁边创建 `Data/`。
- **原生桌面壳**（Wails）：Web UI 已内置打包，ripgrep 已嵌入，干净的电脑什么都不用再装。
- **自带模型接入**：兼容任意 OpenAI / Anthropic 协议端点，服务器和数据都在你自己的机器上。

## 下载

从[最新版本][releases]任选其一：

| 文件 | 说明 |
| --- | --- |
| `ATLR-Agent.exe` | 便携单 EXE，双击即用，`Data/` 创建在旁。 |
| `ATLR-Agent-Setup-<version>.exe` | 按用户安装（无需管理员权限），写入开始菜单并可卸载；卸载保留 `Data/`。 |

两个文件旁均发布 SHA-256。安装包未做代码签名，首次运行 Windows SmartScreen 可能弹出提示。

## 本构建额外做了什么

- **云能力工具**：DeepSeek 的搜索、网页抓取、文档解析与 OCR，以及语音合成（DeepSeek、MiniMax、任意 OpenAI 兼容端点），按你已经配好的端点自动识别，不需要逐家勾选。每项能力可全局开关，也可按模型单独覆盖——本地模型关掉 OCR，云上模型仍然开着。
- **聊天里直接用语音**：单条回复可朗读/停止，也可只给当前会话打开自动朗读；音色按会话记，不用改默认。默认音色、格式、流式与试听在 设置 → 云能力。
- **B 站播放器抗卡顿**：CDN 候选改为并发抢答而不是按顺序重试，302 重定向单独处理，后台补缓存延后到播放稳定之后，不再被一个慢节点拖住整首歌。
- **桌面壳稳定性**：从托盘恢复时的重绘与探针修复，减少黑屏与窗口状态错乱。

## 从源码构建

需要 Go 1.25+、Node 22（构建 Web UI），安装包装机需要 Inno Setup 6。

```bash
make build                                  # CLI：./octo
scripts/build-desktop-windows.ps1           # 便携单 EXE -> dist/portable/
scripts/build-setup-windows.ps1             # 安装包(SET) -> dist/portable/
```

## 数据布局

`Data/` 分为 `User/`、`Records/`、`Tools/`、`Work/`、`Cache/`，"该备份什么、能删什么"直接是文件夹名。设置 → 数据管理 可导出加密的 `.atlrbak` 备份包并随时恢复。

## 上游与许可

基于 MIT 许可的 [Octo](https://github.com/open-octo/octo-agent) 重新构建。本仓库代码为 MIT（见 [LICENSE.txt](LICENSE.txt)）；内置美术、开机动画素材与音乐/歌词**不属于** MIT —— 版权归各自所有者，署名见 [NOTICE.md](NOTICE.md)。

## 联系

哔哩哔哩：[woryi](https://space.bilibili.com/3493283561095240)（优先私信）· 邮箱：13243355121@163.com

[releases]: https://github.com/woryi1/ATLR-Agent/releases/latest
[license]: LICENSE.txt
[release-shield]: https://img.shields.io/github/v/release/woryi1/ATLR-Agent?color=2ea043&label=release
[downloads-shield]: https://img.shields.io/github/downloads/woryi1/ATLR-Agent/total?label=downloads
[license-shield]: https://img.shields.io/badge/license-MIT-6082d0
[platform-shield]: https://img.shields.io/badge/platform-Windows%20x64-0078d7
[go-shield]: https://img.shields.io/badge/Go-1.25%2B-00add8
