import { useEffect, useRef, useState } from 'react'

export type LogLevel = 'error' | 'warn' | 'info' | 'debug' | 'other'
export type LogStatus = 'connecting' | 'live' | 'polling' | 'retrying' | 'ended' | 'error'
export interface LogRow {
  id: number
  raw: string
  text: string
  time: string
  tsMs: number | null
  tsSubMs: number
  sortMs: number
  sortSubMs: number
  stream: 'stdout' | 'stderr' | ''
  level: LogLevel
}

const maxRows = 3000
const maxChars = 4 * 1024 * 1024
// Match a leading Docker RFC3339Nano timestamp first so "|" inside the log
// message body can never be misread as a Compose "<service> | " prefix.
const leadingDockerTime = /^(\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d)(?:\.(\d+))?(Z|[+-]\d\d:\d\d)(?:\s|$)/
// Compose prefixes the Docker timestamp with "service-1 | ".
const composeDockerTime = /^([^|\r\n]{1,100}\|\s*)(\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d)(?:\.(\d+))?(Z|[+-]\d\d:\d\d)(?:\s|$)/

function logLevel(text: string): LogLevel {
  if (/\b(fatal|panic|error|err|exception|critical)\b|错误|异常/i.test(text)) return 'error'
  if (/\b(warn|warning)\b|警告/i.test(text)) return 'warn'
  if (/\b(debug|trace)\b/i.test(text)) return 'debug'
  if (/\binfo\b/i.test(text)) return 'info'
  return 'other'
}

function parseDockerTimestamp(raw: string): { prefix: string; bodyStart: number; tsMs: number; tsSubMs: number; time: string } | null {
  let prefix = ''
  let dateSec = ''
  let frac = ''
  let tz = ''
  let bodyStart = 0

  const lead = leadingDockerTime.exec(raw)
  if (lead) {
    dateSec = lead[1]
    frac = lead[2] ?? ''
    tz = lead[3]
    bodyStart = lead[0].length
  } else {
    const comp = composeDockerTime.exec(raw)
    if (!comp) return null
    prefix = comp[1]
    dateSec = comp[2]
    frac = comp[3] ?? ''
    tz = comp[4]
    bodyStart = comp[0].length
  }

  const secMs = Date.parse(dateSec + tz)
  if (!Number.isFinite(secMs)) return null
  const padded = frac.padEnd(9, '0').slice(0, 9)
  const tsMs = secMs + Number(padded.slice(0, 3))
  const tsSubMs = Number(padded.slice(3, 9))
  const date = new Date(tsMs)
  if (!Number.isFinite(date.getTime())) return null
  // Render the browser's local time, retaining the original nanosecond precision for sorting & export.
  const time = new Date(tsMs - date.getTimezoneOffset() * 60000).toISOString().slice(5, 23).replace('T', ' ')
  return { prefix, bodyStart, tsMs, tsSubMs, time }
}

export function compareLogRows(a: LogRow, b: LogRow): number {
  if (a.sortMs !== b.sortMs) return a.sortMs < b.sortMs ? -1 : 1
  if (a.sortSubMs !== b.sortSubMs) return a.sortSubMs - b.sortSubMs
  return a.id - b.id
}

