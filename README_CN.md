<div align="center">

<img src="https://raw.githubusercontent.com/woryi1/ATLR-Agent/main/landing/icon-256.png" width="96" height="96" alt="ATLR-Agent">

# ATLR-Agent

**装在单个 EXE 里的 Windows 桌面 AI Agent。会聊天，也会动手，还能按时间表自己干活；数据都留在本机。**

[![Release][release-shield]][releases] [![Downloads][downloads-shield]][releases] [![License: MIT][license-shield]][license] [![Platform][platform-shield]](#下载) [![Go][go-shield]](https://go.dev)

[下载][releases] · [演示视频](landing/atlr-demo.mp4) · [English](README.md)

</div>

> **项目状态**：这个版本已经可以正常使用。对话、文件与命令、浏览器、定时任务、轻应用、音乐与语音、备份恢复都能跑，便携版拷到 U 盘换台电脑也能直接用。功能还在继续加，接口和界面可能有变动。
>
> **素材与许可**：仓库里有一部分素材来自互联网或朋友提供，来源没有逐一登记；`MIT` 只覆盖代码，不覆盖这些素材。署名和协议说明会继续补。如果其中用了你的作品而你不希望它留在这里，联系文末地址，我会移除。
>
> 问题、素材纠错、改进都可以提 PR 或 Issue。

## 这是什么

ATLR-Agent 是一个 Windows 桌面 AI Agent。双击一个 EXE 就能用，不用装 Node、Python 或其他运行时。模型对话、工具调用、文件与浏览器操作、技能、定时任务、轻应用都在同一个窗口里，数据和密钥保存在你自己的机器上。

它和网页版 AI 的区别是能操作这台电脑：读写文件、执行命令、开浏览器、截屏，也可以按设定的时间自己启动任务。

底座是 MIT 协议的开源项目 [Octo](https://github.com/open-octo/octo-agent)，这个仓库是在它之上改出来的桌面发行版：换了发行形态，补了桌面壳，加了音乐、语音、壁纸和轻应用，也修了一些上游的问题。

## 界面

<video src="https://gitee.com/woryi2/ATLR-Agent/raw/main/landing/atlr-demo.mp4" poster="https://gitee.com/woryi2/ATLR-Agent/raw/main/landing/atlr-ui.jpg" controls width="100%"></video>

![ATLR-Agent 演示动图](landing/atlr-demo.gif)

左边是会话和功能区（新建会话 / 定时任务 / 轻应用 / 更多），中间是对话区，背景可以换成静态图片、动态壁纸或者自己的图。底部一行常驻模型名、朗读开关、缓存、上下文占用和权限模式。上面是实机录屏，没有美化。完整版带声音，可以直接打开：[landing/atlr-demo.mp4](landing/atlr-demo.mp4)。（GitHub 的 README 不支持内嵌视频，那边只会显示这段无声动图。）

## 主要能力

### 对话

- 流式对话，可以看思考过程，也可以随时收起来；推理强度可调。
- 每次工具调用画成一棵可折叠的过程树，状态和耗时都在，出了问题不用猜。
- 权限模式：可以要求它在改文件、跑命令之前先问，也可以放手让它连着做。
- 支持任意 OpenAI / Anthropic 兼容端点，按会话切换模型；每个模型可以单独设 RPM 限速、单独开关云能力。
- 会话可以置顶、归档、按项目归类；长对话会自动压缩上下文。

### 让它动手

- 文件与命令：读写、搜索、批量修改。ripgrep 已经嵌在 EXE 里，目标机器不用另装。
- 浏览器自动化：开页面、点按钮、填表单、截图，流程可以录下来重放。
- 技能：内置代码审查、PPT、图像、文档、调研等，也可以自己写一个放进去。
- MCP 服务器、子代理、跨会话记忆。
- IM 通道：挂到即时通讯里，在手机上给同一个 Agent 派活。

### 桌面端

- 定时任务：按时间表在独立会话里执行，结果随时回看。
- 轻应用：在对话里生成小工具（计数器、清单、看板），生成完就是一张能点的卡片。
- 壁纸与外观：默认是动态壁纸「超棒的开发者glavo」，也可以换成静态图或自己的图；另有主题色板和每日一句。
- 音乐播放器：哔哩哔哩在线播放，带波形；CDN 节点并发抢答，一个慢节点不会拖住整首歌。
- 语音：单条回复朗读或停止，也可以给某个会话开自动朗读，音色和语速按会话记。TTS 支持 DeepSeek、MiniMax 和任意 OpenAI 兼容端点。
- 云能力：搜索、网页抓取、文档解析、OCR、语音合成，按已配置的端点自动识别，可以全局开关，也可以按模型覆盖。
- 备份：导出加密的 `.atlrbak` 包，换机器或重装后恢复。
- 便携：`Data/` 就在 EXE 旁边，整个文件夹拷到 U 盘就能带走。

## 下载

从[最新版本][releases]任选其一：

| 文件 | 说明 |
| --- | --- |
| `ATLR-Agent.exe` | 便携单 EXE，双击即用，`Data/` 创建在它旁边。 |
| `ATLR-Agent-Setup-<version>.exe` | 按用户安装，不需要管理员权限，写入开始菜单并带卸载；卸载会保留 `Data/`。 |

两个文件旁都发布 SHA-256。安装包没有做代码签名，首次运行 Windows SmartScreen 可能会拦一下，选「仍要运行」即可。

## 从源码构建

需要 Go 1.25+、Node 22（构建 Web UI），做安装包还需要 Inno Setup 6。

```bash
make build                                  # CLI：./octo（只用于编译验证）
scripts/build-desktop-windows.ps1           # 便携单 EXE -> dist/portable/
scripts/build-setup-windows.ps1             # 安装包(SET) -> dist/portable/
```

不要手写 `go build`：漏掉 `-H windowsgui` 会弹出黑控制台，漏掉 `-tags embedrg` 会让目标机器上的搜索报错。构建脚本处理了这些，结束时会自检 PE 子系统和品牌标识。

## 数据布局

`Data/` 分为 `User/`、`Records/`、`Tools/`、`Work/`、`Cache/`，该备份什么、能删什么，看文件夹名就知道。设置 → 数据管理 可以导出加密备份并随时恢复。

## 已知问题

- 只在 Windows 上构建和测试。`packaging/` 与 `scripts/` 下的 macOS、Linux 打包是参考实现，本仓库不构建也不验证，需要的话自行适配。
- 设置 → 关于 里仍保留上游 Octo 的版本说明，这是来源标注，不是遗漏。
- 部分素材来源没有逐一标注，见下面一节。
- 功能还在加，接口和界面可能变动。

## 关于素材来源

- **美术素材**：壁纸、插图、启动动画的部分画面、演示视频里的素材，来源包括互联网、朋友提供和上游项目改编。没有做完整的来源台账，有些已经说不清最初出处。
- **音乐与歌词**：通过哔哩哔哩公开接口在线获取，版权属于哔哩哔哩及相应权利人。本项目只做本机播放和临时缓存，不上传、不分发、不转售。
- **第三方代码与图标**：见 `go.mod`、`web/package.json` 和 `NOTICE.md`，各自遵循自身许可。
- **动态壁纸**：素材来自 glavo，见下面的致谢。
- **MIT 覆盖范围**：`LICENSE.txt` 只覆盖代码，不覆盖上述素材。

发现自己的作品被用在这里而没有署名，可以直接联系我或者提 Issue，我会补署名或移除。

## 特别感谢

内置动态壁纸「超棒的开发者glavo」的素材来自 **glavo**，他是 [HMCL](https://github.com/HMCL-dev/HMCL)（Hello Minecraft! Launcher）的作者，也是一位很棒的开发者。HMCL 很好用，推荐大家试试：<https://github.com/HMCL-dev/HMCL>。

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
