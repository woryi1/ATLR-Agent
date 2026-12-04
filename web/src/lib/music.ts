// Music player state + the one <audio> element.
//
// The browser cannot play Bilibili audio directly (the CDN wants a Referer),
// so the source is the local proxy in internal/music. Everything the user cares
// about — which track, playing or paused, and where in the track — is restored
// on launch from /api/music/state, and saved back while it changes.
import { get, writable } from 'svelte/store'
import { nativeShell } from './stores'
import * as api from './api'
import { tr } from './i18n'

export interface Track {
  bvid: string
  title: string
  artist: string
  cover: string
  duration: number
}

export const musicTracks = writable<Track[]>([])
export const musicIndex = writable(0)
export const musicPlaying = writable(false)
export const musicPosition = writable(0)
export const musicDuration = writable(0)
export const musicReady = writable(false)
export const musicLyrics = writable<{ from: number; to: number; text: string }[]>([])
/** The track actually loaded in the element — playlist or a search result. */
export const musicNow = writable<Track | null>(null)

// ── Visualiser ───────────────────────────────────────────────────────────────
// Settings live in one object so the settings pane, the sidebar shortcut and the
// component itself can never disagree. Defaults: on, 88px wide, 0.8 opacity,
// theme accent (white is opt-in).
export interface VizSettings {
  enabled: boolean
  width: number
  opacity: number
  white: boolean
  /** Background lyrics layer (same layer as the spectrum columns). */
  lyrics: boolean
  /** Gap between lyric lines, in px. */
  lyricsGap: number
  /** Font size of the current lyric line, in px (neighbours scale down). */
  lyricsSize: number
  /** '' follows the visualiser colour; otherwise a CSS colour. */
  lyricsColor: string
  /** Dynamic capsule at the top of the screen (lyrics + calendar). */
  capsule: boolean
  /** Capsule lyric area shows the track's video instead of the lyrics. Kept
   *  across panel close/reopen and app restarts: reopening used to reset it to
   *  the lyrics while the same song was still playing. */
  video: boolean
  /** Render the turn's tool calls as a process tree (connectors + status dots)
   *  instead of a flat card list. */
  processTree: boolean
  /** Tree look: the plugin's default code/function view, classic curves, or a
   *  quiet rail. */
  treeStyle: 'code' | 'classic' | 'quiet'
}

const VIZ_DEFAULTS: VizSettings = {
  enabled: true,
  width: 88,
  opacity: 0.8,
  white: false,
  lyrics: true,
  lyricsGap: 22,
  lyricsSize: 44,
  lyricsColor: '',
  capsule: true,
  video: false,
  processTree: true,
  treeStyle: 'classic',
}

function loadVizSettings(): VizSettings {
  try {
    const raw = localStorage.getItem('atlr.viz')
    if (!raw) return { ...VIZ_DEFAULTS }
    const parsed = JSON.parse(raw) as Partial<VizSettings>
    return {
      enabled: typeof parsed.enabled === 'boolean' ? parsed.enabled : VIZ_DEFAULTS.enabled,
      width: Number(parsed.width) >= 32 ? Number(parsed.width) : VIZ_DEFAULTS.width,
      opacity: Number(parsed.opacity) > 0 ? Math.min(1, Number(parsed.opacity)) : VIZ_DEFAULTS.opacity,
      white: parsed.white === true,
      lyrics: typeof parsed.lyrics === 'boolean' ? parsed.lyrics : VIZ_DEFAULTS.lyrics,
      lyricsGap: Number(parsed.lyricsGap) > 0 ? Math.min(64, Math.max(2, Number(parsed.lyricsGap))) : VIZ_DEFAULTS.lyricsGap,
      lyricsSize: Number(parsed.lyricsSize) > 0 ? Math.min(80, Math.max(20, Number(parsed.lyricsSize))) : VIZ_DEFAULTS.lyricsSize,
      lyricsColor: typeof parsed.lyricsColor === 'string' ? parsed.lyricsColor : VIZ_DEFAULTS.lyricsColor,
      capsule: typeof parsed.capsule === 'boolean' ? parsed.capsule : VIZ_DEFAULTS.capsule,
      video: parsed.video === true,
      processTree: typeof parsed.processTree === 'boolean' ? parsed.processTree : true,
      treeStyle: parsed.treeStyle === 'quiet' ? 'quiet'
        : parsed.treeStyle === 'classic' ? 'classic' : 'code',
    }
  } catch {
    return { ...VIZ_DEFAULTS }
  }
}

