import { useEffect, useRef, useState } from 'react'

export type LogLevel = 'error' | 'warn' | 'info' | 'debug' | 'other'
export type LogStatus = 'connecting' | 'live' | 'polling' | 'retrying' | 'ended' | 'error'
export interface LogRow {
  id: number
  raw: string
  text: string
  time: string
  stream: 'stdout' | 'stderr' | ''
  level: LogLevel
}

const maxRows = 3000
const maxChars = 4 * 1024 * 1024
// Compose prefixes the Docker timestamp with "service-1 | ".
const dockerTime = /^([^|\r\n]{1,100}\|\s*)?(\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(?:\.\d+)?(?:Z|[+-]\d\d:\d\d))\s/

function logLevel(text: string): LogLevel {
  if (/\b(fatal|panic|error|err|exception|critical)\b|错误|异常/i.test(text)) return 'error'
  if (/\b(warn|warning)\b|警告/i.test(text)) return 'warn'
  if (/\b(debug|trace)\b/i.test(text)) return 'debug'
  if (/\binfo\b/i.test(text)) return 'info'
  return 'other'
}

export function parseLogRow(id: number, data: { line: string; stream?: string }): LogRow {
  const raw = data.line.replace(/\x1b\[[0-?]*[ -/]*[@-~]/g, '')
  const match = dockerTime.exec(raw)
  let text = raw
  let time = ''
  if (match) {
    const date = new Date(match[2])
    if (Number.isFinite(date.getTime())) {
      // Render the browser's local time, retaining the original precision for export.
      time = new Date(date.getTime() - date.getTimezoneOffset() * 60000).toISOString().slice(5, 23).replace('T', ' ')
      text = (match[1] ?? '') + raw.slice(match[0].length)
    }
  }
  const stream = data.stream === 'stdout' || data.stream === 'stderr' ? data.stream : ''
  return { id, raw, text, time, stream, level: logLevel(text) }
}

function eventData(event: Event): { line?: string; stream?: string; streaming?: boolean; error?: string } | undefined {
  if (!(event instanceof MessageEvent)) return
  try {
    return JSON.parse(event.data)
  } catch {
    return
  }
}

function newBuffer() {
  return { rows: [] as LogRow[], hidden: 0, chars: 0, pending: 0, seq: 0 }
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
    // Retain the bounded history for deduplication if the stream reconnects.
    const buf = buffer.current
    buf.hidden = buf.rows.length
    buf.seq = buf.pending = 0
    setRows([])
    setUnseen(0)
  }

  function togglePause() {
    pausedRef.current = !pausedRef.current
    setPaused(pausedRef.current)
    if (!pausedRef.current) {
      const buf = buffer.current
      setRows(buf.rows.slice(buf.hidden))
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
      const added = buf.pending
      if (pausedRef.current) setUnseen((n) => n + added)
      else setRows(buf.rows.slice(buf.hidden))
      buf.pending = 0
    }

    function connect() {
      if (disposed) return
      // A reconnect replays a tail. Compare complete, timestamped records and
      // their multiplicity, never just the message text of consecutive lines.
      const replay = new Map<string, number>()
      if (retries) {
        for (const row of buf.rows) {
          if (!row.time) continue
          const key = row.stream + row.raw
          replay.set(key, (replay.get(key) ?? 0) + 1)
        }
      }
      let replayLeft = Math.max(tail, buf.rows.length)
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
        const row = parseLogRow(buf.seq + 1, { line: data.line, stream: data.stream })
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
        buf.seq++
        buf.rows.push(row)
        buf.chars += row.raw.length
        while (buf.rows.length > maxRows || (buf.chars > maxChars && buf.rows.length > 1)) {
          buf.chars -= buf.rows.shift()!.raw.length
          if (buf.hidden) buf.hidden--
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
