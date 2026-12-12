<div align="center">

![ATLR-Agent interface](landing/atlr-ui.jpg)

# ATLR-Agent

**A Windows desktop AI agent in a single EXE — chats, actually does things, runs its own schedule, and keeps every byte on your machine.**

[![Release][release-shield]][releases] [![Downloads][downloads-shield]][releases] [![License: MIT][license-shield]][license] [![Platform][platform-shield]](#download) [![Go][go-shield]](https://go.dev)

[Demo video](landing/atlr-demo.mp4) · [Releases][releases] · [简体中文](README_CN.md)

</div>

> **About the assets and the license — please read this first**
>
> This project was put together in a hurry. A fair share of the artwork here — wallpapers, illustrations, boot animation, demo video, music and lyrics — **comes from the internet or from friends**, and under deadline pressure **the sources were not tracked one by one**. The `MIT` license is likewise **not annotated cleanly everywhere**.
>
> That is not an attempt to hide anything; it simply is not finished. Attribution, source notes and the license text will be filled in **step by step** — the project is still being rushed forward.
>
> If you own any of these assets and would rather not see it here, contact the address in [Contact](#contact) and it will be removed, no questions asked.
>
> Bugs, fixes, asset corrections — **PRs and Issues are welcome, send them freely.** Hope you enjoy using it.

## What this is

ATLR-Agent is a Windows desktop AI agent. Double-click one EXE; no Node, no Python, no runtime. Model chat, tool use, file and browser control, skills, scheduled jobs and light apps all live in a single window, and your data and API keys stay on your own machine.

The difference from "an AI in a browser tab" is that it **can actually operate the computer**: read and write files, run commands, drive a browser, take screenshots, and start jobs on a timer — not just reply with text.

It is not written from scratch. The base is the MIT-licensed [Octo](https://github.com/open-octo/octo-agent); this repository is a heavily modified desktop distribution on top of it — different release shape, a native desktop shell, music and voice, wallpapers and light apps, and a pile of upstream bugs fixed along the way.

## The interface

Sessions and entry points on the left (**New chat / Scheduled tasks / Light apps / More**), the conversation in the middle, a static or animated wallpaper behind the whole app, and a permanent status row at the bottom with the model, read-aloud toggle, cache, context usage and permission mode. Both this picture and the [demo video](landing/atlr-demo.mp4) are real screen recordings — no mockup.

## What it can do

### The conversation

- **Streaming chat with a visible reasoning trace**, at a configurable effort level, collapsible whenever you want it out of the way.
- **Tool-call tree** — every call drawn as a collapsible tree with status and timing, so you can see what it actually did instead of guessing.
- **Permission modes** — ask before touching files or running commands, or let it run unattended.
- **Any model, any endpoint** — OpenAI- or Anthropic-compatible, switchable per chat; per-model **RPM limits** and per-model capability switches.
- **Session management** — pin, archive, group by project; long chats compact their own context instead of falling over.

### Actually doing things

- **Files and shell** — read, write, search, bulk edit; ripgrep is embedded in the EXE, so a clean machine needs nothing installed.
- **Browser automation** — open pages, click, fill forms, screenshot, record a flow and replay it.
- **Skills** — built-in set (code review, slides, images, documents, research…) plus your own.
- **MCP servers**, **sub-agents**, **memory** across sessions, and **IM channels** so you can hand work to the same agent from your phone.

### Desktop-only extras

- **Scheduled tasks** — let it work on a timetable (a morning file sweep, a recurring data pull) in its own session, with results you can read afterwards.
- **Light apps** — ask for a small tool in chat (counter, checklist, board); it comes back as a clickable card, no separate project.
- **Wallpapers and looks** — the default is the animated "glavo" wallpaper (artwork by glavo), and you can swap it for a still image or your own; theme palettes and a daily quote come with it.
- **Music player** — Bilibili playback with a waveform; CDN candidates are raced instead of retried in order, so one slow node cannot stall a track.
- **Voice** — read a single reply aloud or stop it, or enable auto-read per chat; voice and speed remembered per chat. TTS works with DeepSeek, MiniMax and any OpenAI-compatible endpoint.
- **Cloud tools** — search, page fetch, document parsing, OCR and speech synthesis, auto-detected from the endpoints you already configured, switchable globally or per model.
- **Backup** — export an encrypted `.atlrbak` package and restore it on another machine.
- **Portable layout** — `Data/` sits next to the EXE; copy the folder to a USB stick and it travels with you.

## Download

Grab either file from the [latest release][releases]:

| File | What it is |
| --- | --- |
| `ATLR-Agent.exe` | Portable single EXE. Double-click and use; `Data/` is created beside it. |
| `ATLR-Agent-Setup-<version>.exe` | Per-user installer (no admin rights). Adds a Start-menu entry and an uninstaller; uninstalling keeps `Data/`. |

SHA-256 files are published next to both. The installers are not code-signed, so Windows SmartScreen may warn on first run — choose "Run anyway".

## Build from source

Requires Go 1.25+, Node 22 (for the web UI) and, for the installer only, Inno Setup 6.

```bash
make build                                  # CLI: ./octo (compile check only)
scripts/build-desktop-windows.ps1           # portable single EXE -> dist/portable/
scripts/build-setup-windows.ps1             # installer (SET)  -> dist/portable/
```

Do not hand-roll `go build`: without `-H windowsgui` you get a console window, without `-tags embedrg` search breaks on the target machine. The scripts handle that and assert the PE subsystem and brand markers afterwards.

## Data layout

`Data/` is split into `User/`, `Records/`, `Tools/`, `Work/` and `Cache/`, so "what to back up" and "what is safe to delete" are folder names rather than file lists. Settings → Data management exports an encrypted backup you can restore later.

## Known issues

- **Windows only, tested only there.** The macOS and Linux packaging under `packaging/` and `scripts/` is kept for reference; it is not built or verified here.
- A few surfaces still say the upstream name (e.g. the version note in Settings → About) — that is deliberate provenance, not a leftover.
- Some asset sources are not itemised — see the notice at the top.
- The project moves fast; APIs and behaviour can change.

## Asset provenance (the honest version)

- **Artwork** — wallpapers, illustrations, parts of the boot animation and the demo video come from the internet, from friends, or are adapted from upstream. Under deadline pressure no proper source ledger was kept, and **many origins can no longer be traced**.
- **Music and lyrics** — fetched online through Bilibili's public endpoints; copyright stays with Bilibili and the respective rights holders. This project only plays them locally and caches temporarily; nothing is uploaded, redistributed or resold.
- **Third-party code and icons** — see `go.mod`, `web/package.json` and `NOTICE.md`; each keeps its own license.
- **The "glavo" animated wallpaper** — artwork by **glavo**; see the special thanks below.
- **What MIT covers** — `LICENSE.txt` covers **code only**, not the assets above. The docs do not spell this out everywhere yet; that is being fixed.

If your work appears here without credit, contact me or open an Issue — it will be credited or removed.

## Special thanks

**glavo** — author of [HMCL](https://github.com/HMCL-dev/HMCL) (Hello Minecraft! Launcher). The artwork behind the built-in animated wallpaper "glavo" is his. He is a genuinely great developer and HMCL is a genuinely great launcher — **go use it**: <https://github.com/HMCL-dev/HMCL>.

If that wallpaper makes this project look better, the credit is his; if he ever wants it gone from the repository, it goes immediately.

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
