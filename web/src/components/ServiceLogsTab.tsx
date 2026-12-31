import { memo, useEffect, useLayoutEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { ArrowDownToLine, Check, Clock3, Copy, Download, Maximize2, Minimize2, Pause, Play, RefreshCw, Search, Terminal, Trash2, WrapText, X } from 'lucide-react'
import { toast } from 'sonner'
import { api, type NodeItem, type Service, type SwarmTask } from '@/lib/api'
import { useI18n } from '@/lib/i18n'
import { type LogRow, useServiceLogs } from '@/lib/useServiceLogs'
import { cn, taskNodeInfo } from '@/lib/utils'
import { Button, Card, CardTitle, Input, StatusDot } from '@/components/ui/primitives'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/overlays'

const colors = { error: 'text-rose-300', warn: 'text-amber-300', info: 'text-zinc-200', debug: 'text-sky-300', other: 'text-zinc-200' }

function highlight(text: string, query: string) {
  if (!query) return text
  const value = text.toLowerCase()
  const parts: ReactNode[] = []
  let start = 0
  // Limit the number of elements produced by long, repetitive log messages.
  while (parts.length < 100) {
    const pos = value.indexOf(query, start)
    if (pos < 0) break
    parts.push(text.slice(start, pos), <mark key={pos} className="rounded-sm bg-amber-300 text-black">{text.slice(pos, pos + query.length)}</mark>)
    start = pos + query.length
  }
  parts.push(text.slice(start))
  return parts
}

const LogLine = memo(function LogLine({ row, lineNumber, query, timestamps }: { row: LogRow; lineNumber: number; query: string; timestamps: boolean }) {
  return (
    <div className="flex gap-2 px-2 py-px hover:bg-white/5 sm:gap-3 sm:px-3">
      <span aria-hidden className="w-9 shrink-0 select-none text-right text-zinc-600">{lineNumber}</span>
      <span className={cn('w-1 shrink-0 rounded-sm', row.stream === 'stderr' && 'bg-rose-400/70', row.stream === 'stdout' && 'bg-sky-400/40')}
        title={row.stream || undefined} />
      <div className={cn('min-w-0 flex-1', colors[row.level])}>
        {timestamps && row.time && (
          <span className="mr-3 inline-block whitespace-nowrap text-zinc-500" title={row.raw.slice(0, 64)}>{highlight(row.time, query)}</span>
        )}
        {highlight(row.text, query)}
      </div>
    </div>
  )
})

function Tool({ title, active, disabled, onClick, children }: {
  title: string; active?: boolean; disabled?: boolean; onClick: () => void; children: ReactNode
}) {
  return (
    <Button type="button" size="icon" variant={active ? 'secondary' : 'ghost'} className={cn('h-8 w-8', active === false && 'text-muted-foreground')}
      disabled={disabled} onClick={onClick} aria-label={title} title={title} aria-pressed={active}>
      {children}
    </Button>
  )
}

export function ServiceLogsTab({ svc, node, initialTask }: { svc: Service; node?: NodeItem; initialTask?: SwarmTask }) {
  const { lang, t } = useI18n()
  const zh = lang === 'zh'
  const [task, setTask] = useState(initialTask)
  const [tasks, setTasks] = useState<SwarmTask[]>([])
  const [tail, setTail] = useState(200)
  const [query, setQuery] = useState('')
  const [filter, setFilter] = useState('all')
  const [wrap, setWrap] = useState(true)
  const [timestamps, setTimestamps] = useState(true)
  const [follow, setFollow] = useState(true)
  const [expanded, setExpanded] = useState(false)
  const [copied, setCopied] = useState(false)
  const viewport = useRef<HTMLDivElement>(null)
  const { rows, paused, unseen, status, error, togglePause, clear, reconnect } = useServiceLogs(svc.id, task?.id ?? '', tail)

  useEffect(() => {
    let gone = false
    const load = () => api.listServiceTasks(svc.id).then((res) => {
      if (!gone) setTasks(res.task_logs_supported ? res.tasks.filter((item) => item.state !== 'shutdown') : [])
    }).catch(() => {})
    void load()
    const timer = window.setInterval(load, 15000)
    return () => { gone = true; window.clearInterval(timer) }
  }, [svc.id])

  useEffect(() => {
    if (!expanded) return
    const close = (e: KeyboardEvent) => { if (e.key === 'Escape') setExpanded(false) }
    const original = document.body.style.overflow
    document.body.style.overflow = 'hidden'
    window.addEventListener('keydown', close)
    return () => {
      document.body.style.overflow = original
      window.removeEventListener('keydown', close)
    }
  }, [expanded])

  useEffect(() => {
    if (!copied) return
    const timer = window.setTimeout(() => setCopied(false), 1600)
    return () => window.clearTimeout(timer)
  }, [copied])

  const search = query.trim().toLowerCase()
  const visible = useMemo(() => {
    const out: { row: LogRow; lineNumber: number }[] = []
    for (let i = 0; i < rows.length; i++) {
      const row = rows[i]
      if (
        (filter === 'all' || row.level === filter || row.stream === filter) &&
        (!search || row.text.toLowerCase().includes(search) || (timestamps && row.time.includes(search)))
      ) {
        out.push({ row, lineNumber: i + 1 })
      }
    }
    return out
  }, [rows, search, filter, timestamps])

  useLayoutEffect(() => {
    const el = viewport.current
    if (el && follow) el.scrollTop = el.scrollHeight
  }, [visible, follow, wrap, timestamps, expanded])

  const stateText = {
    connecting: zh ? '连接中' : 'Connecting',
    live: zh ? '实时接收' : 'Live',
    polling: zh ? '旧版 Agent · 定时刷新' : 'Legacy Agent · polling',
    retrying: zh ? '连接中断，正在重试' : 'Disconnected, retrying',
    ended: zh ? '日志流已结束' : 'Stream ended',
    error: zh ? '连接失败' : 'Connection failed',
  }
  const stateColor = status === 'live' || status === 'polling' ? 'online' : status === 'ended' ? 'stopped' : status === 'error' ? 'error' : 'warning'
  const taskOptions = task && !tasks.some((item) => item.id === task.id) ? [task, ...tasks] : tasks
  const hasStreams = rows.some((row) => row.stream)
  const streamFilter = filter === 'stdout' || filter === 'stderr'
  const filters = [
    ['all', zh ? '全部日志' : 'All logs'], ['error', zh ? '错误' : 'Error'], ['warn', zh ? '警告' : 'Warning'],
    ['info', zh ? '信息' : 'Info'], ['debug', zh ? '调试' : 'Debug'],
    ...(hasStreams || streamFilter ? [['stderr', 'stderr'], ['stdout', 'stdout']] : []),
  ]
  const exportText = () => visible.map(({ row }) => timestamps ? row.raw : row.text).join('\n')
  const copy = async () => {
    try {
      await navigator.clipboard.writeText(exportText())
      setCopied(true)
      toast.success(zh ? '已复制筛选结果' : 'Filtered logs copied')
    } catch {
      toast.error(zh ? '浏览器不允许复制，请下载日志或手动复制' : 'Clipboard unavailable. Download or copy manually.')
    }
  }
  const download = () => {
    const href = URL.createObjectURL(new Blob([exportText(), '\n'], { type: 'text/plain;charset=utf-8' }))
    const a = document.createElement('a')
    a.href = href
    a.download = [svc.name, task?.id.slice(0, 12), new Date().toISOString().replace(/[:.]/g, '-')].filter(Boolean).join('-') + '.log'
    a.click()
    window.setTimeout(() => URL.revokeObjectURL(href), 1000)
  }

  return (
    <Card className={cn('flex flex-col overflow-hidden', expanded && 'fixed inset-0 z-[45] h-dvh rounded-none bg-background')}>
      <div className="space-y-3 p-3 sm:p-4">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="flex flex-wrap items-center gap-3">
            <CardTitle className="flex items-center gap-2"><Terminal className="h-4 w-4 text-emerald-500" />{t('svc.liveLogs')}</CardTitle>
            <span className="inline-flex items-center gap-1.5 text-xs text-muted-foreground" role="status">
              <StatusDot status={stateColor} />{stateText[status]}
            </span>
          </div>
          <div className="flex flex-wrap items-center gap-1">
            <Button variant={paused ? 'default' : 'outline'} size="sm" className="mr-1" onClick={() => { if (paused) setFollow(true); togglePause() }}>
              {paused ? <Play /> : <Pause />}
              {paused ? (zh ? '继续' : 'Resume') : (zh ? '暂停' : 'Pause')}
              {paused && unseen > 0 && <span>+{unseen}</span>}
            </Button>
            <Tool title={zh ? '重新连接并加载最近日志' : 'Reconnect and reload tail'} onClick={() => { setFollow(true); reconnect() }}><RefreshCw /></Tool>
            <Tool title={zh ? '复制筛选结果' : 'Copy filtered logs'} disabled={!visible.length} onClick={copy}>{copied ? <Check /> : <Copy />}</Tool>
            <Tool title={zh ? '下载筛选结果' : 'Download filtered logs'} disabled={!visible.length} onClick={download}><Download /></Tool>
            <Tool title={zh ? '清空当前视图' : 'Clear view'} onClick={() => { setFollow(true); clear() }}><Trash2 /></Tool>
            <Tool title={expanded ? (zh ? '退出全屏' : 'Exit full screen') : (zh ? '全屏' : 'Full screen')} onClick={() => setExpanded(!expanded)}>
              {expanded ? <Minimize2 /> : <Maximize2 />}
            </Tool>
          </div>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          {taskOptions.length > 0 && (
            <Select value={task?.id ?? 'all'} onValueChange={(id) => {
              setTask(taskOptions.find((item) => item.id === id))
              if (streamFilter) setFilter('all')
              setFollow(true)
            }}>
              <SelectTrigger aria-label={zh ? '选择任务' : 'Select task'} className="h-8 w-full max-w-full gap-2 text-xs sm:w-auto sm:max-w-60 [&>span]:truncate">
                <SelectValue />
              </SelectTrigger>
              <SelectContent className="max-h-72 overflow-y-auto">
                <SelectItem value="all">{zh ? '全部副本' : 'All replicas'}</SelectItem>
                {taskOptions.map((item) => {
                  const { name } = taskNodeInfo(item, node, svc.type === 'compose')
                  return (
                    <SelectItem key={item.id} value={item.id}>
                      #{item.slot || 1} · {name || item.node_id?.slice(0, 12) || (zh ? '未分配' : 'Unassigned')} · {item.id.slice(0, 8)}
                    </SelectItem>
                  )
                })}
              </SelectContent>
            </Select>
          )}
          <Select value={String(tail)} onValueChange={(v) => { setTail(Number(v)); setFollow(true) }}>
            <SelectTrigger className="h-8 w-auto gap-2 text-xs" aria-label={zh ? '初始日志行数' : 'Initial tail'}><SelectValue /></SelectTrigger>
            <SelectContent>
              {[100, 200, 500, 1000, 2000].map((n) => <SelectItem key={n} value={String(n)}>{zh ? '最近 ' + n + ' 行' : 'Last ' + n}</SelectItem>)}
            </SelectContent>
          </Select>
          <Select value={filter} onValueChange={setFilter}>
            <SelectTrigger className="h-8 w-auto gap-2 text-xs" aria-label={zh ? '日志筛选' : 'Filter by level or stream'}><SelectValue /></SelectTrigger>
            <SelectContent>
              {filters.map(([key, label]) => <SelectItem key={key} value={key}>{label}</SelectItem>)}
            </SelectContent>
          </Select>
          <div className="relative min-w-40 flex-1">
            <Search className="pointer-events-none absolute left-2.5 top-2.5 h-3.5 w-3.5 text-muted-foreground" />
            <Input value={query} name="filter" onChange={(e) => setQuery(e.target.value)} className="h-8 pl-8 pr-8 font-mono text-xs" placeholder={t('svc.filterLogs')} aria-label={t('svc.filterLogs')} />
            {query && <button className="absolute right-2 top-2" aria-label={t('common.clear')} onClick={() => setQuery('')}><X className="h-4 w-4" /></button>}
          </div>
          <div className="flex items-center gap-1">
            <Tool title={zh ? '显示本地时间' : 'Show local time'} active={timestamps} onClick={() => setTimestamps(!timestamps)}><Clock3 /></Tool>
            <Tool title={zh ? '自动换行' : 'Wrap lines'} active={wrap} onClick={() => setWrap(!wrap)}><WrapText /></Tool>
            <Tool title={zh ? '自动跟随' : 'Auto-scroll'} active={follow} onClick={() => setFollow(!follow)}><ArrowDownToLine /></Tool>
          </div>
        </div>
        {(error || status === 'error') && (
          <div role="alert" className="break-words rounded-md bg-rose-500/10 px-3 py-2 text-xs text-rose-500">
            {error || (zh ? '请检查服务状态或访问权限后重新连接。' : 'Check service status and permissions, then reconnect.')}
          </div>
        )}
      </div>

      <div className={cn('relative min-h-0 border-y border-border bg-[#080b11]', expanded && 'flex-1')}>
        <div ref={viewport} tabIndex={0} aria-label={t('svc.liveLogs')}
          onScroll={(e) => {
            const el = e.currentTarget
            setFollow(el.scrollHeight - el.scrollTop - el.clientHeight < 24)
          }}
          className={cn('overflow-auto overscroll-contain py-3 font-mono text-[12px] leading-5 outline-none focus-visible:ring-1 focus-visible:ring-inset focus-visible:ring-ring',
            expanded ? 'h-full' : 'h-[clamp(320px,53dvh,760px)]',
            wrap ? 'whitespace-pre-wrap [overflow-wrap:anywhere]' : 'whitespace-pre')}>
          {visible.length ? visible.map(({ row, lineNumber }) => <LogLine key={row.id} row={row} lineNumber={lineNumber} query={search} timestamps={timestamps} />) : (
            <div className="grid h-full place-items-center p-4 text-center text-zinc-400">
              {rows.length ? (zh ? '没有符合筛选条件的日志' : 'No matching logs')
                : paused ? (zh ? '显示已暂停' : 'Display paused')
                : status === 'live' || status === 'polling' ? t('svc.waitingLogs') : stateText[status]}
            </div>
          )}
        </div>
        {!follow && (
          <Button size="sm" variant="secondary" className="absolute bottom-3 right-4 shadow-lg" onClick={() => setFollow(true)}>
            <ArrowDownToLine />{zh ? '回到最新' : 'Jump to latest'}
          </Button>
        )}
      </div>
      <div className="flex flex-wrap items-center gap-x-4 gap-y-1 px-4 py-2 text-[11px] text-muted-foreground">
        <span className="font-mono tabular-nums">{visible.length} / {rows.length} {zh ? '行' : 'lines'}</span>
        {hasStreams && <>
          <span className="inline-flex items-center gap-1"><i className="h-2 w-1 rounded-sm bg-sky-400/70" />stdout</span>
          <span className="inline-flex items-center gap-1"><i className="h-2 w-1 rounded-sm bg-rose-400/80" />stderr</span>
        </>}
        <span className="ml-auto">{paused ? (zh ? '已暂停显示，后台继续接收' : 'Display paused, still receiving') : (zh ? '最多保留最近 3000 行' : 'Up to 3,000 recent lines')}</span>
      </div>
    </Card>
  )
}
