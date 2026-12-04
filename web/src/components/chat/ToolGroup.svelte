<script lang="ts">
  import { tick } from 'svelte'
  import { t, tr } from '../../lib/i18n'
  import { activeSessionId, showToast, agentRunTrails } from '../../lib/stores'
  import { vizSettings } from '../../lib/music'
  import type { SubAgentState, WorkflowTrailState } from '../../lib/stores'
  import { ws } from '../../lib/ws'
  import * as api from '../../lib/api'
  import { toolOpenState, applyToolToggle, keepOpenAction } from '../../lib/toolFold'
  import { groupElapsed } from '../../lib/groupElapsed'
  import { sanitizeSpec, READ_ONLY_NODE_TYPES } from '../../lib/genui/guard'
  import GenuiBlock from '../genui/GenuiBlock.svelte'
  import AgentTrail from './AgentTrail.svelte'

  // Tracks which overwrite-undo buttons have already fired, keyed by tool id.
  let undone = $state<Record<string, boolean>>({})

  // Tool ids whose command was just copied, so the button can acknowledge it.
  let copied = $state<Record<string, boolean>>({})
  // Live acknowledgement timers, keyed by tool id: a second click has to cancel
  // the first one's timer, or it clears the checkmark the second click just set.
  const copyTimers: Record<string, ReturnType<typeof setTimeout>> = {}

  async function copyCommand(cmd: string, toolId: string) {
    try {
      await navigator.clipboard.writeText(cmd)
    } catch {
      // Undefined outside a secure context (plain-HTTP LAN serve), or denied.
      showToast(tr('tools.copy_failed'), 'error')
      return
    }
    copied = { ...copied, [toolId]: true }
    clearTimeout(copyTimers[toolId])
    copyTimers[toolId] = setTimeout(() => { copied = { ...copied, [toolId]: false } }, 1500)
  }

  // Undo an overwrite: restore the pre-write version from the trash, moving the
  // just-written file into the trash first so the undo itself is reversible.
  async function undoOverwrite(undoId: string, toolId: string) {
    try {
      const res = await api.restoreTrash(undoId, 'backup')
      if (res.ok) {
        undone = { ...undone, [toolId]: true }
        showToast(tr('tools.undo_done'), 'success')
      }
    } catch (e: any) {
      showToast(`Undo failed: ${e.message}`, 'error')
    }
  }
  // A collapsible group of tool calls for one agent turn.
  // Accepts optional `tools` + `streaming` props for real data;
  // falls back to static prototype content when called without props.

  let { tools = null, streaming: groupStreaming = false }: {
    tools?: any[] | null,
    streaming?: boolean,
  } = $props()

  // Trails claimed by agent_id / run_id from the tool result's ui_payload —
  // the full sub-agent / workflow output, hydrated from the server and kept
  // current by the live event stream (see stores.agentRunTrails).
  let sessionTrails = $derived($agentRunTrails[$activeSessionId ?? ''])
  function subAgentTrail(tool: any): SubAgentState | undefined {
    const id = tool.ui_payload?.agent_id
    return id ? sessionTrails?.subAgents?.[id] : undefined
  }
  function workflowTrail(tool: any): WorkflowTrailState | undefined {
    const id = tool.ui_payload?.run_id
    return id ? sessionTrails?.workflows?.[id] : undefined
  }

  // Fold overrides for the nested workflow-agent rows, keyed
  // "runId/agentId" — driven only by the native <details> toggle, with the
  // override dropped when it realigns with the status default, so re-renders
  // re-asserting `open` can't swallow or invert a user's fold (same policy
  // as toolFold / SubAgentsCard / WorkflowsCard).
  let wfAgentFolds = $state<Record<string, boolean>>({})

  function wfAgentOpen(key: string, dflt: boolean): boolean {
    return wfAgentFolds[key] ?? dflt
  }

  function onWfAgentToggle(key: string, dflt: boolean, open: boolean) {
    if (open === dflt) {
      if (key in wfAgentFolds) {
        const next = { ...wfAgentFolds }
        delete next[key]
        wfAgentFolds = next
      }
    } else if (wfAgentFolds[key] !== open) {
      wfAgentFolds = { ...wfAgentFolds, [key]: open }
    }
  }

  function promoteTerminal() {
    const sid = $activeSessionId
    if (sid) ws.promoteSyncTerminal(sid)
  }

  const TOOL_ICONS: Record<string, string> = {
    grep: 'ant-design:search-outlined',
    glob: 'ant-design:search-outlined',
    read_file: 'ant-design:file-text-outlined',
    edit_file: 'ant-design:edit-outlined',
    write_file: 'ant-design:edit-outlined',
    bash: 'ant-design:code-outlined',
    terminal: 'ant-design:code-outlined',
    web_search: 'ant-design:global-outlined',
    web_fetch: 'ant-design:global-outlined',
    remember: 'ant-design:save-outlined',
    sub_agent: 'ant-design:partition-outlined',
    launch_agent: 'ant-design:partition-outlined',
  }

  function toolIcon(name: string): string {
    return TOOL_ICONS[name] ?? 'ant-design:tool-outlined'
  }

  // Localized card titles for well-known tools; anything else (MCP tools,
  // future additions) keeps its raw mono name, which is at least exact.
  const TOOL_TITLE_KEYS: Record<string, string> = {
    read_file: 'tools.title.read_file',
    write_file: 'tools.title.write_file',
    edit_file: 'tools.title.edit_file',
    terminal: 'tools.title.terminal',
    bash: 'tools.title.bash',
    grep: 'tools.title.grep',
    glob: 'tools.title.glob',
    web_search: 'tools.title.web_search',
    web_fetch: 'tools.title.web_fetch',
    remember: 'tools.title.remember',
    sub_agent: 'tools.title.sub_agent',
    launch_agent: 'tools.title.launch_agent',
    browser: 'tools.title.browser',
    todo_write: 'tools.title.todo_write',
    todowrite: 'tools.title.todo_write',
    skill: 'tools.title.skill',
  }

  // Build a friendly one-line summary of a tool's arguments instead of dumping
  // raw JSON. Falls back to compact JSON for unknown shapes.
  function argSummary(name: string, args: any): string {
    let a = args
    if (typeof a === 'string') {
      const s = a.trim()
      if (s.startsWith('{') || s.startsWith('[')) {
        try { a = JSON.parse(s) } catch { return s }
      } else {
        return s
      }
    }
    if (!a || typeof a !== 'object') return a == null ? '' : String(a)
    // Pick the most meaningful field per tool.
    const pick = (...keys: string[]) => {
      for (const k of keys) if (a[k] != null && a[k] !== '') return String(a[k])
      return ''
    }
    switch (name) {
      case 'web_search': return pick('query', 'q')
      case 'web_fetch':  return pick('url')
      // browser is a multiplexed tool: the sub-command (action) is the headline
      // — "replay zhihu-publish {…}" not a bare recording name or raw JSON —
      // followed by that action's salient argument.
      case 'browser': {
        const act = pick('action')
        if (!act) {
          const compact = JSON.stringify(a)
          return compact.length > 80 ? compact.slice(0, 77) + '…' : compact
        }
        const sel = a.frame ? `${a.frame} >>> ${pick('selector')}` : pick('selector')
        let detail = ''
        switch (act) {
          case 'navigate': detail = pick('url'); break
          case 'click': case 'hover': case 'clear': case 'scroll': case 'download':
            detail = sel; break
          case 'wait':
            detail = sel || (a.network_idle ? 'network idle' : (a.timeout_ms ? `${a.timeout_ms}ms` : '')); break
          case 'type':
            detail = sel + (a.text ? ` "${a.text}"` : ''); break
          case 'select':
            detail = sel + (a.value ? ` "${a.value}"` : ''); break
          case 'key': detail = pick('keys'); break
          case 'eval': detail = pick('js'); break
          case 'upload':
            detail = Array.isArray(a.files) && a.files.length ? a.files.join(', ') : sel; break
          case 'select_page':
            detail = a.index != null ? `#${a.index}` : ''; break
          case 'replay': case 'run_skill': {
            detail = pick('name')
            if (a.params && typeof a.params === 'object' && Object.keys(a.params).length) {
              detail += ' ' + JSON.stringify(a.params)
            }
            break
          }
          case 'record_start': case 'record_stop': case 'record_cancel':
            detail = pick('name'); break
          // observe / screenshot / ax / cookies / pages / back / close:
          // the action name alone says it all.
        }
        return detail ? `${act}  ${detail}` : act
      }
      case 'grep':       return pick('pattern', 'query') + (a.path ? `  ${a.path}` : '')
      case 'glob':       return pick('pattern', 'glob')
      case 'read_file': case 'write_file': case 'edit_file':
        return pick('path', 'file', 'filename')
      case 'bash': case 'terminal':
        return pick('command', 'cmd')
      case 'remember':   return pick('content', 'text', 'name')
      default: {
        const v = pick('query', 'path', 'command', 'url', 'name', 'pattern')
        if (v) return v
        const compact = JSON.stringify(a)
        return compact.length > 80 ? compact.slice(0, 77) + '…' : compact
      }
    }
  }

  // Pretty-print a result string when it is JSON; otherwise return as-is.
  function prettyResult(result: any): string {
    if (result == null) return ''
    if (typeof result !== 'string') {
      try { return JSON.stringify(result, null, 2) } catch { return String(result) }
    }
    const s = result.trim()
    if (s.startsWith('{') || s.startsWith('[')) {
      try { return JSON.stringify(JSON.parse(s), null, 2) } catch { return result }
    }
    return result
  }

  // web_search ui_payload → structured result list (title + url).
  function searchResults(tool: any): Array<{ title: string; url: string }> | null {
    const p = tool.ui_payload
    let arr: any = null
    if (p && Array.isArray(p.results)) arr = p.results
    else if (typeof tool.result === 'string') {
      try { const j = JSON.parse(tool.result); if (Array.isArray(j.results)) arr = j.results } catch { /* not json */ }
    }
    if (!arr) return null
    return arr.map((r: any) => ({
      title: r.title ?? r.name ?? r.url ?? '(untitled)',
      url: r.url ?? r.link ?? '',
    })).filter((r: any) => r.title || r.url)
  }

  // web_search ui_payload → which backend answered. 'duckduckgo' / 'bing' mean
  // the zero-key HTML-scrape path, whose results are markedly worse than a real
  // index; naming it is the only signal the user gets that a (free) key would
  // help. Mirrors the TUI card's dim meta — see cmd/octo/toolcards.go.
  function searchProvider(tool: any): string {
    const p = tool.ui_payload
    if (p && typeof p.provider === 'string') return p.provider
    if (typeof tool.result === 'string') {
      try { const j = JSON.parse(tool.result); if (typeof j.provider === 'string') return j.provider } catch { /* not json */ }
    }
    return ''
  }
  function searchScraped(tool: any): boolean {
    const p = searchProvider(tool)
    return p === 'duckduckgo' || p === 'bing'
  }

  // Per-tool right-aligned meta count ("12 matches" / "64 lines" / …), derived
  // from the result/payload since the server sends no explicit counter.
  function nonEmptyLines(s: string): number {
    return s ? s.split('\n').filter(l => l.trim() !== '').length : 0
  }
  function count(n: number, one: string, many: string): string {
    return `${n} ${n === 1 ? one : many}`
  }
  // What a grep output line means depends on the mode: a matching line
  // (content), a file (files_with_matches) or a "path:N" tally (count). With
  // context on, match and context lines can't be told apart reliably — a path
  // or the line itself may contain ":12:" — so that case reports lines. Past
  // the cap the server appends a marker naming the real total.
  function grepMeta(tool: any, res: string): string {
    if (res === '(no matches)') return '0 matches'
    let a = tool.args
    if (typeof a === 'string') { try { a = JSON.parse(a) } catch { a = null } }
    if (!a || typeof a !== 'object') a = {}
    const trunc = res.match(/\n\[truncated to first \d+ of (\d+) lines/)
    const shown = (trunc ? res.slice(0, trunc.index) : res)
      .split('\n').filter(l => l.trim() !== '' && l !== '--')
    const total = trunc ? Number(trunc[1]) : shown.length
    switch (a.mode) {
      case 'files_with_matches': return count(total, 'file', 'files')
      case 'count': {
        const sum = shown.reduce((n, l) => n + (Number(l.match(/(\d+)$/)?.[1]) || 0), 0)
        return trunc ? `${sum}+ matches` : count(sum, 'match', 'matches')
      }
    }
    const hasContext = ['context_lines', 'before', 'after'].some(k => Number(a[k]) > 0)
    return hasContext ? count(total, 'line', 'lines') : count(total, 'match', 'matches')
  }
  function toolMeta(tool: any): string {
    if (!tool.done || tool.error) return ''
    const res = typeof tool.result === 'string' ? tool.result : ''
    switch (tool.name) {
      case 'web_search': {
        const r = searchResults(tool)
        if (!r) return ''
        const provider = searchProvider(tool)
        return provider ? `${count(r.length, 'result', 'results')} · ${provider}` : count(r.length, 'result', 'results')
      }
      case 'grep':       return res ? grepMeta(tool, res) : ''
      case 'read_file':  return res ? count(nonEmptyLines(res), 'line', 'lines') : ''
      case 'bash': case 'terminal': {
        const out = (tool.stdout && tool.stdout.length) ? tool.stdout.join('\n') : res
        return out ? count(nonEmptyLines(out), 'line', 'lines') : ''
      }
      case 'edit_file': {
        const diff = tool.ui_payload?.diff
        if (!diff) return ''
        const changes = diff.split('\n').filter((l: string) => l.startsWith('+') || l.startsWith('-')).length
        return changes ? count(changes, 'change', 'changes') : ''
      }
      case 'write_file': {
        const p = tool.ui_payload
        if (!p) return ''
        const lines = p.line_count ? count(p.line_count, 'line', 'lines') : ''
        const b = p.size_bytes ?? 0
        const bytes = b < 1024 ? `${b} B` : `${(b / 1024).toFixed(1)} KB`
        return [lines, bytes].filter(Boolean).join(' · ')
      }
      default: return ''
    }
  }

  // web_fetch returns the page body as a normal result even when the target
  // responded with an HTTP error — the tool succeeded, the page didn't. Detect
  // that "Warning: Target URL returned error NNN" line so the card can show it
  // as a warning instead of a green check + plain text.
  function fetchError(tool: any): string | null {
    if (tool.name !== 'web_fetch' || tool.error) return null
    const r = typeof tool.result === 'string' ? tool.result : ''
    const m = r.match(/Target URL returned error\s*([0-9]{3}[^\n]*)/i)
    return m ? m[1].trim() : null
  }

  // The command a terminal/bash call ran. The header line only ever shows it
  // ellipsized to one 11px line, and terminal commands carry their meaning at
  // the END (`cd <long path> && the-thing-that-matters`), so expanding a card
  // used to lose the command entirely — output with no idea what produced it.
  //
  // Read from args rather than the header's `tool.summary || …`: summary is a
  // label slot no producer fills today, and if one ever does it will be a
  // shortened label — the body wants the command as run.
  function terminalCommand(tool: any): string {
    if (tool.name !== 'terminal' && tool.name !== 'bash') return ''
    return tool.args ? argSummary(tool.name, tool.args) : ''
  }

  // The header shows arguments on one ellipsized line, with the whole text only
  // in a hover `title` — which touch screens never show, so an MCP call's input
  // was unreadable on a phone (#2723). Expanding a card now prints the full
  // arguments above the result. Skipped only when the body branch this card
  // actually renders already presents the input: terminal's command block, the
  // todo checklist, an edit diff, a write preview, rendered UI. Keyed on the
  // branch's own condition, not the tool name, so a card that falls back to the
  // plain result (unparseable todos, a write with no preview) still shows it.
  // Sub-agent/workflow trails show steps, not the prompt or script — no skip.
  function fullArgs(tool: any): string {
    if (terminalCommand(tool) || todoItems(tool) || tool.ui_payload?.diff
      || tool.ui_payload?.spec || (tool.name === 'write_file' && tool.ui_payload?.preview != null)) return ''
    const text = prettyResult(tool.args).trim()
    return ['', '{}', '[]', 'null', '""'].includes(text) ? '' : text
  }

  // A non-zero exit is not a tool error either — terminal reports it via the
  // structured ui_payload.status rather than tool.error, and appends a
  // trailing "[exit: …]" marker to the output (internal/tools/terminal.go).
  // Without this, a failed command got the same green check as a success,
  // with the marker buried behind the fold.
  function terminalFailure(tool: any): string | null {
    const p = tool.ui_payload
    if (!p || p.type !== 'terminal' || p.status !== 'failed' || tool.error) return null
    const src = typeof tool.result === 'string' ? tool.result
      : (typeof p.output_preview === 'string' ? p.output_preview : '')
    const m = src.match(/\[exit: ([^\]]+)\]\s*$/)
    if (!m) return 'failed'
    // The marker embeds Go's *exec.ExitError.Error() text verbatim: a normal
    // nonzero exit reads "exit status N" (not a bare "N"), a killed process
    // reads "signal: NAME". Strip the verbose "exit status" wrapper down to
    // "exit N"; "signal: NAME" already reads fine standalone.
    const reason = m[1].trim()
    const code = reason.match(/^exit status (\d+)$/)
    return code ? `exit ${code[1]}` : reason
  }

  // Per-tool open/closed override, seeded by the default (see lib/toolFold).
  // Binding <details open> straight to the default would let every streaming
  // re-render revert a manual collapse of the auto-opened last tool.
  let toolOpen = $state<Record<string, boolean>>({})
  // Whole-turn fold for the process-tree view: the root line is clickable and
  // hides every call row under it, the way the plugin's function scope folds.
  let groupOpen = $state(true)

  // The default open state collapses the last card the instant the group stops
  // running (defaultToolOpen is false once streaming ends). Bound straight to
  // <details open>, that collapse yanked the page around right as the user was
  // reading the output — so on the running->not-running edge the last card is
  // *pinned* open instead and simply stays expanded.
  //
  // "Stops running" means no in-flight tool in the group right now — usually
  // the turn finishing, but the same dip also happens between sequential tool
  // rounds inside one turn (result received, next call still an LLM round-trip
  // away). When the next round starts, the 'clear' branch in keepOpenAction
  // drops the pins, so the previous card collapses as the new last tool opens —
  // the same handoff as mid-turn.
  //
  // A user click still closes a pinned card instantly (onToggle drops the pin);
  // keepOpenAction skips a card the user holds an explicit override on.
  //
  // This must be $effect.pre, not $effect: a post-DOM effect would let the
  // running->false render close the <details> first and force it back open a
  // flush later. That reopen fires a toggle whose open=true diverges from the
  // now-false default, so applyToolToggle would record it as a user "keep
  // open" override — which the 'clear' on the next round could not collapse.
  // Running before the DOM update keeps `open` true continuously, so no toggle
  // fires at all.
  let pinnedIds = $state<Record<string, boolean>>({})
  let prevRunning: boolean | undefined
  $effect.pre(() => {
    const ts = tools ?? []
    if (ts.length === 0) return
    const running = ts.some((t) => !t.done && !t.error)
    const action = keepOpenAction(prevRunning, running, ts, toolOpen, Object.keys(pinnedIds).length)
    prevRunning = running
    if (action?.kind === 'pin') {
      pinnedIds = { ...pinnedIds, [action.id]: true }
    } else if (action?.kind === 'clear') {
      pinnedIds = {}
    }
  })

  // Toggle handler that is pin-aware: while a card is pinned open, the only
  // genuine toggle is the user clicking to collapse it — drop the pin so the
  // native close sticks, and record no override either way (the pinned state
  // must never be mistaken for a user choice).
  function onToggle(tool: any, lastId: string | undefined, running: boolean, open: boolean) {
    if (pinnedIds[tool.id]) {
      if (!open) {
        const next = { ...pinnedIds }
        delete next[tool.id]
        pinnedIds = next
      }
      return
    }
    applyToolToggle(toolOpen, tool, lastId, running, open)
  }

  // todo_write renders its checklist from the tool args.
  function todoItems(tool: any): Array<{ status: string; content: string }> | null {
    if (tool.name !== 'todo_write' && tool.name !== 'todowrite') return null
    let a = tool.args
    if (typeof a === 'string') { try { a = JSON.parse(a) } catch { return null } }
    const list = a?.todos ?? a?.items ?? (Array.isArray(a) ? a : null)
    if (!Array.isArray(list)) return null
    return list.map((t: any) => ({ status: t.status ?? 'pending', content: t.content ?? t.text ?? String(t) }))
  }

  // ── Process tree: the plugin's classic curved tree ─────────────────────────
  // Reference shape (docs/images/tree-classic.png + the restored HTML):
  //   - a collapsible prose header ("运行了命令，读取了文件");
  //   - a vertical trunk with circular scope nodes;
  //   - long bezier branches to a glyph, a serif tool label, then a description;
  //   - nested calls fan out from their parent node;
  //   - failures get a red dot glyph and a red pill badge.
  // One row per call, no cards. Expanding a row reveals the raw output below.
  const PT_ARG_KEYS: Record<string, string[]> = {
    read_file: ['path'],
    write_file: ['path'],
    edit_file: ['path'],
    glob: ['pattern', 'path'],
    grep: ['pattern', 'path'],
    terminal: ['command'],
    bash: ['command'],
    web_fetch: ['url'],
    web_search: ['query'],
    sub_agent: ['prompt', 'task'],
    launch_agent: ['prompt', 'task'],
    workflow: ['name', 'prompt'],
    remember: ['content', 'text'],
    render_ui: ['title'],
    skill: ['name'],
  }

  const PT_LABELS: Record<string, string> = {
    terminal: '命令', bash: '命令', read_file: '读取', write_file: '写入',
    edit_file: '编辑', glob: '查找', grep: '搜索', web_fetch: '抓取',
    web_search: '联网', sub_agent: '子代理', launch_agent: '子代理',
    workflow: '工作流', todo_write: '待办', remember: '记忆',
    render_ui: '界面', skill: '技能',
  }

  const PT_GLYPHS: Record<string, string> = {
    terminal: 'lucide:terminal', bash: 'lucide:terminal',
    read_file: 'lucide:file-text', write_file: 'lucide:pencil',
    edit_file: 'lucide:pencil', glob: 'lucide:folder-search',
    grep: 'lucide:search', web_fetch: 'lucide:globe',
    web_search: 'lucide:search', sub_agent: 'lucide:code',
    launch_agent: 'lucide:code', workflow: 'lucide:workflow',
    todo_write: 'lucide:list-checks', remember: 'lucide:save',
    render_ui: 'lucide:layout-dashboard', skill: 'lucide:sparkles',
  }

  function ptLabel(tool: any): string {
    const known = PT_LABELS[tool?.name]
    if (known) return known
    const raw = String(tool?.name || 'Tool')
    return raw.charAt(0).toUpperCase() + raw.slice(1)
  }

  function ptGlyph(tool: any): string {
    return PT_GLYPHS[tool?.name] ?? 'lucide:wrench'
  }

  function argObject(tool: any): Record<string, any> | null {
    let a = tool?.args
    if (typeof a === 'string') {
      try { a = JSON.parse(a) } catch { return null }
    }
    return a && typeof a === 'object' && !Array.isArray(a) ? a : null
  }

  /** First meaningful argument — the one-line description under the label. */
  function ptDesc(tool: any): string {
    const a = argObject(tool)
    if (!a) return ''
    const keys = PT_ARG_KEYS[tool.name]
      ?? Object.keys(a).filter((k) => typeof a[k] === 'string').slice(0, 1)
    for (const k of keys) {
      const raw = a[k]
      if (raw === undefined || raw === null || raw === '') continue
      let text = typeof raw === 'string' ? raw
        : Array.isArray(raw) ? `${raw.length} 项`
          : typeof raw === 'object' ? JSON.stringify(raw) : String(raw)
      text = text.replace(/\s+/g, ' ').trim()
      return text.length > 150 ? `${text.slice(0, 150)}…` : text
    }
    return ''
  }

  /** Nested sub-agent step description, from the step's raw input object. */
  function ptStepDesc(st: any): string {
    const input = st?.input
    if (!input || typeof input !== 'object') return ''
    const keys = PT_ARG_KEYS[st.name]
      ?? Object.keys(input).filter((k) => typeof input[k] === 'string').slice(0, 1)
    for (const k of keys) {
      const raw = input[k]
      if (raw === undefined || raw === null || raw === '') continue
      const text = String(raw).replace(/\s+/g, ' ').trim()
      return text.length > 130 ? `${text.slice(0, 130)}…` : text
    }
    return ''
  }

  /** The header's prose summary, mirroring the plugin's "运行了命令，读取了文件". */
  function ptSummary(tools: any[]): string {
    const verbs: string[] = []
    const add = (v: string) => { if (!verbs.includes(v)) verbs.push(v) }
    for (const t of tools) {
      switch (t.name) {
        case 'terminal': case 'bash': add('运行了命令'); break
        case 'read_file': case 'glob': case 'grep': add('读取了文件'); break
        case 'write_file': case 'edit_file': add('修改了文件'); break
        case 'web_fetch': case 'web_search': add('访问了网页'); break
        case 'sub_agent': case 'launch_agent': case 'workflow': add('调用了子代理'); break
        default: add('调用了工具')
      }
    }
    return verbs.join('，') || '调用了工具'
  }

  /** Red failure pill: the shortest readable reason (e.g. "exit 1"). */
  function ptBadge(tool: any, fErr: string | null, tErr: string | null): string {
    const src = tErr || tool?.error || fErr || ''
    if (!src) return ''
    const first = String(src).split('\n').map((l: string) => l.trim()).find(Boolean) ?? ''
    return first.length > 60 ? `${first.slice(0, 60)}…` : first
  }

  // ── SVG wires ──────────────────────────────────────────────────────────────
  // The plugin draws its branches as an absolutely-positioned SVG layer sized
  // to the rows. Measuring live DOM keeps the curves attached while output
  // panels expand; a ResizeObserver re-runs it on height changes.
  let procBody = $state<HTMLElement | null>(null)
  let wiresSvg = $state<SVGSVGElement | null>(null)
  let wiresFirstDraw = true

  function redrawWires(): void {
    const body = procBody
    const canvas = wiresSvg
    if (!body || !canvas) return
    const w = body.offsetWidth
    const h = body.offsetHeight
    if (w <= 0 || h <= 0) return
    const NS = 'http://www.w3.org/2000/svg'
    canvas.setAttribute('viewBox', `0 0 ${w} ${h}`)
    canvas.setAttribute('width', String(w))
    canvas.setAttribute('height', String(h))
    canvas.innerHTML = ''
    const mk = (tag: string, attrs: Record<string, string | number>) => {
      const el = document.createElementNS(NS, tag)
      for (const k in attrs) el.setAttribute(k, String(attrs[k]))
      canvas.appendChild(el)
      return el
    }
    const TRUNK_X = 10
    mk('path', { class: 'pt-trunk', d: `M ${TRUNK_X} 3 V ${h - 4}` })
    const box = body.getBoundingClientRect()
    const rows = body.querySelectorAll<HTMLElement>('[data-pt-row]')
    let lastGroupY = 0
    rows.forEach((row) => {
      const glyph = row.querySelector<HTMLElement>('.pt-glyph')
      const rr = row.getBoundingClientRect()
      const y = rr.top - box.top + rr.height / 2
      const gx = glyph
        ? glyph.getBoundingClientRect().left - box.left - 4
        : TRUNK_X + 40
      if (row.dataset.ptRow === 'group') {
        mk('circle', { class: 'pt-node', cx: TRUNK_X, cy: y, r: 3.5 })
        mk('path', {
          class: 'pt-branch',
          d: `M ${TRUNK_X} ${y} C ${TRUNK_X + 16} ${y + 5}, ${Math.max(TRUNK_X + 12, gx - 22)} ${y + 3}, ${gx} ${y}`,
        })
        lastGroupY = y
      } else {
        const dy = y - lastGroupY
        mk('path', {
          class: 'pt-branch',
          d: `M ${TRUNK_X} ${lastGroupY} C ${TRUNK_X} ${lastGroupY + dy * 0.55}, ${Math.max(TRUNK_X + 10, gx - 30)} ${y - 14}, ${gx} ${y}`,
        })
      }
    })
    if (wiresFirstDraw) {
      wiresFirstDraw = false
      canvas.querySelectorAll('path').forEach((p, i) => {
        const el = p as SVGPathElement
        const len = el.getTotalLength()
        el.style.strokeDasharray = String(len)
        el.style.strokeDashoffset = String(len)
        el.style.transition = `stroke-dashoffset .55s ease ${i * 45}ms`
      })
      requestAnimationFrame(() => requestAnimationFrame(() => {
        canvas.querySelectorAll('path').forEach((p) => {
          (p as SVGPathElement).style.strokeDashoffset = '0'
        })
      }))
    }
  }

  // Re-draw after any render that can move rows: new tools, folds, expanded
  // output panels, sub-agent trail updates.
  $effect(() => {
    void tools
    void groupOpen
    void toolOpen
    void pinnedIds
    void sessionTrails
    void $vizSettings.processTree
    void tick().then(redrawWires)
  })

  $effect(() => {
    const body = procBody
    if (!body || typeof ResizeObserver === 'undefined') return
    const ro = new ResizeObserver(() => redrawWires())
    ro.observe(body)
    const onResize = () => redrawWires()
    window.addEventListener('resize', onResize)
    return () => { ro.disconnect(); window.removeEventListener('resize', onResize) }
  })

  // Long output is NOT truncated: every body renders in full and its container
  // is capped at ~10 lines with a scrollbar (see the max-height rules below).
  // For terminal/bash the scroll starts pinned to the BOTTOM — errors and
  // summaries land at the end of shell output, not the top (#1106) — and stays
  // pinned while streaming until the user scrolls up.
  function pinBottom(node: HTMLElement) {
    let userScrolled = false
    const onScroll = () => {
      userScrolled = node.scrollHeight - node.scrollTop - node.clientHeight > 24
    }
    node.addEventListener('scroll', onScroll)
    const obs = new MutationObserver(() => {
      if (!userScrolled) node.scrollTop = node.scrollHeight
    })
    obs.observe(node, { childList: true, characterData: true, subtree: true })
    node.scrollTop = node.scrollHeight
    return {
      destroy() {
        obs.disconnect()
        node.removeEventListener('scroll', onScroll)
      },
    }
  }
