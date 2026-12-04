// Optional display font ("好看的字体").
//
// The host owns the preference and the cached TTF; the page only reports the
// status and, once ready, registers the @font-face and flips the global
// `nice-font` class that overrides --font-sans. Downloading happens in the
// background on boot, so a slow font never blocks the UI; the page polls until
// it lands and then applies it without a reload.
import { get, writable } from 'svelte/store'

export interface NiceFontState {
  enabled: boolean
  ready: boolean
  downloading: boolean
  version?: string
  error?: string
}

export const niceFont = writable<NiceFontState>({
  // On by default, matching the host's preference.
  enabled: true,
  ready: false,
  downloading: false,
})

const FONT_FAMILY = 'ATLR Nice'
const STYLE_ID = 'atlr-nice-font-face'
const POLL_MS = 3000
const POLL_WINDOW_MS = 2 * 60 * 1000

let appliedVersion = ''
let pollTimer: ReturnType<typeof setInterval> | null = null
let pollDeadline = 0

function applyFont(ready: boolean, version?: string): void {
  const root = document.documentElement
  const existing = document.getElementById(STYLE_ID) as HTMLStyleElement | null
  if (!ready || !version) {
    existing?.remove()
    root.classList.remove('nice-font')
    appliedVersion = ''
    return
  }
  if (appliedVersion === version && existing) {
    root.classList.add('nice-font')
    return
  }
  const style = existing ?? document.createElement('style')
  style.id = STYLE_ID
  style.textContent =
    `@font-face{font-family:'${FONT_FAMILY}';` +
    `src:url('/api/fonts/nice/file?v=${encodeURIComponent(version)}') format('truetype');` +
    'font-display:swap;font-style:normal;}'
  if (!existing) document.head.appendChild(style)
  appliedVersion = version
  root.classList.add('nice-font')
}

async function readStatus(): Promise<NiceFontState | null> {
  try {
    const res = await fetch('/api/fonts/nice/status', { cache: 'no-store' })
    if (!res.ok) return null
    const body = (await res.json()) as NiceFontState
    niceFont.set(body)
    applyFont(!!body.ready, body.version)
    return body
  } catch {
    return null
  }
}

function stopPolling(): void {
  if (pollTimer) {
    clearInterval(pollTimer)
    pollTimer = null
  }
}

function startPolling(): void {
  if (pollTimer) return
  pollDeadline = Date.now() + POLL_WINDOW_MS
  pollTimer = setInterval(async () => {
    const state = get(niceFont)
    if (!state.enabled || state.ready || Date.now() > pollDeadline) {
      stopPolling()
      return
    }
    const next = await readStatus()
    // A finished download applies and stops; a failed cycle waits for the next
    // launch (the host retried a few seconds apart already).
    if (!next || !next.enabled || next.ready || (!next.downloading && next.error)) stopPolling()
  }, POLL_MS)
}

/** Boot entry: read status, apply a cached font, poll a background download. */
export function initNiceFont(): () => void {
  if (typeof window === 'undefined') return () => {}
  void readStatus().then((state) => {
    if (state?.enabled && !state.ready) startPolling()
  })
  return () => stopPolling()
}

/** Persist the preference and react to the host's answer immediately. */
export async function setNiceFontEnabled(enabled: boolean): Promise<void> {
  try {
    const res = await fetch('/api/fonts/nice/enabled', {
      method: 'PUT',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ enabled }),
    })
    if (!res.ok) return
    const body = (await res.json()) as NiceFontState
    niceFont.set(body)
    applyFont(!!body.ready, body.version)
    if (enabled && !body.ready) startPolling()
    else stopPolling()
  } catch {
    // Best effort: the toggle will reflect the server on the next boot.
  }
}