export function parseLogRow(
  id: number,
  data: { line: string; stream?: string },
  inheritedMs: number | null = null,
  inheritedSubMs = 0,
): LogRow {
  const raw = data.line.replace(/\x1b\[[0-?]*[ -/]*[@-~]/g, '')
  const parsed = parseDockerTimestamp(raw)
  let text = raw
  let time = ''
  let tsMs: number | null = null
  let tsSubMs = 0
  if (parsed) {
    tsMs = parsed.tsMs
    tsSubMs = parsed.tsSubMs
    time = parsed.time
    text = parsed.prefix + raw.slice(parsed.bodyStart)
  }
  const sortMs = tsMs !== null ? tsMs : (inheritedMs !== null ? inheritedMs : Number.NEGATIVE_INFINITY)
  const sortSubMs = tsMs !== null ? tsSubMs : (inheritedMs !== null ? inheritedSubMs : 0)
  const stream = data.stream === 'stdout' || data.stream === 'stderr' ? data.stream : ''
  return { id, raw, text, time, tsMs, tsSubMs, sortMs, sortSubMs, stream, level: logLevel(text) }
}

function eventData(event: Event): { line?: string; stream?: string; streaming?: boolean; error?: string } | undefined {
  if (!(event instanceof MessageEvent)) return
  try {
    return JSON.parse(event.data)
  } catch {
    return
  }
}

interface LogBuffer {
  rows: LogRow[]
  cleared: string[]
  chars: number
  pending: number
  nextId: number
  dirtySort: boolean
  lastTsMs: number | null
  lastTsSubMs: number
}

function newBuffer(): LogBuffer {
  return {
    rows: [],
    cleared: [],
    chars: 0,
    pending: 0,
    nextId: 0,
    dirtySort: false,
    lastTsMs: null,
    lastTsSubMs: 0,
  }
}

function sortAndTrimBuffer(buf: LogBuffer) {
  if (buf.dirtySort) {
    buf.rows.sort(compareLogRows)
    buf.dirtySort = false
  }
  while (buf.rows.length > maxRows || (buf.chars > maxChars && buf.rows.length > 1)) {
    buf.chars -= buf.rows.shift()!.raw.length
  }
}

export function useServiceLogs(serviceID: string, taskID: string, tail: number) {
  const [rows, setRows] = useState<LogRow[]>([])
  const [status, setStatus] = useState<LogStatus>('connecting')
  const [error, setError] = useState('')
  const [paused, setPaused] = useState(false)
  const [unseen, setUnseen] = useState(0)
  const [reload, setReload] = useState(0)
  const buffer = useRef(newBuffer())
  const pausedRef = useRef(false)

  function clear() {
    // Retain bounded dedup keys for cleared lines separately from visible rows so
    // late out-of-order arrivals can never resurface cleared history.
    const buf = buffer.current
    for (const row of buf.rows) {
      if (row.time) buf.cleared.push(row.stream + row.raw)
    }
    if (buf.cleared.length > maxRows) {
      buf.cleared.splice(0, buf.cleared.length - maxRows)
    }
    buf.rows = []
    buf.chars = 0
    buf.pending = 0
    buf.dirtySort = false
    buf.lastTsMs = null
    buf.lastTsSubMs = 0
    setRows([])
    setUnseen(0)
  }

  function togglePause() {
    pausedRef.current = !pausedRef.current
    setPaused(pausedRef.current)
    if (!pausedRef.current) {
      const buf = buffer.current
      sortAndTrimBuffer(buf)
      setRows(buf.rows.slice())
      buf.pending = 0
      setUnseen(0)
    }
  }

  useEffect(() => {
    const buf = newBuffer()
    buffer.current = buf
    clear()
    pausedRef.current = false
    setPaused(false)
    setStatus('connecting')
    setError('')
    let source: EventSource | undefined
    let retryTimer: number | undefined
    let flushTimer: number | undefined
    let retries = 0
    let disposed = false
    const params = new URLSearchParams({ tail: String(tail) })
    if (taskID) params.set('task_id', taskID)

    function flush() {
      flushTimer = undefined
      if (disposed || !buf.pending) return
      sortAndTrimBuffer(buf)
      const added = buf.pending
      if (pausedRef.current) setUnseen((n) => n + added)
      else setRows(buf.rows.slice())
      buf.pending = 0
    }

    function connect() {
      if (disposed) return
      // Reset timestamp inheritance for each fresh stream connection.
      buf.lastTsMs = null
      buf.lastTsSubMs = 0
      // A reconnect replays a tail. Compare complete, timestamped records and
      // their multiplicity, never just the message text of consecutive lines.
      const replay = new Map<string, number>()
      if (retries) {
        for (const key of buf.cleared) {
          replay.set(key, (replay.get(key) ?? 0) + 1)
        }
        for (const row of buf.rows) {
          if (!row.time) continue
          const key = row.stream + row.raw
          replay.set(key, (replay.get(key) ?? 0) + 1)
        }
      }
      // Swarm multi-replica logs replay up to `tail` lines per task, so allow
      // a generous replay window across replicas and cleared history.
      let replayLeft = Math.max(tail * 4, buf.rows.length + buf.cleared.length)
      const es = new EventSource('/api/v1/services/' + encodeURIComponent(serviceID) + '/logs/stream?' + params)
      source = es

      function fail(reason: string) {
        if (disposed || source !== es) return
        es.close()
        source = undefined
        setError(reason)
        if (retries >= 5) {
          setStatus('error')
          return
        }
        setStatus('retrying')
        retryTimer = window.setTimeout(connect, Math.min(15000, 1000 * 2 ** retries++))
      }
      es.onopen = () => {
        if (disposed || source !== es) return
        setStatus('live')
        setError('')
      }
      es.addEventListener('ready', (event) => {
        if (!disposed && source === es && eventData(event)?.streaming === false) setStatus('polling')
      })
      es.addEventListener('log', (event) => {
        if (disposed || source !== es) return
        const data = eventData(event)
        if (typeof data?.line !== 'string') return
        const row = parseLogRow(buf.nextId + 1, { line: data.line, stream: data.stream }, buf.lastTsMs, buf.lastTsSubMs)
        if (row.tsMs !== null) {
          buf.lastTsMs = row.tsMs
          buf.lastTsSubMs = row.tsSubMs
        }
        if (replayLeft-- === 0) replay.clear()
        if (row.time && replay.size) {
          const key = row.stream + row.raw
          const seen = replay.get(key) ?? 0
          if (seen > 0) {
            if (seen === 1) replay.delete(key)
            else replay.set(key, seen - 1)
            return
          }
        }
        retries = 0
        buf.nextId++
        if (buf.rows.length > 0 && compareLogRows(buf.rows[buf.rows.length - 1], row) > 0) {
          buf.dirtySort = true
        }
        buf.rows.push(row)
        buf.chars += row.raw.length
        // Keep memory tightly bounded during large multi-replica initial bursts,
        // sorting first so trimming always drops the chronologically oldest lines.
        if (buf.rows.length > maxRows + 512 || buf.chars > maxChars + 512 * 1024) {
          sortAndTrimBuffer(buf)
        }
        buf.pending++
        if (flushTimer === undefined) flushTimer = window.setTimeout(flush, 80)
      })
      const onError = (event: Event) => fail(eventData(event)?.error ?? '')
      es.addEventListener('stream_error', onError)
      es.onerror = onError
      es.addEventListener('end', () => {
        if (disposed || source !== es) return
        es.close()
        source = undefined
        if (flushTimer !== undefined) {
          window.clearTimeout(flushTimer)
          flush()
        }
        setStatus('ended')
      })
    }
    connect()
    return () => {
      disposed = true
      source?.close()
      window.clearTimeout(retryTimer)
      window.clearTimeout(flushTimer)
    }
  }, [serviceID, taskID, tail, reload])

  return { rows, paused, unseen, status, error, togglePause, clear, reconnect: () => setReload((v) => v + 1) }
}