export const vizSettings = writable<VizSettings>(loadVizSettings())

export function patchVizSettings(patch: Partial<VizSettings>): void {
  vizSettings.update((current) => {
    const next = { ...current, ...patch }
    try { localStorage.setItem('atlr.viz', JSON.stringify(next)) } catch { /* ignore */ }
    return next
  })
}

export function setVizColorWhite(on: boolean): void {
  patchVizSettings({ white: on })
}

const VIZ_BANDS = 22
const VIZ_LOW_HZ = 40
const VIZ_HIGH_HZ = 16000
let vizCtx: AudioContext | null = null
let vizAnalyserL: AnalyserNode | null = null
let vizAnalyserR: AnalyserNode | null = null
let vizSampleRate = 48000
let vizBins = 512
const vizFreqL = new Uint8Array(512)
const vizFreqR = new Uint8Array(512)

// Built lazily once per audio element: a MediaElementSource may only be created
// once, and the context cannot leave "suspended" without a user gesture — the
// play listener resumes it, which is why the graph is created up front.
function ensureVizGraph(): void {
  if (vizCtx || !audio) return
  const Ctor = window.AudioContext ??
    (window as unknown as { webkitAudioContext?: typeof AudioContext }).webkitAudioContext
  if (!Ctor) return
  try {
    const ctx = new Ctor()
    const src = ctx.createMediaElementSource(audio)
    const split = ctx.createChannelSplitter(2)
    src.connect(split)
    const l = ctx.createAnalyser()
    const r = ctx.createAnalyser()
    for (const a of [l, r]) {
      a.fftSize = 1024
      // Light smoothing on top of the component's own attack/decay: enough to
      // stop frame-to-frame noise, not enough to flatten the beat.
      a.smoothingTimeConstant = 0.45
      // A music stream sits well below a full-scale reference; widening the dB
      // window is what keeps quiet passages from reading as an empty bar.
      a.minDecibels = -90
      a.maxDecibels = -20
    }
    split.connect(l, 0)
    split.connect(r, 1)
    // Both analysers feed the speakers; without this the source is silent.
    l.connect(ctx.destination)
    r.connect(ctx.destination)
    vizCtx = ctx
    vizAnalyserL = l
    vizAnalyserR = r
    vizSampleRate = ctx.sampleRate
    vizBins = l.frequencyBinCount
  } catch {
    vizCtx = null
  }
}

/**
 * Read both channels as 22 log-spaced bands (0–255). Each band takes the peak
 * bin rather than the mean, so a kick or a bass line actually kicks; a mono
 * track leaves the right channel at zero, which is what makes only the left
 * column move.
 */
export function readVizBands(): { left: number[]; right: number[]; live: boolean } {
  const live = !!(audio && !audio.paused && vizAnalyserL && vizAnalyserR)
  if (live && vizAnalyserL && vizAnalyserR) {
    if (vizCtx?.state === 'suspended') void vizCtx.resume()
    vizAnalyserL.getByteFrequencyData(vizFreqL)
    vizAnalyserR.getByteFrequencyData(vizFreqR)
  }
  const left: number[] = []
  const right: number[] = []
  const binHz = vizSampleRate / 1024
  const ratio = VIZ_HIGH_HZ / VIZ_LOW_HZ
  for (let i = 0; i < VIZ_BANDS; i++) {
    const fromHz = VIZ_LOW_HZ * Math.pow(ratio, i / VIZ_BANDS)
    const toHz = VIZ_LOW_HZ * Math.pow(ratio, (i + 1) / VIZ_BANDS)
    const from = Math.max(0, Math.min(vizBins - 1, Math.round(fromHz / binHz)))
    const to = Math.max(from + 1, Math.min(vizBins, Math.round(toHz / binHz)))
    let peakL = 0
    let peakR = 0
    for (let b = from; b < to; b++) {
      if (vizFreqL[b] > peakL) peakL = vizFreqL[b]
      if (vizFreqR[b] > peakR) peakR = vizFreqR[b]
    }
    // 0.75 curve lifts the low end of the scale without hiding the peak.
    left.push(live ? Math.round(Math.pow(peakL / 255, 0.75) * 255) : 0)
    right.push(live ? Math.round(Math.pow(peakR / 255, 0.75) * 255) : 0)
  }
  return { left, right, live }
}