</script>

{#if tools !== null && tools.length > 0}
  <!-- Real data rendering -->
  {@const lastId = tools[tools.length - 1]?.id}
  <!-- "running" reflects whether a tool is still in flight, NOT the group's
       message-level `streaming` flag: that flag stays true until the whole turn
       completes (finishAllTools), so a group whose tools all finished — or one
       rebuilt done-but-streaming on reconnect replay — would otherwise show a
       perpetual "running". -->
  {@const anyRunning = tools.some((t) => !t.done && !t.error)}
  {@const groupTime = groupElapsed(tools)}
  <div class="tool-group" class:pt={$vizSettings.processTree}>
    {#if $vizSettings.processTree}
      <!-- The plugin's section header: a prose summary and one fold for the
           whole turn, not a card title. -->
      <button
        type="button"
        class="pt-head"
        aria-expanded={groupOpen}
        onclick={() => { groupOpen = !groupOpen; void tick().then(redrawWires) }}
      >
        <iconify-icon
          icon="lucide:chevron-down"
          width="15"
          class="pt-head-chev"
          class:folded={!groupOpen}
        ></iconify-icon>
        <span class="pt-head-text">{ptSummary(tools)}</span>
        {#if anyRunning}
          <span class="pt-head-run">运行中…</span>
        {:else if groupTime}
          <span class="pt-head-time">{groupTime}</span>
        {/if}
      </button>
    {:else}
      <div class="group-header">
        <iconify-icon icon="ant-design:tool-outlined" width="14" style="color:var(--text-tertiary)"></iconify-icon>
        <span class="hdr-label">{$t(tools.length === 1 ? 'tools.n_used_one' : 'tools.n_used').replace('{n}', String(tools.length))}</span>
        {#if anyRunning}
          <span style="margin-left:auto;display:flex;align-items:center;gap:5px;font-size:12px;color:var(--blue-6)">
            <iconify-icon icon="ant-design:loading-outlined" width="13" style="animation:octo-spin 0.8s linear infinite"></iconify-icon>
            {$t('tools.running')}
          </span>
        {:else if groupTime}
          <span class="hdr-time mono" style="margin-left:auto">{groupTime}</span>
        {/if}
      </div>
    {/if}

    <div class="pt-shell" class:pt-body={$vizSettings.processTree} class:collapsed={$vizSettings.processTree && !groupOpen} bind:this={procBody}>
      {#if $vizSettings.processTree}
        <svg class="pt-wires" bind:this={wiresSvg} aria-hidden="true"></svg>
      {/if}
    <div class="tool-list" class:collapsed={$vizSettings.processTree && !groupOpen}>
    {#each tools as tool, ti (tool.id)}
      {@const meta = toolMeta(tool)}
      {@const todos = todoItems(tool)}
      {@const fErr = fetchError(tool)}
      {@const tErr = terminalFailure(tool)}
      {@const cmdText = terminalCommand(tool)}
      {@const argsText = fullArgs(tool)}
      <!-- Full arg text lives in the DOM either way — the CSS only visually
           ellipsizes it. `title` surfaces the whole thing despite the
           truncation; the header itself is click-to-fold, not selectable. -->
      {@const argText = tool.summary || (tool.args ? argSummary(tool.name, tool.args) : '')}
      {@const rowOpen = toolOpenState(toolOpen, tool, lastId, anyRunning) || !!pinnedIds[tool.id]}
      {@const desc = ptDesc(tool)}
      {@const badge = ptBadge(tool, fErr, tErr)}
      <div
        class="tool-node"
        class:run={!tool.done && !tool.error}
        class:err={!!tool.error || !!tErr}
        class:warn={!!fErr && !tool.error}
        class:ok={tool.done && !tool.error && !fErr && !tErr}
      >
      <details open={rowOpen} ontoggle={(e) => onToggle(tool, lastId, anyRunning, (e.currentTarget as HTMLDetailsElement).open)} class="tool-item">
        {#if $vizSettings.processTree}
          <!-- One classic tree row: glyph · serif label · description · badge.
               The row is its own disclosure, so the raw output still opens
               underneath without turning the tree back into cards. -->
          <summary class="pt-row group" data-pt-row="group" style={`--pti:${ti}`}>
            <span class="pt-glyph" class:err={!!badge}>
              {#if badge}
                <span class="pt-reddot"></span>
              {:else}
                <iconify-icon icon={ptGlyph(tool)} width="13"></iconify-icon>
              {/if}
            </span>
            <b class="pt-label">{ptLabel(tool)}</b>
            <span class="pt-sep">·</span>
            <span class="pt-desc" title={desc}>{desc}</span>
            {#if badge}<span class="pt-badge">{badge}</span>{/if}
            {#if !tool.done && !tool.error}
              <span class="pt-live"><iconify-icon icon="ant-design:loading-outlined" width="11" style="animation:octo-spin 0.8s linear infinite"></iconify-icon></span>
            {/if}
            <iconify-icon icon="lucide:chevron-right" width="12" class="pt-row-chev"></iconify-icon>
          </summary>
        {:else}
        <summary class="tool-summary">
          <iconify-icon icon="lucide:chevron-right" width="13" class="chev" style="color:var(--text-tertiary)"></iconify-icon>
          <span class="tool-well" class:accent={tool.name === 'edit_file' || tool.name === 'write_file'}>
            <iconify-icon icon={toolIcon(tool.name)} width="16"></iconify-icon>
          </span>
          <div class="tool-head">
            <div class="tool-title-row">
              {#if TOOL_TITLE_KEYS[tool.name]}
                <span class="tool-title">{$t(TOOL_TITLE_KEYS[tool.name])}</span>
              {:else}
                <span class="tool-title mono">{tool.name}</span>
              {/if}
              {#if argText}
                <span class="tool-arg mono" title={argText}>{argText}</span>
              {/if}
            </div>
            {#if meta && !fErr && !tErr}<div class="tool-submeta">{meta}</div>{/if}
          </div>
          <span class="tool-status">
            {#if tool.error}
              <span class="st err">
                <iconify-icon icon="ant-design:close-circle-outlined" width="14"></iconify-icon>
                {$t('tools.failed')}
              </span>
            {:else if fErr}
              <span class="st warn">
                <iconify-icon icon="ant-design:warning-outlined" width="14"></iconify-icon>
                {fErr}
              </span>
            {:else if tErr}
              <span class="st warn">
                <iconify-icon icon="ant-design:warning-outlined" width="14"></iconify-icon>
                {tErr}
              </span>
            {:else if tool.done}
              <span class="st ok">
                <iconify-icon icon="lucide:check" width="13"></iconify-icon>
                {$t('tools.done')}
              </span>
            {:else}
              <span class="st run">
                <iconify-icon icon="ant-design:loading-outlined" width="13" style="animation:octo-spin 0.8s linear infinite"></iconify-icon>
                {$t('tools.running')}
                {#if tool.name === 'terminal' || tool.name === 'bash'}
                  <button class="promote-btn" onclick={(e) => { e.preventDefault(); e.stopPropagation(); promoteTerminal() }}>
                    {$t('tools.background')}
                  </button>
                {/if}
              </span>
            {/if}
          </span>
        </summary>
        {/if}

        <div class="tool-body"><div class="tool-body-inner">
        {#if cmdText}
          <!-- The command, in full, above whichever body follows: wrapped
               rather than ellipsized, selectable, and copyable. Rendered for
               every terminal outcome (output, no output, error) so expanding
               a card always answers "what ran?".
               The copy label is built as two whole $t() calls rather than
               $t(cond ? a : b) so i18n.coverage.test.ts's literal-argument
               sweep can see both keys. -->
          {@const copyLabel = copied[tool.id] ? $t('tools.copied') : $t('tools.copy_command')}
          <div class="cmd-block">
            <span class="term-prompt">$</span>
            <code class="cmd-text">{cmdText}</code>
            <button
              type="button"
              class="cmd-copy"
              title={copyLabel}
              aria-label={copyLabel}
              onclick={() => copyCommand(cmdText, tool.id)}
            >
              <iconify-icon icon={copied[tool.id] ? 'lucide:check' : 'lucide:copy'} width="13"></iconify-icon>
            </button>
          </div>
        {/if}
        {#if argsText}
          {@const argsCopyLabel = copied[tool.id] ? $t('tools.copied') : $t('tools.copy_args')}
          <div class="args-block">
            <pre class="args-text">{argsText}</pre>
            <button
              type="button"
              class="cmd-copy"
              title={argsCopyLabel}
              aria-label={argsCopyLabel}
              onclick={() => copyCommand(argsText, tool.id)}
            >
              <iconify-icon icon={copied[tool.id] ? 'lucide:check' : 'lucide:copy'} width="13"></iconify-icon>
            </button>
          </div>
        {/if}
        {#if tool.error}
          <div class="error-output mono">{tool.error}</div>
        {:else if fErr}
          <pre class="warning-output mono">{tool.result}</pre>
        {:else if todos}
          <div class="todo-list">
            {#each todos as step}
              <div class="todo-step">
                {#if step.status === 'completed'}
                  <iconify-icon icon="ant-design:check-circle-outlined" width="14" style="color:var(--success)"></iconify-icon>
                  <span class="todo-done">{step.content}</span>
                {:else if step.status === 'in_progress'}
                  <iconify-icon icon="ant-design:loading-outlined" width="14" style="color:var(--blue-6);animation:octo-spin 0.8s linear infinite"></iconify-icon>
                  <span>{step.content}</span>
                {:else}
                  <iconify-icon icon="lucide:circle" width="14" style="color:var(--text-quaternary)"></iconify-icon>
                  <span class="todo-pending">{step.content}</span>
                {/if}
              </div>
            {/each}
          </div>
        {:else if tool.name === 'sub_agent' && subAgentTrail(tool)}
          {@const trail = subAgentTrail(tool)!}
          {#if $vizSettings.processTree}
            <!-- Nested scope: the sub-agent's own calls fan out from the parent
                 node, one indent further, exactly like the reference's children. -->
            <div class="pt-children">
              {#each trail.steps as st, si}
                {#if st.kind === 'text'}
                  <div class="pt-row think" data-pt-row="think" style={`--pti:${si}`}>
                    <span class="pt-glyph"><iconify-icon icon="lucide:sparkles" width="13"></iconify-icon></span>
                    <b class="pt-label">Think</b>
                    <span class="pt-sep">·</span>
                    <span class="pt-desc">{st.text.replace(/\s+/g, ' ').slice(0, 140)}</span>
                  </div>
                {:else}
                  <div class="pt-row child" data-pt-row="child" style={`--pti:${si}`}>
                    <span class="pt-glyph" class:err={!!st.error}>
                      {#if st.error}
                        <span class="pt-reddot"></span>
                      {:else}
                        <iconify-icon icon={ptGlyph(st)} width="13"></iconify-icon>
                      {/if}
                    </span>
                    <b class="pt-label">{ptLabel(st)}</b>
                    <span class="pt-sep">·</span>
                    <span class="pt-desc">{ptStepDesc(st)}</span>
                    {#if st.error}<span class="pt-badge">失败</span>{/if}
                  </div>
                {/if}
              {/each}
            </div>
          {:else}
            <div class="trail-wrap">
              <AgentTrail steps={trail.steps} running={trail.status === 'running'} result={trail.result ?? ''} />
            </div>
          {/if}
        {:else if tool.name === 'workflow' && workflowTrail(tool)}
          {@const wt = workflowTrail(tool)!}
          <div class="trail-wrap">
            {#each wt.logs.filter(l => !l.startsWith('→ ') && !l.startsWith('✓ ')) as line}
              <div class="wf-log mono">{line}</div>
            {/each}
            {#each wt.agents as a (a.id)}
              <details class="wf-agent" open={wfAgentOpen(wt.id + '/' + a.id, a.status === 'running')}
                ontoggle={(e) => onWfAgentToggle(wt.id + '/' + a.id, a.status === 'running', (e.currentTarget as HTMLDetailsElement).open)}>
                <summary class="wf-agent-summary">
                  {#if a.status === 'running'}
                    <iconify-icon icon="ant-design:loading-outlined" width="12" style="color:var(--blue-6);animation:octo-spin 0.8s linear infinite"></iconify-icon>
                  {:else if a.status === 'error'}
                    <iconify-icon icon="ant-design:close-circle-outlined" width="12" style="color:var(--error)"></iconify-icon>
                  {:else}
                    <iconify-icon icon="ant-design:check-circle-outlined" width="12" style="color:var(--success)"></iconify-icon>
                  {/if}
                  <span class="wf-agent-id mono">{a.id}</span>
                  <span class="wf-agent-label">{a.label}</span>
                </summary>
                <div class="wf-agent-body">
                  <AgentTrail steps={a.steps} running={a.status === 'running'} result={a.reply ?? ''} resultError={a.error ?? ''} />
                </div>
              </details>
            {/each}
          </div>
        {:else if tool.ui_payload?.diff}
          <div class="diff-block">
            {#each tool.ui_payload.diff.split('\n') as line}
              {#if line.startsWith('@@')}
                <div class="diff-hdr mono">{line}</div>
              {:else if line.startsWith('-')}
                <div class="diff-line rm mono">{line}</div>
              {:else if line.startsWith('+')}
                <div class="diff-line add mono">{line}</div>
              {:else}
                <div class="diff-line mono" style="padding:1px 14px;color:var(--text-secondary)">{line}</div>
              {/if}
            {/each}
          </div>
          {#if tool.ui_payload?.undo_id}
            <button class="undo-btn" disabled={undone[tool.id]} onclick={() => undoOverwrite(tool.ui_payload.undo_id, tool.id)}>
              <iconify-icon icon="ant-design:undo-outlined" width="12"></iconify-icon>
              {undone[tool.id] ? $t('tools.undo_done') : $t('tools.undo_overwrite')}
            </button>
          {/if}
        {:else if tool.stdout && tool.stdout.length > 0 && (cmdText || !tool.done)}
          <!-- A terminal's stdout IS its output, so it stays after the command
               ends. Any other tool's stdout (an MCP server's progress reports)
               is only a live view: once done, fall through to the result.
               tool.stdout is already one line per array entry (see
               appendToolStdout in stores.ts) — joining it into a string and
               immediately re-splitting it on every streamed chunk was pure
               waste, and on a chatty command re-ran that join/split on the
               whole buffer for every incoming line. Iterate the array
               directly, keyed by index so Svelte only patches the new tail
               instead of re-diffing every line each time. -->
          <div class="term-wrap">
            <pre class="terminal-output" use:pinBottom>{#each tool.stdout as line, i (i)}{line}
{/each}{#if !tool.done}<span class="blink-caret"></span>{/if}</pre>
          </div>
        {:else if tool.name === 'web_search' && searchResults(tool)}
          {@const results = searchResults(tool)}
          <div class="search-results">
            {#each results ?? [] as r}
              <div class="search-row">
                {#if r.url}
                  <a href={r.url} target="_blank" rel="noopener noreferrer" class="search-title">{r.title}</a>
                  <span class="search-url mono">{r.url}</span>
                {:else}
                  <span class="search-title-plain">{r.title}</span>
                {/if}
              </div>
            {/each}
            {#if searchScraped(tool)}
              <div class="search-hint">
                <iconify-icon icon="lucide:info" width="12"></iconify-icon>
                {$t('tools.search_scraped')}
                <a href="https://brave.com/search/api/" target="_blank" rel="noopener noreferrer">{$t('tools.search_get_key')}</a>
              </div>
            {/if}
          </div>
        {:else if tool.name === 'write_file' && tool.ui_payload?.preview != null}
          <div class="term-wrap">
            <pre class="tool-output">{tool.ui_payload.preview}</pre>
            {#if tool.ui_payload.preview_truncated}
              <div class="fold-info">
                <iconify-icon icon="lucide:chevron-down" width="13"></iconify-icon>
                {$t('tools.n_more_lines').replace('{n}', String(tool.ui_payload.line_count - 30))}
              </div>
            {/if}
          </div>
          {#if tool.ui_payload?.undo_id}
            <button class="undo-btn" disabled={undone[tool.id]} onclick={() => undoOverwrite(tool.ui_payload.undo_id, tool.id)}>
              <iconify-icon icon="ant-design:undo-outlined" width="12"></iconify-icon>
              {undone[tool.id] ? $t('tools.undo_done') : $t('tools.undo_overwrite')}
            </button>
          {/if}
        {:else if tool.name === 'render_ui' && tool.ui_payload?.spec}
          {@const guarded = sanitizeSpec(tool.ui_payload.spec, READ_ONLY_NODE_TYPES).spec}
          {#if guarded}
            <div class="genui-card-wrap">
              <GenuiBlock spec={guarded} />
            </div>
          {:else if tool.result}
            <pre class="tool-output">{prettyResult(tool.result)}</pre>
          {/if}
        {:else if cmdText && tool.result}
          <!-- Same card, reloaded: a replayed turn carries no stdout (history
               sends tool_call + tool_result only, and tool_stdout replays just
               the in-flight tool), so a finished terminal card lands here
               instead of the streaming branch above. Keep it on the terminal
               surface — otherwise the same command's output is dark while it
               runs and light after a refresh. -->
          <div class="term-wrap">
            <pre class="terminal-output" use:pinBottom>{prettyResult(tool.result)}</pre>
          </div>
        {:else if tool.result}
          <pre class="tool-output">{prettyResult(tool.result)}</pre>
        {/if}
        </div></div>
      </details>
      </div>
    {/each}
    </div>
    </div>
  </div>
{/if}

<style>
/* Cards, not rows: each tool is its own bordered card in a column, headed by
   a slim label line (the design's tool-call treatment). */
.tool-group { display: flex; flex-direction: column; gap: 8px; }
/* Normal mode: wrappers vanish from layout so the cards keep their column
   gap. Process-tree mode turns them into gutter + rail rows below. */
.tool-node { display: contents; }
.tool-list { display: contents; }

/* ── Process tree: the plugin's classic curved tree ─────────────────────── */
.tool-group.pt {
  --pt-surface: var(--bg-container);
  --pt-line: color-mix(in srgb, var(--text) 22%, transparent);
  --pt-node: color-mix(in srgb, var(--text) 45%, transparent);
  gap: 0;
  /* No panel: the tree sits directly on the transcript, like the reference.
     The surface colour stays defined only for the SVG node fills. */
  padding: 0 0 4px;
  background: transparent;
}
/* Section header: prose summary + one fold for the whole turn. */
.pt-head {
  display: flex;
  align-items: center;
  gap: 6px;
  /* Flush with the assistant text, so the tree reads as part of the answer
     rather than an inset widget. */
  padding: 0 4px 0 0;
  border: 0;
  background: none;
  color: var(--text-secondary);
  font: inherit;
  font-size: 12.5px;
  text-align: left;
  cursor: pointer;
}
.pt-head:hover { color: var(--text); }
.pt-head-chev { flex: 0 0 auto; transition: transform .25s ease; color: var(--text-tertiary); }
.pt-head-chev.folded { transform: rotate(-90deg); }
.pt-head-time { margin-left: auto; font-size: 11.5px; color: var(--text-quaternary); font-variant-numeric: tabular-nums; }
.pt-head-run { color: var(--blue-6); font-size: 11.5px; }
/* Normal mode leaves the shell out of layout; pt mode is the measured canvas. */
.pt-shell { display: contents; }
.pt-shell.pt-body { display: block; position: relative; margin-top: 9px; padding-bottom: 2px; }
.pt-shell.pt-body.collapsed { margin-top: 0; padding-bottom: 0; min-height: 0; }
.pt .tool-list { display: flex; flex-direction: column; }
.pt .tool-list.collapsed { display: none; }
.pt .tool-node { display: block; }
.pt .tool-item {
  position: relative;
  border: 0;
  border-radius: 0;
  background: transparent;
  box-shadow: none;
  backdrop-filter: none;
  overflow: visible;
  transition: none;
}
/* One row per call: glyph · serif label · description · optional badge. */
.pt .pt-row {
  position: relative;
  z-index: 1;
  display: flex;
  align-items: center;
  min-height: 32px;
  padding: 0 8px 0 0;
  border-radius: 6px;
  list-style: none;
  cursor: pointer;
  user-select: none;
  animation: pt-row-in .4s ease both;
  animation-delay: calc(var(--pti, 0) * 50ms);
}
.pt .pt-row::-webkit-details-marker { display: none; }
.pt .pt-row:hover { background: color-mix(in srgb, var(--text) 4%, transparent); }
.pt .pt-row.group { padding-left: 40px; }
.pt .pt-row.child { padding-left: 68px; }
.pt .pt-row.think { padding-left: 26px; }
.pt .pt-glyph {
  flex: 0 0 16px;
  width: 16px;
  height: 16px;
  display: flex;
  align-items: center;
  justify-content: center;
  color: var(--text-tertiary);
}
.pt .pt-glyph.err { color: var(--error); }
.pt .pt-label {
  flex: 0 0 auto;
  margin-left: 7px;
  /* Inherit the answer's sans stack: the serif label was the biggest visual
     break between the tree and the AI text around it. */
  font-family: inherit;
  font-weight: 600;
  font-size: 13px;
  letter-spacing: 0;
  color: var(--text);
}
.pt .pt-sep { flex: 0 0 auto; margin: 0 6px; color: var(--text-quaternary); font-weight: 600; }
.pt .pt-desc {
  flex: 0 1 auto;
  min-width: 0;
  color: var(--text-tertiary);
  font-size: 12.5px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.pt .pt-badge {
  flex: 0 0 auto;
  display: inline-flex;
  align-items: center;
  gap: 6px;
  margin-left: 12px;
  padding: 1px 7px;
  border-radius: 999px;
  background: color-mix(in srgb, var(--error) 10%, transparent);
  color: var(--error);
  font-size: 10.5px;
  font-weight: 500;
}
.pt .pt-badge::before { content: ''; width: 5px; height: 5px; border-radius: 50%; background: var(--error); }
.pt .pt-reddot {
  width: 8px;
  height: 8px;
  border-radius: 50%;
  background: var(--error);
  box-shadow: 0 0 0 3px color-mix(in srgb, var(--error) 7%, transparent);
}
.pt .pt-live { display: inline-flex; margin-left: 10px; color: var(--blue-6); }
.pt .pt-row-chev {
  flex: 0 0 auto;
  margin-left: auto;
  color: var(--text-quaternary);
  opacity: 0;
  transition: transform .15s ease, opacity .15s ease;
}
.pt .pt-row:hover .pt-row-chev { opacity: .7; }
.pt .tool-item[open] > .pt-row .pt-row-chev { transform: rotate(90deg); opacity: .7; }
/* Branches: trunk, circle scope nodes, bezier fan-out. */
.pt-wires { position: absolute; inset: 0; width: 100%; height: 100%; overflow: visible; pointer-events: none; }
.pt-wires :global(.pt-trunk) { fill: none; stroke: var(--pt-line); stroke-width: 2; stroke-linecap: round; }
.pt-wires :global(.pt-branch) { fill: none; stroke: var(--pt-line); stroke-width: 1.6; stroke-linecap: round; }
.pt-wires :global(.pt-node) { fill: var(--pt-surface); stroke: var(--pt-node); stroke-width: 1.5; }
/* Expanded output sits under the row, one indent in. */
.pt .tool-body {
  margin: 0 6px 6px 70px;
  padding: 4px 10px 6px;
  border-left: 1px solid var(--pt-line);
}
.pt .tool-body-inner { padding: 0; }
.pt .pt-children { display: flex; flex-direction: column; }
/* The children live inside the already-indented output slot, so they start at
   the slot's edge instead of adding a second indent. */
.pt .pt-children .pt-row { padding-left: 0; }
.pt .trail-wrap {
  margin: 4px 0 4px 68px;
  padding-left: 10px;
  border-left: 1px solid var(--pt-line);
}
@keyframes pt-row-in {
  from { opacity: 0; transform: translateY(7px); }
  to { opacity: 1; transform: none; }
}

.group-header {
  display: flex; align-items: center; gap: 8px;
  padding: 0 2px;
  font-size: 12px; color: var(--text-secondary);
}
.hdr-label { flex: 0 0 auto; }
.hdr-time { font-size: 12px; color: var(--text-tertiary); margin-left: 10px; }
.mono { font-family: var(--font-mono); }
.tool-item {
  border: 1px solid var(--border); border-radius: 10px;
  /* Let the wallpaper / spectrum / lyrics behind the transcript show through
     the tool card instead of being painted over. */
  background: color-mix(in srgb, var(--bg-container) 84%, transparent);
  backdrop-filter: blur(10px) saturate(1.05);
  box-shadow: var(--card-shadow);
  overflow: hidden; transition: 0.12s;
}
.tool-summary {
  list-style: none; display: flex; align-items: center; gap: 10px;
  padding: 8px 12px 8px 10px; cursor: pointer; user-select: none;
}
.tool-summary:hover { background: var(--hover-neutral); }
.tool-well {
  width: 30px; height: 30px; flex: 0 0 30px; border-radius: var(--radius-sm);
  display: grid; place-items: center;
  background: var(--hover-neutral); color: var(--text-secondary);
}
.tool-well.accent { background: var(--active-blue-bg); color: var(--blue-6); }
.tool-head { flex: 1; min-width: 0; display: flex; flex-direction: column; gap: 1px; }
.tool-title-row { display: flex; align-items: baseline; gap: 8px; min-width: 0; }
.tool-title { font-size: 13px; font-weight: 600; color: var(--text); flex: 0 0 auto; }
.tool-arg { font-size: 11px; color: var(--text-secondary); overflow: hidden; text-overflow: ellipsis; white-space: nowrap; min-width: 0; }
.tool-submeta { font-size: 11px; color: var(--text-secondary); }
.tool-status { margin-left: auto; flex: 0 0 auto; display: flex; align-items: center; }
.st { display: inline-flex; align-items: center; gap: 4px; font-size: 11px; font-weight: 500; }
.st.ok { color: var(--success); }
.st.err { color: var(--error); }
.st.warn { color: var(--warning); }
.st.run { color: var(--blue-6); font-size: 12px; gap: 6px; }
/* Body regions are capped at ~10 text lines; longer content scrolls. */
.tool-output {
  margin: 0; padding: 10px 14px; border-top: 1px solid var(--border-table);
  background: color-mix(in srgb, var(--bg-sidebar) 82%, transparent); font-size: 12px; line-height: 1.7;
  font-family: var(--font-mono);
  color: var(--text-secondary); overflow-x: auto; white-space: pre-wrap; word-break: break-word;
  max-height: 224px; overflow-y: auto;
}
/* Chevron rotates from ▸ (collapsed) to ▾ (open). */
.chev { transition: transform 0.15s ease; flex: 0 0 auto; }
details[open] > summary .chev { transform: rotate(90deg); }
.tool-body { display: grid; grid-template-rows: 1fr; }
.tool-body-inner { overflow: hidden; min-height: 0; }
/* todo_write checklist */
.todo-list { border-top: 1px solid var(--border-table); padding: 10px 14px; display: flex; flex-direction: column; gap: 8px; max-height: 224px; overflow-y: auto; }
.todo-step { display: flex; align-items: center; gap: 8px; font-size: 13px; color: var(--text); }
.todo-done { color: var(--text-tertiary); text-decoration: line-through; }
.todo-pending { color: var(--text-tertiary); }
.term-wrap { display: flex; flex-direction: column; }
.undo-btn {
  width: 100%; padding: 7px 12px; border: none; border-top: 1px solid var(--border-table);
  background: var(--bg-table-header); display: flex; align-items: center; justify-content: center;
  gap: 6px; font-size: 12px; color: var(--text-secondary); cursor: pointer; font-family: inherit;
}
.undo-btn:hover:not(:disabled) { background: var(--active-blue-bg); color: var(--blue-6); }
.undo-btn:disabled { color: var(--text-quaternary); cursor: default; }
.fold-info {
  width: 100%; padding: 8px 12px; border-top: 1px solid var(--border-table);
  background: var(--bg-table-header); display: flex; align-items: center; justify-content: center;
  gap: 6px; font-size: 12px; color: var(--text-tertiary); font-family: inherit;
}
.term-prompt { color: var(--success); flex: 0 0 auto; user-select: none; }
/* The command that produced the body below. Shares the terminal surface with
   the output pre so the two read as one shell transcript. */
.cmd-block {
  display: flex; align-items: flex-start; gap: 8px;
  padding: 10px 14px; border-top: 1px solid var(--border-table);
  background: color-mix(in srgb, var(--terminal-bg) 88%, transparent); color: var(--terminal-text);
  font-size: 12px; line-height: 1.6;
  font-family: var(--font-mono);
}
.cmd-text {
  flex: 1 1 auto; min-width: 0; font: inherit;
  white-space: pre-wrap; overflow-wrap: anywhere;
  user-select: text; cursor: text;
  max-height: 120px; overflow-y: auto;
}
/* Always visible rather than hover-only — the narrow-viewport layout this
   block exists for is exactly the one with no hover. */
.cmd-copy {
  flex: 0 0 auto; display: flex; align-items: center; padding: 2px;
  border: none; background: none; cursor: pointer;
  color: var(--terminal-text); opacity: 0.5;
}
.cmd-copy:hover { opacity: 1; }
/* A non-terminal tool's full input, on a header-tinted strip above the result. */
.args-block {
  display: flex; align-items: flex-start; gap: 8px;
  padding: 10px 14px; border-top: 1px solid var(--border-table);
  background: var(--bg-table-header);
}
.args-text {
  flex: 1 1 auto; min-width: 0; margin: 0;
  font-family: var(--font-mono); font-size: 12px; line-height: 1.6;
  color: var(--text-secondary);
  white-space: pre-wrap; overflow-wrap: anywhere;
  max-height: 160px; overflow-y: auto;
}
.args-block .cmd-copy { color: var(--text-secondary); }
/* One continuous surface: drop the divider the output pre would otherwise
   draw between itself and the command above it. */
.cmd-block + .term-wrap .terminal-output { border-top: none; padding-top: 2px; }
.genui-card-wrap {
  border-top: 1px solid var(--border-table); padding: 10px 14px;
}
.search-results {
  border-top: 1px solid var(--border-table); padding: 10px 14px;
  display: flex; flex-direction: column; gap: 10px;
  max-height: 224px; overflow-y: auto;
}
.search-row { display: flex; flex-direction: column; gap: 2px; }
.search-title { font-size: 13px; color: var(--blue-6); cursor: pointer; text-decoration: none; }
.search-title:hover { text-decoration: underline; }
.search-title-plain { font-size: 13px; color: var(--text); }
.search-url { font-size: 11px; color: var(--text-tertiary); overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.search-hint { display: flex; align-items: center; gap: 5px; font-size: 11px; color: var(--text-tertiary); }
.search-hint a { color: var(--blue-6); text-decoration: none; }
.search-hint a:hover { text-decoration: underline; }
.diff-block { border-top: 1px solid var(--border-table); font-size: 12px; line-height: 1.7; overflow: auto; max-height: 224px; }
.diff-hdr { padding: 4px 14px; color: var(--text-tertiary); border-bottom: 1px solid var(--border-table); }
.diff-line { padding: 1px 14px; }
.diff-line.rm { background: var(--error-bg); color: var(--error-dark); border-left: 2px solid var(--error); }
.diff-line.add { background: var(--success-bg); color: var(--success-text); border-left: 2px solid var(--success); }
.terminal-output {
  margin: 0; padding: 12px 14px; border-top: 1px solid var(--border-table);
  background: color-mix(in srgb, var(--terminal-bg) 88%, transparent); color: var(--terminal-text); font-size: 12px; line-height: 1.6;
  font-family: var(--font-mono); overflow-x: auto;
  max-height: 216px; overflow-y: auto;
}
.blink-caret {
  display: inline-block; width: 7px; height: 13px;
  background: var(--terminal-text); vertical-align: -2px;
  animation: octo-blink 1s step-end infinite;
}
.error-output {
  border-top: 1px solid var(--border-table); background: var(--error-bg);
  border-left: 2px solid var(--error); padding: 10px 14px;
  font-size: 12px; line-height: 1.6; color: var(--error-dark); overflow: auto;
  max-height: 216px;
}
/* web_fetch that hit an HTTP error: the tool ran, the page didn't. */
.warning-output {
  margin: 0; border-top: 1px solid var(--border-table); background: var(--warning-bg);
  border-left: 2px solid var(--warning); padding: 10px 14px;
  font-size: 12px; line-height: 1.6; color: var(--warning-text);
  overflow-x: auto; white-space: pre-wrap; word-break: break-word;
  max-height: 216px; overflow-y: auto;
}
.promote-btn {
  height: 20px; padding: 0 8px;
  border: 1px solid var(--blue-6); background: transparent;
  border-radius: 3px; font-size: 11px; color: var(--blue-6);
  cursor: pointer; font-family: inherit; line-height: 1;
}
.promote-btn:hover { background: var(--blue-1); }

.trail-wrap { display: flex; flex-direction: column; gap: 6px; padding: 2px 0; }
.wf-log {
  font-size: 12px; color: var(--text-secondary); word-break: break-word;
  font-family: var(--font-mono);
}
.wf-agent { border: 1px solid var(--border-table); border-radius: 8px; background: var(--bg-container); }
.wf-agent-summary {
  list-style: none; display: flex; align-items: center; gap: 7px;
  padding: 6px 10px; cursor: pointer; user-select: none; font-size: 12px; min-width: 0;
}
.wf-agent-summary::-webkit-details-marker { display: none; }
.wf-agent-summary:hover { background: var(--hover-neutral); border-radius: 8px; }
.wf-agent-id { color: var(--blue-6); font-weight: 600; font-size: 11px; flex: 0 0 auto; font-family: var(--font-mono); }
.wf-agent-label {
  color: var(--text-heading); font-weight: 500; flex: 1; min-width: 0;
  overflow: hidden; text-overflow: ellipsis; white-space: nowrap;
}
.wf-agent-body { border-top: 1px solid var(--border-table); padding: 8px 10px; }
</style>
