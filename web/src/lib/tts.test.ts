import { beforeEach, describe, expect, it } from 'vitest'
import { get } from 'svelte/store'
import {
  capabilitySnapshot, effectiveAutoRead, effectiveVoice, modelCan,
  sessionVoicePrefs, setSessionVoicePrefs, stopSpeaking, ttsPlaying,
} from './tts'

// 三层优先级是这次改动的核心：设置给默认，会话给当场选择，模型给自身能力。
// 这三件事各自错了都会表现出"按钮乱跳/该说的不说"，所以逐条钉住。
// 每个用例用独立 session id，避免共享的 store 互相影响。

describe('capability snapshot', () => {
  it('未加载时任何模型都不可用（宁可少一个按钮，也不给假按钮）', () => {
    capabilitySnapshot.set({ channels: [], tts: {}, resolved: {}, loaded: false, error: '' })
    expect(modelCan('anything', 'tts')).toBe(false)
  })

  it('按模型返回解析后的能力', () => {
    capabilitySnapshot.set({
      channels: [],
      tts: {},
      resolved: {
        'deepseek-flash': { search: true, tts: true, ocr: false },
        'local-qwen': { search: false, tts: false, ocr: true },
      },
      loaded: true,
      error: '',
    })
    expect(modelCan('deepseek-flash', 'tts')).toBe(true)
    expect(modelCan('deepseek-flash', 'ocr')).toBe(false)
    expect(modelCan('local-qwen', 'tts')).toBe(false)
    expect(modelCan('local-qwen', 'ocr')).toBe(true)
    expect(modelCan('not-configured', 'tts')).toBe(false)
  })
})

describe('session voice prefs', () => {
  beforeEach(() => localStorage.clear())

  it('没手动改过就跟着设置的默认值', () => {
    expect(effectiveAutoRead('sess-default', true)).toBe(true)
    expect(effectiveAutoRead('sess-default', false)).toBe(false)
  })

  it('会话内的选择覆盖默认值，且不会串到别的会话', () => {
    setSessionVoicePrefs('sess-a', { auto: false })
    expect(effectiveAutoRead('sess-a', true)).toBe(false)
    expect(effectiveAutoRead('sess-b', true)).toBe(true)
  })

  it('音色同样按会话覆盖', () => {
    setSessionVoicePrefs('sess-voice', { voice: 'tide' })
    expect(effectiveVoice('sess-voice', 'stella')).toBe('tide')
    expect(effectiveVoice('sess-other', 'stella')).toBe('stella')
    expect(sessionVoicePrefs('sess-voice').voice).toBe('tide')
  })

  it('选择会写进 localStorage（重开应用还在）', () => {
    setSessionVoicePrefs('sess-persist', { auto: true, voice: 'nova' })
    expect(localStorage.getItem('atlr.ttsPrefs') ?? '').toContain('nova')
  })
})

describe('playback state', () => {
  it('没有在播时 stopSpeaking 不会把状态弄乱', () => {
    stopSpeaking()
    expect(get(ttsPlaying)).toBe(null)
  })
})
