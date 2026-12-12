// Liveness heartbeat for the desktop-shell webview. The shell can't see into
// the page (octo-served, no Wails runtime), so the page reports its own health:
// the beat arriving proves JS is running, and the reported requestAnimationFrame
// age proves the render pipeline is producing frames — a webview whose
// compositor went black keeps running JS while its rAF stalls, and that split is
// what the shell's revive logic keys on (cmd/octo-desktop/bridge.go).
import { isDesktopShell } from './stores'
import { request } from './api'

// Must match heartbeatInterval in cmd/octo-desktop/bridge.go: the shell's
// post-show probe waits a few of these, so a page that came back is certain to
// have reported in before any verdict.
const BEAT_MS = 5000

// Frame age reported when no frame has been observed yet. Negative by contract
// (see Heartbeat in bridge.go). This is NOT interchangeable with the hidden
// flag: a page that says it is visible and has never painted is precisely the
// black window this mechanism exists to find, whereas a hidden page owes no
// frames at all. They are sent as separate fields for that reason.
const NO_FRAMES = -1

// The window generation the shell stamped into this page's URL (see shellURL in
// cmd/octo-desktop/bridge.go). Every beat echoes it so the shell can tell this
// page's evidence apart from a replaced window's, whose beats keep arriving
// while its successor loads. 0 when absent (non-shell page, or an older build):
// the shell then attributes the beat to the current generation.
const WINDOW_GEN = (() => {
  if (typeof location === 'undefined') return 0
  return parseInt(new URLSearchParams(location.search).get('wgen') ?? '', 10) || 0
})()

// startNativeHeartbeat begins beating and returns a stop function. No-op (and
// zero traffic) outside the desktop shell — the endpoint only exists there.
export function startNativeHeartbeat(): () => void {
  if (!isDesktopShell) return () => {}

  // One rAF is requested per beat rather than running a continuous loop: the
  // signal is identical (did a frame land since we asked?) at 0.2 requests per
  // second instead of one per vsync, which matters for an app that stays open
  // all day. A hidden or black window never runs the callback, so lastFrame
  // simply stays behind — exactly the evidence the shell wants.
  // null rather than 0 for "no frame seen yet": performance.now() can legally
  // be 0, and conflating the two would report a real frame as no-frames.
  let lastFrame: number | null = null
  let pendingRaf = 0
  const sampleFrame = () => {
    if (pendingRaf) cancelAnimationFrame(pendingRaf)
    pendingRaf = requestAnimationFrame(() => {
      pendingRaf = 0
      lastFrame = performance.now()
    })
  }

  const beat = () => {
    const frameAge = lastFrame === null
      ? NO_FRAMES
      : Math.max(0, Math.round(performance.now() - lastFrame))
    void request<{ ok: boolean }>('/api/native/heartbeat', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      // focused tells the shell this window is the foreground app. The
      // black-window watchdog only rebuilds windows in that state, so a
      // backgrounded or locked session is never torn down for going quiet.
      body: JSON.stringify({
        frame_age_ms: frameAge,
        hidden: document.hidden,
        focused: document.hasFocus(),
        window_gen: WINDOW_GEN,
      }),
    }).catch(() => {
      // Best-effort: a failed beat reads as silence, and silence after a show
      // is what the shell already treats as "needs a new window".
    })
    sampleFrame() // ask for the frame the NEXT beat will report on
  }

  // A WebView2 that comes back from a long minimise can resume with a live page
  // and a dead compositor surface — the black-window report. Ask the shell to
  // nudge the surface (a 1px resize and restore) before the frame evidence has
  // a chance to look like the black signature; this keeps the DOM, scroll
  // position and playback state that a window revive would throw away. Also
  // force a local style/composite pass, which is enough when only the renderer
  // stalled. Throttled: visibilitychange can fire several times in a burst.
  let lastRepaint = 0
  const forceRepaint = () => {
    const now = performance.now()
    if (now - lastRepaint < 1000) return
    lastRepaint = now
    try {
      const el = document.documentElement
      const prev = el.style.transform
      el.style.transform = 'translateZ(0)'
      void el.offsetHeight
      el.style.transform = prev
      window.dispatchEvent(new Event('resize'))
    } catch { /* ignore */ }
    void request<{ ok: boolean }>('/api/native/repaint', { method: 'POST' }).catch(() => {})
  }

  // Becoming visible is the one transition that needs both signals: a prompt
  // beat for the shell, and a surface nudge for the compositor that may have
  // gone stale while the window was minimised. Focus alone must NOT resize the
  // window — clicking back into a healthy window should be a no-op.
  let wasHidden = typeof document !== 'undefined' && document.hidden
  const onVisible = () => {
    const hidden = document.hidden
    if (!hidden) {
      beat()
      // Only a real hidden→visible transition needs the surface nudge; a
      // visible→visible event is just the shell's evidence.
      if (wasHidden) forceRepaint()
    }
    wasHidden = hidden
  }
  const onFocus = () => beat()
  const timer = setInterval(beat, BEAT_MS)
  window.addEventListener('focus', onFocus)
  document.addEventListener('visibilitychange', onVisible)
  beat()

  return () => {
    clearInterval(timer)
    if (pendingRaf) cancelAnimationFrame(pendingRaf)
    window.removeEventListener('focus', onFocus)
    document.removeEventListener('visibilitychange', onVisible)
  }
}