// ── Library panel state ──────────────────────────────────────────────────────
// Lives here rather than inside the sidebar so closing the panel (or the
// sidebar remounting) does not throw away the keyword and the results: the
// next open shows the same search instead of dropping back to the favourites.
export const musicLibOpen = writable(false)
export const musicLibSearchOpen = writable(false)
export const musicLibQuery = writable('')
export const musicLibRemote = writable<Track[]>([])
export const musicLibSearching = writable(false)
/** True while the host is still paging the favourites in the background. */
export const musicLibLoading = writable(false)
/** Videos favourited during this session (bvid), for the filled star. */
export const musicFaved = writable<Set<string>>(new Set())

let libSearchTimer: ReturnType<typeof setTimeout> | null = null
let libSearchSeq = 0

/** Set the keyword and (debounced) run the folder + Bilibili search. */
export function setMusicLibQuery(value: string): void {
  musicLibQuery.set(value)
  const term = value.trim()
  const seq = ++libSearchSeq
  if (libSearchTimer) {
    clearTimeout(libSearchTimer)
    libSearchTimer = null
  }
  if (!term) {
    musicLibRemote.set([])
    musicLibSearching.set(false)
    return
  }
  musicLibSearching.set(true)
  libSearchTimer = setTimeout(async () => {
    const res = await searchMusicRemote(term)
    if (seq !== libSearchSeq) return
    musicLibRemote.set(res)
    musicLibSearching.set(false)
  }, 350)
}

/** Add a video to the account's favourites; returns the folder it landed in. */
export async function favoriteTrack(t: Track): Promise<{ ok: boolean; folder: string; message?: string }> {
  try {
    const res = await fetch('/api/music/favorite', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ bvid: t.bvid }),
    })
    const body = await res.json().catch(() => null)
    if (!res.ok || !body?.ok) {
      return { ok: false, folder: '', message: body?.error || tr('music.fav_failed') }
    }
    musicFaved.update(s => new Set(s).add(t.bvid))
    return { ok: true, folder: body.folder ?? '' }
  } catch {
    return { ok: false, folder: '', message: tr('music.net_error') }
  }
}

/** Bilibili images (covers, avatars) 403 without a Referer: proxy them locally. */
export function proxyImg(u: string): string {
  return u ? `/api/bili/img?url=${encodeURIComponent(u)}` : ''
}

/** Load the timed lyrics for a video; empty means "no subtitles". */
let lyricsToken = 0
let lyricsFor = ''
export async function loadLyrics(bvid: string): Promise<void> {
  const token = ++lyricsToken
  if (!bvid) {
    lyricsFor = ''
    musicLyrics.set([])
    return
  }
  // A different track never keeps the previous one's lines around: that is how
  // a track without subtitles still showed a lyric button (and the wrong words).
  if (bvid !== lyricsFor) {
    lyricsFor = bvid
    musicLyrics.set([])
  }
  try {
    const res = await fetch(`/api/music/lyrics?bvid=${encodeURIComponent(bvid)}`)
    if (token !== lyricsToken) return // a newer track already asked
    if (!res.ok) {
      musicLyrics.set([])
      return
    }
    const body = await res.json().catch(() => null)
    if (token !== lyricsToken) return
    // The host echoes the bvid it answered for; a mismatched reply is dropped.
    if (body?.bvid && body.bvid !== bvid) return
    const lines = (body?.lines ?? []).slice(0, 5000)
    musicLyrics.set(Array.isArray(lines) ? lines : [])
  } catch {
    if (token === lyricsToken) musicLyrics.set([])
  }
}

