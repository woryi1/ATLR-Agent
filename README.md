<div align="center">

![ATLR-Agent](landing/og-image.png)

# ATLR-Agent

**Lightweight & fast Windows desktop AI agent — one EXE, no install, everything stays on your machine.**

[![Release][release-shield]][releases] [![Downloads][downloads-shield]][releases] [![License: MIT][license-shield]][license] [![Platform][platform-shield]](#download) [![Go][go-shield]](https://go.dev)

**[Website](https://octo-agent.dev)** · [Releases][releases] · [简体中文](README_CN.md)

</div>

> **Notice:** developed with heavy AI assistance. Bundled artwork and music belong to their original owners (music is streamed from Bilibili) — see [NOTICE.md](NOTICE.md).
>
> **Platform support:** Windows only — the portable single EXE and the per-user installer. The macOS and Linux packaging under `packaging/` and `scripts/` is kept for reference; it is not built or tested here, so adapt it yourself if you need those builds.

## The agent at a glance

![ATLR-Agent interface](landing/octo-intro-en-poster.jpg)

Everything the upstream Octo agent ships — TUI, CLI, web UI, skills, MCP servers, sub-agents, memory, **browser automation**, IM channels — plus, in this build: a Bilibili music player and encrypted data backup/restore.

- **One self-contained EXE** for Windows x64 — no Node, Python or Ruby; on first launch it creates `Data/` next to itself.
- **Native desktop shell** (Wails) with the web UI bundled and ripgrep embedded, so a clean machine needs nothing else.
- **Bring your own model** — works with any OpenAI- or Anthropic-compatible endpoint; the server and your data stay on your machine.

## Download

Grab either file from the [latest release][releases]:

| File | What it is |
| --- | --- |
| `ATLR-Agent.exe` | Portable single EXE. Double-click and use; `Data/` is created beside it. |
| `ATLR-Agent-Setup-<version>.exe` | Per-user installer (no admin rights). Adds a Start-menu entry and an uninstaller; uninstalling keeps the `Data/` folder. |

SHA-256 files are published next to both. The installers are not code-signed, so Windows SmartScreen may warn on first run.

## What this build adds

- **Cloud tools** — DeepSeek search, page fetch, document parsing and OCR, plus speech synthesis (DeepSeek, MiniMax and any OpenAI-compatible endpoint). Channels are auto-detected from the endpoints you already configured, so there is no per-vendor checklist. Every capability can be switched globally and overridden per model: a local model can keep OCR off while a cloud model keeps it on.
- **Voice in the chat** — read one reply aloud or stop it, or turn on auto-read for a single chat. Voice and speed are per-chat; default voice, format and streaming live in Settings → Cloud.
- **Bilibili player without stalls** — CDN candidates are raced instead of retried in order, redirects are handled explicitly, and background caching waits for playback to settle, so one slow node no longer holds up a track.
- **Desktop shell** — repaint and probe fixes for the window returning from the tray.

## Build from source

Requires Go 1.25+, Node 22 (for the web UI) and, for the installer only, Inno Setup 6.

```bash
make build                                  # CLI: ./octo
scripts/build-desktop-windows.ps1           # portable single EXE -> dist/portable/
scripts/build-setup-windows.ps1             # installer (SET)  -> dist/portable/
```

## Data layout

`Data/` is split into `User/`, `Records/`, `Tools/`, `Work/` and `Cache/`, so "what to back up" and "what is safe to delete" are folder names rather than file lists. Settings → Data management can export an encrypted `.atlrbak` package and restore it later.

## Upstream and license

Based on [Octo](https://github.com/open-octo/octo-agent), MIT licensed. Code in this repository is MIT (see [LICENSE.txt](LICENSE.txt)); bundled artwork, startup animation assets and music/lyrics are **not** MIT — they remain with their respective owners, with attribution in [NOTICE.md](NOTICE.md).

## Contact

Bilibili: [woryi](https://space.bilibili.com/3493283561095240) (DM preferred) · Email: 13243355121@163.com

[releases]: https://github.com/woryi1/ATLR-Agent/releases/latest
[license]: LICENSE.txt
[release-shield]: https://img.shields.io/github/v/release/woryi1/ATLR-Agent?color=2ea043&label=release
[downloads-shield]: https://img.shields.io/github/downloads/woryi1/ATLR-Agent/total?label=downloads
[license-shield]: https://img.shields.io/badge/license-MIT-6082d0
[platform-shield]: https://img.shields.io/badge/platform-Windows%20x64-0078d7
[go-shield]: https://img.shields.io/badge/Go-1.25%2B-00add8
