# 声明、来源与致谢 / Notice & Attribution

ATLR-Agent · 维护者：**woryi** · 许可：**MIT**

---

## 0. 当前状态（先看这里）

本版本已经可以正常使用：日常使用、便携使用都没有问题，功能仍在持续更新。

还有两处在补：

1. **素材来源没有逐一登记。** 壁纸、插图、启动动画的部分画面、演示视频里的素材，来源包括互联网、朋友提供、以及从上游项目改编；有些已经说不清最初出处，本节只能给出范围，给不出完整清单。
2. **MIT 的标注不完整。** `LICENSE.txt` 的 MIT 覆盖代码，但仓库里并非每一处素材都标了「不属于 MIT」。这一点会逐步补全。

署名与协议说明会一项项补齐。如果你是权利人且不希望某素材出现在这里，请联系第 6 节，我会直接移除。问题、纠错、改进都欢迎提 PR / Issue。

---

## 1. 项目来源与许可

- 本项目基于开源项目 **Octo**（[open-octo/octo-agent](https://github.com/open-octo/octo-agent)）二次开发，遵循 **MIT** 协议。
  - 上游著作权：`Copyright (c) 2026 Leihb (roy)`
  - 本仓库的修改与新增部分：`Copyright (c) 2026 woryi`
- 完整许可条款见 [`LICENSE.txt`](LICENSE.txt)。**MIT 只覆盖代码本身**；第 4 节列出的第三方素材不在 MIT 范围内。

## 2. 关于 AI 辅助开发

本项目的开发过程中**大量使用了 AI 编程助手**（代码生成与重构、界面实现、文档整理、问题排查、测试编写）。

- 所有 AI 产出都经过人工复核、编译与实机运行验证。
- 但 AI 参与不等于没有缺陷，仍可能存在错误、遗漏或不安全的实现。
- 使用前请自行评估风险；生产环境请先做完整测试。

## 3. 上游与社区

感谢以下项目与社区的工作，本项目站在它们之上：

- **Octo / octo-agent** 及其贡献者 —— 本项目的代码基础。
- **dsh-startup-screen** —— 启动动画运行时由其改编而来，著作权归原作者，授权以该项目为准。
- **glavo** —— [HMCL](https://github.com/HMCL-dev/HMCL) 的作者，内置动态壁纸「超棒的开发者glavo」的素材由他提供。很棒的开发者，HMCL 很好用，推荐大家使用。
- **Lucide**、**Ant Design Icons** 等开源图标集 —— 界面图标来源，各遵循其自身许可。
- 以及 `go.mod`、`web/package.json` 中列出的全部开源依赖。

## 4. 素材与第三方资源声明

以下内容**并非本项目原创**，本项目不主张其著作权：

| 内容 | 说明 |
|---|---|
| 界面背景图（绽放 / 神秘 / 花野） | 部分来源于互联网，部分由用户提供的图片转换而来，仅作界面演示；**来源未逐一登记** |
| 启动动画、加载动画素材 | 改编自上游项目或用户提供的素材 |
| 演示视频（`landing/atlr-demo.mp4`、Super 解锁动画等） | 由用户提供的素材转码制作，版权归原权利人 |
| 界面插图、示例配图 | 用户提供或来源于网络，仅作演示 |
| 动态壁纸「超棒的开发者glavo」（`backgrounds/sakura-1080p.mp4`） | **素材来自 glavo**（HMCL 作者），作为默认壁纸内置；版权归其所有，如作者要求会立即移除 |
| 应用图标（`cmd/octo-desktop/build/windows/icon.ico`） | 用户提供，非本项目原创 |
| **音乐与歌词** | **全部来自哔哩哔哩（Bilibili）**，见下条 |

由于项目加急，**上述素材的原始链接与作者大多没有留下记录**。这里给出的是范围而不是清单：这是本项目目前最大的合规缺口，会在后续版本里逐步补全；在此之前，任何权利人提出移除要求都会立即执行。

关于音乐：

- 音乐播放功能通过哔哩哔哩公开接口获取音频与歌词，**版权归哔哩哔哩及相应权利人所有**。
- 本项目只做**个人在线播放与本地临时缓存**，不上传、不分发、不转售、不主张任何音乐或歌词权利。
- 本项目与哔哩哔哩官方无隶属关系；使用时请遵守其服务条款。

如果你是上述任一素材的权利人，且不希望它出现在本项目中，请通过第 6 节联系我，我会尽快移除。

## 5. 使用与免责

- 本软件按 MIT 协议「**原样**」提供，不附带任何明示或暗示的担保。
- 请遵守你所在地区的法律法规以及所使用的第三方平台（哔哩哔哩、模型服务商等）的服务条款。
- 请勿将本项目用于侵权、绕过付费、规避版权保护或其他违法用途。
- 本项目与哔哩哔哩、DeepSeek、Octo 官方均无隶属或背书关系。

## 6. 联系方式

- **哔哩哔哩：woryi**（推荐私信，回复最快）
- 邮箱：**13243355121@163.com**
- 问题反馈、素材下架、合作意向都走以上渠道。

---

## English summary

ATLR-Agent is a rebuild of the MIT-licensed **Octo** project, maintained by **woryi**. It is developed with heavy **AI assistance**; every AI-produced change is reviewed and tested by a human, but no warranty is given.

This build is ready to use; features are still being added. Two gaps remain: asset provenance was never logged item by item, and the MIT notice is not repeated on every asset. Some bundled art (wallpapers, startup animation, the demo video, the app icon) comes from the internet or from user-supplied material and remains the property of its authors; **many original sources are no longer traceable**. Music and lyrics are streamed from **Bilibili** and belong to Bilibili and the respective rights holders; this project only plays them locally and claims no ownership.

Attribution and license notes will be filled in step by step. PRs and Issues are welcome. If you own any bundled asset and want it removed, contact **woryi on Bilibili (preferred)** or by email at **13243355121@163.com** and it will be taken down.