/** Open the track's video page (system browser or a new web window). */
export async function openMusicVideo(bvid: string): Promise<void> {
  try {
    const res = await fetch('/api/music/open', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ bvid }),
    })
    if (!res.ok) return
    const body = await res.json().catch(() => null)
    // The server answers either {opened:true} (system browser) or {url} (in-app).
    // In the desktop shell the page cannot window.open, so the URL goes back
    // through the native bridge and the shell creates the window.
    if (body?.url) {
      if (get(nativeShell)) await api.openWebWindow(body.url)
      else window.open(body.url, '_blank', 'width=1100,height=760')
    }
  } catch { /* ignore */ }
}

/** Force a playlist refetch (used after login and by the panel's retry). */
export async function forceRefreshPlaylist(): Promise<void> {
  await retryMusicPlaylist(true)
}

/** Fetch in the background and hold the result for the next panel open. */
export async function stagePlaylistRefresh(): Promise<void> {
  const reply = await fetchPlaylistReply(false)
  if (!reply) return
  musicLibLoading.set(reply.loading)
  if (reply.tracks.length) pendingTracks = reply.tracks
  if (reply.loading) startPlaylistPolling()
}

/** Swap in the staged list (next open). Keeps the playing track by bvid. */
export function applyPendingPlaylist(): void {
  const fresh = pendingTracks
  pendingTracks = null
  if (!fresh || !fresh.length) return
  if (!adoptPlaylist(fresh)) return
  if (audio && !audio.src) audio.src = srcFor(get(musicIndex))
}

/** True when the last session was playing; try to pick it back up after boot. */
export function resumeMusicIfWanted(): void {
  if (!wantResume || !audio || !audio.paused) return
  // Nothing loaded yet (cold library still paging): keep the flag, a later
  // tick can still pick it up.
  if (!audio.src) return
  wantResume = false
  void audio.play().catch(() => { /* still no gesture: stays paused */ })
}

let audio: HTMLAudioElement | null = null
let saveTimer: ReturnType<typeof setTimeout> | null = null
let initialized = false
let wantResume = false
/** Position restored from the last session, applied once on the next metadata. */
let restorePosition = 0
// A refreshed library waits here until the NEXT panel open, so the visible
// list never jumps under the user's finger.
let pendingTracks: Track[] | null = null
let pollTimer: ReturnType<typeof setInterval> | null = null

function trackAt(i: number): Track | null {
  return get(musicTracks)[i] ?? null
}

function srcFor(i: number): string {
  const t = trackAt(i)
  return t ? `/api/music/stream/${encodeURIComponent(t.bvid)}` : ''
}

// reportNearby tells the host where playback is. It keeps that track and its
// neighbours in the personal data folder, so the next launch starts from the
// current neighbourhood instead of paging through the whole favourites list.
// Only track changes call this — the position save above runs every couple of
// seconds and must not rewrite the file that often.
function reportNearby(): void {
  void fetch('/api/music/nearby', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ index: get(musicIndex) }),
  }).catch(() => {})
}

function save(immediate = false): void {
  if (saveTimer) {
    clearTimeout(saveTimer)
    saveTimer = null
  }
  const fire = () => {
    void fetch('/api/music/state', {
      method: 'PUT',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({
        index: get(musicIndex),
        paused: !get(musicPlaying),
        position: get(musicPosition),
      }),
    }).catch(() => {})
  }
  if (immediate) fire()
  else saveTimer = setTimeout(fire, 2000)
}

function attach(a: HTMLAudioElement): void {
  a.preload = 'auto'
  a.addEventListener('timeupdate', () => { musicPosition.set(a.currentTime); save() })
  a.addEventListener('durationchange', () => { musicDuration.set(Number.isFinite(a.duration) ? a.duration : 0) })
  a.addEventListener('play', () => { musicPlaying.set(true); save(true) })
  a.addEventListener('pause', () => { musicPlaying.set(false); save(true) })
  a.addEventListener('ended', () => nextMusic())
  a.addEventListener('loadedmetadata', () => {
    if (restorePosition > 0) {
      try { a.currentTime = restorePosition } catch { /* seek before data is fine to skip */ }
      restorePosition = 0
    }
  })
}

