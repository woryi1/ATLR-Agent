<div align="center">

![ATLR-Agent 界面](landing/atlr-ui.jpg)

# ATLR-Agent

**一只装在单个 EXE 里的 Windows 桌面 AI Agent：能聊天、能动手、能自己排班干活，数据全留在本机。**

[![Release][release-shield]][releases] [![Downloads][downloads-shield]][releases] [![License: MIT][license-shield]][license] [![Platform][platform-shield]](#下载) [![Go][go-shield]](https://go.dev)

[演示视频](landing/atlr-demo.mp4) · [发布页][releases] · [English](README.md)

</div>

> **关于素材与许可（请先读这一段）**
>
> 这个项目是在赶工中做出来的。仓库里相当一部分素材——壁纸、插图、启动动画、演示视频、音乐与歌词——**来自互联网或由朋友提供**，加急之下**没能逐一标明来源**，`MIT` 协议也**没有把每一处都标注清楚**。这不是想蒙混，是确实还没做完。
>
> 后续会逐步补齐来源、署名与协议说明。**目前仍在赶工，协议与声明会持续完善。**
>
> 如果你是某个素材的权利人，不希望它出现在这里，请联系 [文末的联系方式](#联系)，我会尽快下架，不需要任何理由。
>
> 各种问题、改进、素材纠错**随便提 PR / Issue**，不用客气。希望大家用得开心。

## 这是什么

ATLR-Agent 是一个 Windows 桌面 AI Agent。双击一个 EXE 就能用，不需要装 Node、Python 或运行时；它把模型对话、工具调用、文件与浏览器操作、技能、定时任务、轻应用全都收在一个窗口里，数据和密钥都在你自己的机器上。

和「浏览器开一个网页版 AI」最大的区别是：它**能真的去操作这台电脑**——读写文件、跑命令、开浏览器、截屏、按时间自己启动任务，而不是只会回你一段话。

它不是从零写的。底座是 MIT 协议的开源项目 [Octo](https://github.com/open-octo/octo-agent)，这个仓库是在它之上做了大量改造的桌面发行版：换掉了发行形态、补了桌面壳、加了音乐与语音、加了壁纸和轻应用，也修了一堆上游没有的坑。

## 界面

左边是会话与功能区（**新建会话 / 定时任务 / 轻应用 / 更多**），中间是对话区，整块背景可以换成静态或动态壁纸，底部一行常驻模型名、朗读开关、缓存、上下文占用和权限模式。上面这张图和仓库里的 [演示视频](landing/atlr-demo.mp4) 都是实机录的，没有做界面美化。

## 主要能力

### 对话本身

- **流式对话 + 思考过程**：推理强度可调，思考轨迹可以随时收起来。
- **工具调用过程树**：每一次工具调用画成可折叠的树，成功/失败、耗时都看得见，出问题不用猜它干了什么。
- **权限模式**：可以要求它在改文件、跑命令之前先问你，也可以放手让它连着做。
- **多模型、多端点**：任意 OpenAI / Anthropic 兼容端点都能接，模型可以按会话切；每个模型可单独设 **RPM 限速**，也能单独开关云能力。
- **会话管理**：置顶、归档、按项目归类；长对话会自动压缩上下文，不会聊到一半炸掉。

### 让它动手

- **文件与命令**：读写、搜索、批量改，内置 ripgrep（已嵌进 EXE），干净机器不用再装 grep。
- **浏览器自动化**：开页面、点按钮、填表单、截图，可以录成可回放的流程。
- **技能（Skills）**：内置一批技能（代码审查、PPT、图像、文档、调研等），也可以自己写一个丢进去。
- **MCP 服务器**：接外部工具，按需启用。
- **子代理与专家**：把复杂任务拆开并行跑，各自带上下文。
- **记忆**：跨会话记住你的偏好和项目背景，不用每次重新交代。
- **IM 通道**：可以挂到即时通讯里，在手机上给同一个 Agent 派活。

### 桌面端独有的

- **定时任务**：让它按时间表自己干活，比如每天早上整理一次文件、定时抓一次数据；任务会在独立会话里跑，结果可直接回看。
- **轻应用**：在对话里让它给你生一个小工具（计数器、清单、看板），生成完就是一个能点的卡片，不用另开项目。
- **壁纸与外观**：默认就是动态壁纸「超棒的开发者glavo」（素材来自 glavo），也可以换成静态壁纸或自己的图；主题色板、每日一句一并奉上，聊天区可以完全变成自己喜欢的样子。
- **音乐播放器**：内置哔哩哔哩播放，带波形可视化；CDN 节点并发抢答，一个慢节点不会把整首歌拖住。
- **语音**：单条回复朗读 / 停止，也可以给某个会话开自动朗读；音色、语速按会话记。TTS 支持 DeepSeek、MiniMax 和任意 OpenAI 兼容端点。
- **云能力**：搜索、网页抓取、文档解析、OCR、语音合成，按你已配置的端点自动识别，能全局开关也能按模型覆盖。
- **数据备份**：导出一个加密的 `.atlrbak` 包，换机器或重装后一键恢复。
- **便携布局**：`Data/` 就在 EXE 旁边，整个文件夹拷到 U 盘就能带走，不写注册表之外的任何角落。

## 下载

从[最新版本][releases]任选其一：

| 文件 | 说明 |
| --- | --- |
| `ATLR-Agent.exe` | 便携单 EXE，双击即用，`Data/` 创建在它旁边。 |
| `ATLR-Agent-Setup-<version>.exe` | 按用户安装（无需管理员权限），写入开始菜单并可卸载；卸载会保留 `Data/`。 |

两个文件旁都发布 SHA-256。安装包没有做代码签名，首次运行 Windows SmartScreen 可能会拦一下，选「仍要运行」即可。

## 从源码构建

需要 Go 1.25+、Node 22（构建 Web UI），做安装包还需要 Inno Setup 6。

```bash
make build                                  # CLI：./octo（仅用于编译验证）
scripts/build-desktop-windows.ps1           # 便携单 EXE -> dist/portable/
scripts/build-setup-windows.ps1             # 安装包(SET) -> dist/portable/
```

不要手写 `go build`：漏掉 `-H windowsgui` 会弹出黑控制台，漏掉 `-tags embedrg` 会让目标机器上的搜索直接报错。构建脚本已经处理了这些，也会在结束后自检 PE 子系统与品牌标识。

## 数据布局

`Data/` 分为 `User/`、`Records/`、`Tools/`、`Work/`、`Cache/`——「该备份什么、能删什么」直接就是文件夹名。设置 → 数据管理 可以导出加密备份并随时恢复。

## 已知问题

- **仅 Windows 测试过**。`packaging/` 与 `scripts/` 下的 macOS / Linux 打包是参考实现，本仓库不构建也不验证，需要的话请自行适配。
- 界面里仍有少量地方写着上游的名字（比如设置 → 关于里的版本说明），属于有意保留的来源标注。
- 部分素材来源未逐一标注，见文首声明。
- 项目仍在快速迭代，接口和行为可能变。

## 关于素材来源（重要）

写在这里是为了不藏着：

- **美术素材**：壁纸、插图、启动动画的部分帧、演示视频里的素材，来源包括互联网、朋友提供、以及从上游项目改编。加急期间没有做完整的来源台账，**很多已经说不清最初出处**。
- **音乐与歌词**：全部通过哔哩哔哩公开接口在线获取，版权属于哔哩哔哩及相应权利人，本项目只做本机播放与临时缓存，不上传、不分发、不转售。
- **第三方代码与图标**：见 `go.mod`、`web/package.json` 与 `NOTICE.md`，各自遵循其自身许可。
- **动态壁纸「超棒的开发者glavo」**：素材来自 **glavo**，见下面的特别感谢。
- **MIT 覆盖范围**：`LICENSE.txt` 的 MIT **只覆盖代码**，不覆盖上述素材。这一点在文档里写得还不够细，会继续补。

如果你发现自己的作品被用在了这里而没有署名，请直接联系我或提 Issue，我会补署名或直接移除。

## 特别感谢

**glavo** —— [HMCL](https://github.com/HMCL-dev/HMCL)（Hello Minecraft! Launcher）的作者。内置动态壁纸「超棒的开发者glavo」的素材就来自他。他是一位非常棒的开发者，HMCL 真的很好用，**强烈推荐大家去用**：<https://github.com/HMCL-dev/HMCL>。

如果这张壁纸帮这个项目加了点分，功劳是他的；如果哪天他希望它从仓库里消失，我也会立刻照办。

## 上游与许可

基于 MIT 许可的 [Octo](https://github.com/open-octo/octo-agent) 二次开发。上游著作权 `Copyright (c) 2026 Leihb (roy)`，本仓库的修改与新增 `Copyright (c) 2026 woryi`。完整条款见 [LICENSE.txt](LICENSE.txt)，素材与 AI 辅助开发的说明见 [NOTICE.md](NOTICE.md)。

## 联系

- 哔哩哔哩：[woryi](https://space.bilibili.com/3493283561095240)（优先私信，回复最快）
- 邮箱：13243355121@163.com
- Issue / PR：两个仓库都收，[GitHub](https://github.com/woryi1/ATLR-Agent) 或 [Gitee](https://gitee.com/woryi2/ATLR-Agent)

[releases]: https://github.com/woryi1/ATLR-Agent/releases/latest
[license]: LICENSE.txt
[release-shield]: https://img.shields.io/github/v/release/woryi1/ATLR-Agent?color=2ea043&label=release
[downloads-shield]: https://img.shields.io/github/downloads/woryi1/ATLR-Agent/total?label=downloads
[license-shield]: https://img.shields.io/badge/license-MIT-6082d0
[platform-shield]: https://img.shields.io/badge/platform-Windows%20x64-0078d7
[go-shield]: https://img.shields.io/badge/Go-1.25%2B-00add8
