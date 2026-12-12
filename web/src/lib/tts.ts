import { get, writable } from 'svelte/store'
import * as api from './api'
import { storageKey } from './storageKey'

// 语音与云能力：一处持有、两处使用（输入框工具栏的语音 chip / 每条回复的朗读按钮），
// 否则两边很容易对"现在是不是在播""这个模型到底能不能说话"给出不同答案。
//
// 三层优先级在这里落地：
//   设置（全局默认） → 每模型（resolved，后端解析好的） → 本会话（localStorage 里的用户当场选择）

export type CapabilitySnapshot = {
  channels: api.TTSChannel[]
  tts: api.TTSSettings
  // model → capability → 是否可用（后端按 模型覆盖 → 全局开关 → 有无通道 解析好）
  resolved: Record<string, Record<string, boolean>>
  loaded: boolean
  error: string
}

const EMPTY: CapabilitySnapshot = { channels: [], tts: {}, resolved: {}, loaded: false, error: '' }

export const capabilitySnapshot = writable<CapabilitySnapshot>(EMPTY)

let inflight: Promise<void> | null = null
let fetchedAt = 0

// 5s 内复用上一次的结果：切会话、切模型、开关设置面板都会来问，重复打后端没有意义。
export async function loadCapabilities(force = false): Promise<void> {
  const snap = get(capabilitySnapshot)
  if (!force && snap.loaded && Date.now() - fetchedAt < 5000) return
  if (inflight) return inflight
  inflight = (async () => {
    try {
      const r = await api.getCapabilities()
      capabilitySnapshot.set({
        channels: r.channels ?? [],
        tts: r.tts ?? {},
        resolved: r.resolved ?? {},
        loaded: true,
        error: '',
      })
    } catch (e: any) {
      // 旧服务端没有这个接口时不能把界面卡死：当作"没有云能力"，按钮就不出现。
      capabilitySnapshot.update((s) => ({ ...s, loaded: true, error: e?.message ?? String(e) }))
    } finally {
      fetchedAt = Date.now()
      inflight = null
    }
  })()
  return inflight
}

// 某个模型能不能用某项能力。未知模型返回 false——宁可少一个按钮，也不要给一个点了必然失败的。
export function modelCan(model: string, cap: api.CapabilityName): boolean {
  const row = get(capabilitySnapshot).resolved[model]
  return !!row?.[cap]
}

// ── 本会话的语音选择（覆盖设置里的默认值）────────────────────────────────────

export type VoicePrefs = {
  auto?: boolean
  voice?: string
  speed?: number
}

const PREFS_KEY = 'ttsPrefs'

function readAll(): Record<string, VoicePrefs> {
  try {
    const raw = localStorage.getItem(storageKey(PREFS_KEY))
    return raw ? (JSON.parse(raw) as Record<string, VoicePrefs>) : {}
  } catch {
    return {}
  }
}

export const voicePrefs = writable<Record<string, VoicePrefs>>(readAll())

export function sessionVoicePrefs(sid: string): VoicePrefs {
  return get(voicePrefs)[sid] ?? {}
}

export function setSessionVoicePrefs(sid: string, patch: VoicePrefs): void {
  if (!sid) return
  voicePrefs.update((all) => {
    const next = { ...all, [sid]: { ...(all[sid] ?? {}), ...patch } }
    try {
      localStorage.setItem(storageKey(PREFS_KEY), JSON.stringify(next))
    } catch {
      // 存储被禁用时只是不记忆，不影响本次会话。
    }
    return next
  })
}

// 会话没手动改过就跟着设置走：设置改默认值，没动过的会话立刻跟上，动过的保持用户的选择。
//
// resolve* 是纯函数（组件里传 $voicePrefs[sid] 进来，才能建立响应式依赖）；
// effective* 是给非组件场景（测试、脚本）用的取数版本。两者共用同一份判断。
export function resolveAutoRead(prefs: VoicePrefs | undefined, globalDefault: boolean): boolean {
  return prefs?.auto === undefined ? globalDefault : prefs.auto
}

export function resolveVoice(prefs: VoicePrefs | undefined, globalVoice: string): string {
  return prefs?.voice ?? globalVoice
}

export function effectiveAutoRead(sid: string, globalDefault: boolean): boolean {
  return resolveAutoRead(sessionVoicePrefs(sid), globalDefault)
}

export function effectiveVoice(sid: string, globalVoice: string): string {
  return resolveVoice(sessionVoicePrefs(sid), globalVoice)
}

// 没有会话时（落地页）那个开关改的是"新会话的默认值"，也就是设置里的同一项。
export async function setGlobalAutoRead(on: boolean): Promise<void> {
  const prev = get(capabilitySnapshot).tts
  const next = { ...prev, auto_read: on }
  capabilitySnapshot.update((s) => ({ ...s, tts: next }))
  try {
    await api.updateCapabilities({ tts: next })
  } catch (e) {
    // 失败回滚，别让界面显示一个后端没接受的默认值。
    capabilitySnapshot.update((s) => ({ ...s, tts: prev }))
    throw e
  }
}

// ── 播放（全局唯一，保证 chip 与消息按钮状态一致）────────────────────────────

export const ttsPlaying = writable<string | null>(null)
export const ttsLoading = writable<string | null>(null)

let audio: HTMLAudioElement | null = null
let objectURL: string | null = null

export function stopSpeaking(): void {
  if (audio) {
    audio.onended = null
    audio.pause()
    audio.src = ''
  }
  if (objectURL) {
    URL.revokeObjectURL(objectURL)
    objectURL = null
  }
  audio = null
  ttsPlaying.set(null)
}

// 同一条再点一次 = 停（图标会变成暂停，必须真的能停）。
export async function speak(id: string, text: string, opts: { voice?: string } = {}): Promise<void> {
  const body = (text ?? '').trim()
  if (!body) return
  if (get(ttsPlaying) === id) {
    stopSpeaking()
    return
  }
  stopSpeaking()
  ttsLoading.set(id)
  try {
    const { blob } = await api.ttsSpeak(body, opts.voice ? { voice: opts.voice } : {})
    objectURL = URL.createObjectURL(blob)
    if (!audio) audio = new Audio()
    audio.src = objectURL
    audio.onended = () => stopSpeaking()
    ttsPlaying.set(id)
    await audio.play()
  } catch (e) {
    stopSpeaking()
    throw e
  } finally {
    ttsLoading.set(null)
  }
}

// 试听用固定 id，免得和任何真实消息的播放状态打架。
export const PREVIEW_ID = '__tts_preview__'