/**
 * Create the one <audio> element on demand. It must not depend on the library:
 * a cold or failed playlist used to leave `audio` null, and every search result
 * then showed its cover and lyrics but refused to play or seek.
 */
function ensureAudio(): HTMLAudioElement | null {
  if (typeof window === 'undefined') return null
  if (audio) return audio
  const a = new Audio()
  // Assign before wiring the visualiser: ensureVizGraph() bails out while the
  // module-level `audio` is still null, which silently left the spectrum with
  // no analyser nodes (the columns rendered, but every band stayed at zero).
  audio = a
  attach(a)
  ensureVizGraph()
  a.addEventListener('play', () => {
    if (vizCtx?.state === 'suspended') void vizCtx.resume()
  })
  musicReady.set(true)
  return a
}

/**
 * Swap in a fetched list. A shorter answer never replaces a longer one (a
 * partial page sequence must not erase the library), and the playing track
 * keeps its bvid so playback is not interrupted.
 */
function adoptPlaylist(tracks: Track[], hint?: number, allowShrink = false): boolean {
  if (!tracks.length) return false
  const prev = get(musicTracks)
  if (!allowShrink && prev.length > 0 && tracks.length < prev.length) return false
  const playing = prev[get(musicIndex)]?.bvid ?? ''
  const prevIdx = get(musicIndex)
  musicTracks.set(tracks)
  let idx = playing ? tracks.findIndex(t => t.bvid === playing) : -1
  if (idx < 0) {
    idx = typeof hint === 'number'
      ? Math.min(Math.max(0, hint), tracks.length - 1)
      : Math.min(prevIdx, tracks.length - 1)
  }
  musicIndex.set(idx)
  const now = get(musicNow)
  if (!now || tracks.some(t => t.bvid === now.bvid)) musicNow.set(tracks[idx])
  return true
}

interface PlaylistReply {
  tracks: Track[]
  loading: boolean
}

async function fetchPlaylistReply(force: boolean): Promise<PlaylistReply | null> {
  try {
    const res = await fetch(force ? '/api/music/playlist?refresh=1' : '/api/music/playlist')
    if (!res.ok) return null
    const body = await res.json().catch(() => null)
    return { tracks: body?.tracks ?? [], loading: body?.loading === true }
  } catch {
    return null
  }
}

/**
 * Poll the host while it pages the favourites in the background. A cold walk of
 * ~1,200 songs takes about a minute; polling is what turns that into a list
 * that fills in instead of a spinner that never ends.
 */
export function startPlaylistPolling(intervalMs = 1500): void {
  if (pollTimer || typeof window === 'undefined') return
  const deadline = Date.now() + 5 * 60 * 1000
  pollTimer = setInterval(() => {
    void (async () => {
      if (Date.now() > deadline) {
        stopPlaylistPolling()
        return
      }
      await pullPlaylist(false)
      if (!get(musicLibLoading)) stopPlaylistPolling()
    })()
  }, intervalMs)
}

export function stopPlaylistPolling(): void {
  if (pollTimer) {
    clearInterval(pollTimer)
    pollTimer = null
  }
}

/** One poll tick: adopt what the host has published and refresh the flags. */
async function pullPlaylist(force: boolean): Promise<void> {
  const reply = await fetchPlaylistReply(force)
  if (!reply) return
  // An empty answer with no walk running means the last attempt failed and is
  // still throttled: ask for a forced rebuild once instead of sitting empty.
  if (!force && !reply.tracks.length && !reply.loading) {
    await pullPlaylist(true)
    return
  }
  musicLibLoading.set(reply.loading)
  if (reply.tracks.length) {
    // A finished walk is the authoritative answer: it may legitimately be
    // shorter (songs unfavourited), unlike a half-published list.
    adoptPlaylist(reply.tracks, undefined, !reply.loading)
    ensureAudio()
    if (audio && !audio.src) audio.src = srcFor(get(musicIndex))
  }
  if (reply.loading) startPlaylistPolling()
  else stopPlaylistPolling()
}

