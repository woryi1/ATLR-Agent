<div align="center">

<img src="https://raw.githubusercontent.com/woryi1/ATLR-Agent/main/landing/icon-256.png" width="96" height="96" alt="ATLR-Agent">

# ATLR-Agent

**A Windows desktop AI agent in one EXE. It chats, it does things, and it can work on a schedule; your data stays on your machine.**

[![Release][release-shield]][releases] [![Downloads][downloads-shield]][releases] [![License: MIT][license-shield]][license] [![Platform][platform-shield]](#download) [![Go][go-shield]](https://go.dev)

[Download][releases] · [Demo video](landing/atlr-demo.mp4) · [简体中文](README_CN.md)

</div>

> **Status:** this build is usable as it stands. Chat, files and shell, browser automation, scheduled tasks, light apps, music, voice, and backup/restore all work, and the portable EXE runs from a USB stick on another machine. Features are still being added, so APIs and UI may change.
>
> **Assets and license:** some of the artwork comes from the internet or from friends and was not itemised source by source; `MIT` covers the code only, not those assets. Attribution and license notes will keep being filled in. If your work is used here and you would rather it were not, contact the address at the bottom and it will be removed.
>
> Bug reports, fixes and asset corrections are welcome as PRs or Issues.

## What this is

ATLR-Agent is a Windows desktop AI agent. Double-click one EXE and it runs; no Node, no Python, no other runtime. Model chat, tool use, file and browser control, skills, scheduled tasks and light apps all live in the same window, and your data and API keys stay on your own machine.

What separates it from an AI in a browser tab is that it operates the computer: reading and writing files, running commands, driving a browser, taking screenshots, and starting jobs on a schedule.

The base is the MIT-licensed [Octo](https://github.com/open-octo/octo-agent). This repository is a desktop distribution built on it: a different release shape, a native desktop shell, music and voice, wallpapers and light apps, plus a number of upstream issues fixed along the way.

## The interface

<video src="https://gitee.com/woryi2/ATLR-Agent/raw/main/landing/atlr-demo.mp4" poster="https://gitee.com/woryi2/ATLR-Agent/raw/main/landing/atlr-ui.jpg" controls width="100%"></video>

![ATLR-Agent demo](landing/atlr-demo.gif)

Sessions and entry points on the left (new chat / scheduled tasks / light apps / more), the conversation in the middle, and a background you can switch between a still image, the animated wallpaper or your own picture. The bottom row keeps the model, read-aloud toggle, cache, context usage and permission mode visible. Recorded on a real machine, no touch-ups. The full version has sound: [landing/atlr-demo.mp4](landing/atlr-demo.mp4). (GitHub does not allow embedded video in READMEs, so only the silent clip above renders there.)

## What it does

### Chat

- Streaming replies with a visible reasoning trace, collapsible, at an adjustable effort level.
- Each turn's tool calls render as a collapsible tree with status and timing, so you can see what happened rather than guess.
- Permission modes: ask before editing files or running commands, or let it work unattended.
- Any OpenAI- or Anthropic-compatible endpoint, switchable per chat; per-model RPM limits and per-model capability switches.
- Sessions can be pinned, archived or grouped by project; long chats compact their own context.

### Doing things

- Files and shell: read, write, search, bulk edit. ripgrep is embedded in the EXE, so nothing needs installing on the target machine.
- Browser automation: open pages, click, fill forms, screenshot, record a flow and replay it.
- Skills: code review, slides, images, documents, research and more, plus your own.
- MCP servers, sub-agents and memory across sessions.
- IM channels, so you can hand work to the same agent from your phone.

### Desktop-only

- Scheduled tasks run on a timetable in their own session, with results you can read afterwards.
- Light apps: ask for a small tool (counter, checklist, board) and it comes back as a clickable card.
- Wallpapers: the default is the animated "glavo" wallpaper; you can switch to a still image or your own. Theme palettes and a daily quote are included.
- Music player: Bilibili playback with a waveform; CDN candidates are raced instead of retried in order, so one slow node cannot stall a track.
- Voice: read one reply aloud or stop it, or enable auto-read for a chat, with voice and speed remembered per chat. TTS works with DeepSeek, MiniMax and any OpenAI-compatible endpoint.
- Cloud tools: search, page fetch, document parsing, OCR and speech synthesis, auto-detected from your endpoints, switchable globally or per model.
- Backup: export an encrypted `.atlrbak` package and restore it on another machine.
- Portable: `Data/` sits next to the EXE, so the whole folder can travel on a USB stick.

## Download

Grab either file from the [latest release][releases]:

| File | What it is |
| --- | --- |
| `ATLR-Agent.exe` | Portable single EXE. Double-click and use; `Data/` is created beside it. |
| `ATLR-Agent-Setup-<version>.exe` | Per-user install, no admin rights; adds a Start-menu entry and an uninstaller, and keeps `Data/` when uninstalled. |

SHA-256 files are published next to both. The installer is not code-signed, so Windows SmartScreen may warn on first run; choose "Run anyway".

## Build from source

Requires Go 1.25+, Node 22 (for the web UI) and, for the installer only, Inno Setup 6.

```bash
make build                                  # CLI: ./octo (compile check only)
scripts/build-desktop-windows.ps1           # portable single EXE -> dist/portable/
scripts/build-setup-windows.ps1             # installer (SET)  -> dist/portable/
```

Do not hand-roll `go build`: without `-H windowsgui` you get a console window, and without `-tags embedrg` search breaks on the target machine. The scripts handle both and verify the PE subsystem and brand markers afterwards.

## Data layout

`Data/` is split into `User/`, `Records/`, `Tools/`, `Work/` and `Cache/`, so what to back up and what is safe to delete is obvious from the folder names. Settings → Data management exports an encrypted backup you can restore later.

## Known issues

- Built and tested on Windows only. The macOS and Linux packaging under `packaging/` and `scripts/` is reference material; it is not built or verified here.
- Settings → About still credits the upstream Octo version. That is a provenance note, not an oversight.
- Some asset sources are not itemised; see below.
- Features are still being added, so APIs and UI may change.

## Asset provenance

- **Artwork**: wallpapers, illustrations, parts of the boot animation and the demo video come from the internet, from friends, or are adapted from upstream. No complete source ledger was kept, and some origins can no longer be traced.
- **Music and lyrics**: fetched online through Bilibili's public endpoints; copyright stays with Bilibili and the respective rights holders. This project plays them locally and caches temporarily only — nothing is uploaded, redistributed or resold.
- **Third-party code and icons**: see `go.mod`, `web/package.json` and `NOTICE.md`; each keeps its own license.
- **The animated wallpaper**: artwork by glavo; see the note below.
- **What MIT covers**: `LICENSE.txt` covers the code only, not the assets above.

If your work appears here without credit, contact me or open an Issue and it will be credited or removed.

## Special thanks

The artwork behind the built-in "glavo" animated wallpaper is by **glavo**, author of [HMCL](https://github.com/HMCL-dev/HMCL) (Hello Minecraft! Launcher) and a genuinely good developer. HMCL is worth using: <https://github.com/HMCL-dev/HMCL>.

## Upstream and license

A rebuild of the MIT-licensed [Octo](https://github.com/open-octo/octo-agent). Upstream copyright `Copyright (c) 2026 Leihb (roy)`; modifications and additions `Copyright (c) 2026 woryi`. Full terms in [LICENSE.txt](LICENSE.txt); assets and AI assistance are described in [NOTICE.md](NOTICE.md).

## Contact

- Bilibili: [woryi](https://space.bilibili.com/3493283561095240) (DM preferred, fastest)
- Email: 13243355121@163.com
- Issues / PRs: [GitHub](https://github.com/woryi1/ATLR-Agent) or [Gitee](https://gitee.com/woryi2/ATLR-Agent)

[releases]: https://github.com/woryi1/ATLR-Agent/releases/latest
[license]: LICENSE.txt
[release-shield]: https://img.shields.io/github/v/release/woryi1/ATLR-Agent?color=2ea043&label=release
[downloads-shield]: https://img.shields.io/github/downloads/woryi1/ATLR-Agent/total?label=downloads
[license-shield]: https://img.shields.io/badge/license-MIT-6082d0
[platform-shield]: https://img.shields.io/badge/platform-Windows%20x64-0078d7
[go-shield]: https://img.shields.io/badge/Go-1.25%2B-00add8