/** Load the playlist + saved state and prepare the audio element. Idempotent. */
export async function initMusic(): Promise<void> {
  if (initialized || typeof window === 'undefined') return
  initialized = true
  // Element first: a library that never loads must not leave search results
  // unplayable, which is exactly what the old early return did.
  ensureAudio()
  try {
    const [plRes, stateRes] = await Promise.all([
      fetch('/api/music/playlist').catch(() => null),
      fetch('/api/music/state').catch(() => null),
    ])
    const st = stateRes && stateRes.ok ? await stateRes.json().catch(() => null) : null
    restorePosition = Number(st?.position) || 0
    if (st?.paused === false) wantResume = true

    const body = plRes && plRes.ok ? await plRes.json().catch(() => null) : null
    const tracks: Track[] = body?.tracks ?? []
    const loading = body?.loading === true
    musicLibLoading.set(loading)
    if (!tracks.length) {
      // A throttled empty answer (a previous walk failed) is worth one forced
      // rebuild; otherwise just poll the walk that is already running.
      if (loading) startPlaylistPolling()
      else void pullPlaylist(false)
      return
    }
    adoptPlaylist(tracks, Number(st?.index) || 0)
    if (audio && !audio.src) audio.src = srcFor(get(musicIndex))
    if (loading) startPlaylistPolling()

    // Never start audio here: the sidebar mounts behind the boot splash, and a
    // song under the opening animation is exactly the bug this flag avoids.
    // resumeMusicIfWanted() runs once the splash hands over.
  } catch { /* no playlist (offline): the button stays "休息" */ }
}

/** Fill an empty playlist (panel open). `force` bypasses the host snapshot. */
export async function retryMusicPlaylist(force = false): Promise<void> {
  if (!force && get(musicTracks).length > 0 && !get(musicLibLoading)) return
  await pullPlaylist(force)
}

export function toggleMusic(): void {
  const a = ensureAudio()
  if (!a) return
  if (!a.src) {
    const t = get(musicNow) ?? trackAt(get(musicIndex))
    if (!t) return
    a.src = `/api/music/stream/${encodeURIComponent(t.bvid)}`
  }
  if (a.paused) void a.play().catch(() => {})
  else a.pause()
}

/** Pause without toggling — used while the in-capsule video owns the sound. */
export function pauseMusic(): void {
  if (audio && !audio.paused) audio.pause()
}

/** Resume only if paused; a no-op while already playing or before init. */
export function resumeMusic(): void {
  if (audio && audio.paused) void audio.play().catch(() => {})
}

export function selectTrack(i: number, play: boolean): void {
  const tracks = get(musicTracks)
  if (!tracks.length) return
  const idx = ((i % tracks.length) + tracks.length) % tracks.length
  musicIndex.set(idx)
  musicNow.set(tracks[idx])
  musicPosition.set(0)
  const a = ensureAudio()
  if (!a) return
  a.src = srcFor(idx)
  if (play) void a.play().catch(() => {})
  save(true)
  reportNearby()
}

/** Play an arbitrary track (a Bilibili search result, not in the two folders). */
export function playTrack(t: Track): void {
  musicNow.set(t)
  musicPosition.set(0)
  const idx = get(musicTracks).findIndex(x => x.bvid === t.bvid)
  if (idx >= 0) musicIndex.set(idx)
  // A search result must play even when the library never loaded.
  const a = ensureAudio()
  if (!a) return
  a.src = `/api/music/stream/${encodeURIComponent(t.bvid)}`
  void a.play().catch(() => {})
  save(true)
  reportNearby()
}

/** Bilibili-wide search results, appended after the local folder matches. */
export async function searchMusicRemote(q: string): Promise<Track[]> {
  const term = q.trim()
  if (!term) return []
  try {
    const res = await fetch(`/api/music/search?q=${encodeURIComponent(term)}`)
    if (!res.ok) return []
    const body = await res.json().catch(() => null)
    return body?.tracks ?? []
  } catch {
    return []
  }
}

export function nextMusic(): void {
  selectTrack(get(musicIndex) + 1, true)
}

export function prevMusic(): void {
  selectTrack(get(musicIndex) - 1, true)
}

export function seekMusic(seconds: number): void {
  const a = ensureAudio()
  if (!a) return
  try { a.currentTime = seconds } catch { /* ignore */ }
  musicPosition.set(seconds)
  save()
}
