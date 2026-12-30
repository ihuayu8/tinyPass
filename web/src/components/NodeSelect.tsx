import React from 'react'
import { type NodeItem } from '@/lib/api'
import { useI18n } from '@/lib/i18n'
import { cn } from '@/lib/utils'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/overlays'

export type NodeLoadLevel = 'low' | 'medium' | 'high' | 'unknown' | 'offline'

export interface NodeLoadMeta {
  level: NodeLoadLevel
  score: number
  dotClass: string
  badgeClass: string
  triggerClass: string
  textClass: string
  shortLabel: string
  cpuPct?: number
  memPct?: number
  diskPct?: number
}

export function getNodeLoadMeta(node: NodeItem, lang: 'zh' | 'en'): NodeLoadMeta {
  if (node.status !== 'online') {
    return {
      level: 'offline',
      score: Number.POSITIVE_INFINITY,
      dotClass: 'bg-zinc-400 dark:bg-zinc-500',
      badgeClass: 'border-zinc-500/25 bg-zinc-500/10 text-muted-foreground',
      triggerClass: 'border-border',
      textClass: 'text-muted-foreground',
      shortLabel: lang === 'zh' ? '离线' : 'Offline',
    }
  }
  if (!node.docker_available) {
    return {
      level: 'offline',
      score: Number.POSITIVE_INFINITY,
      dotClass: 'bg-zinc-400 dark:bg-zinc-500',
      badgeClass: 'border-zinc-500/25 bg-zinc-500/10 text-muted-foreground',
      triggerClass: 'border-border',
      textClass: 'text-muted-foreground',
      shortLabel: lang === 'zh' ? '无 Docker' : 'No Docker',
    }
  }
  const m = node.live_metrics
  if (!m) {
    return {
      level: 'unknown',
      score: 50,
      dotClass: 'bg-sky-500',
      badgeClass: 'border-sky-500/25 bg-sky-500/10 text-sky-600 dark:text-sky-400',
      triggerClass: 'border-sky-500/30',
      textClass: 'text-sky-600 dark:text-sky-400',
      shortLabel: lang === 'zh' ? '在线' : 'Online',
    }
  }

  const cpu = Math.max(0, m.cpu_pct ?? 0)
  const mem = Math.max(0, m.mem_pct ?? 0)
  const disk = Math.max(0, m.disk_pct ?? 0)
  const cores = node.system_info?.cpu_cores || 0
  const loadPct = cores > 0 && (m.load1 ?? 0) > 0 ? Math.min(100, (m.load1 / cores) * 100) : 0
  const computePeak = Math.max(cpu, mem, loadPct)
  const displayPeak = Math.min(100, Math.round(Math.max(computePeak, disk >= 80 ? disk : 0)))

  if (computePeak >= 80 || disk >= 90) {
    return {
      level: 'high',
      score: Math.max(computePeak, disk >= 90 ? disk : 0),
      dotClass: 'bg-rose-500',
      badgeClass: 'border-rose-500/30 bg-rose-500/10 text-rose-600 dark:text-rose-400',
      triggerClass: 'border-rose-500/45',
      textClass: 'text-rose-600 dark:text-rose-400',
      shortLabel: lang === 'zh' ? `高负载 ${displayPeak}%` : `High ${displayPeak}%`,
      cpuPct: cpu,
      memPct: mem,
      diskPct: disk,
    }
  }

  if (computePeak >= 55 || disk >= 80) {
    return {
      level: 'medium',
      score: Math.max(computePeak, disk >= 80 ? disk * 0.85 : 0),
      dotClass: 'bg-amber-500',
      badgeClass: 'border-amber-500/30 bg-amber-500/10 text-amber-600 dark:text-amber-400',
      triggerClass: 'border-amber-500/40',
      textClass: 'text-amber-600 dark:text-amber-400',
      shortLabel: lang === 'zh' ? `中等 ${displayPeak}%` : `Med ${displayPeak}%`,
      cpuPct: cpu,
      memPct: mem,
      diskPct: disk,
    }
  }

  return {
    level: 'low',
    score: computePeak,
    dotClass: 'bg-emerald-500',
    badgeClass: 'border-emerald-500/30 bg-emerald-500/10 text-emerald-600 dark:text-emerald-400',
    triggerClass: 'border-emerald-500/35',
    textClass: 'text-emerald-600 dark:text-emerald-400',
    shortLabel: lang === 'zh' ? `低负载 ${displayPeak}%` : `Low ${displayPeak}%`,
    cpuPct: cpu,
    memPct: mem,
    diskPct: disk,
  }
}

export function pickLowestLoadNode(nodes: NodeItem[]): NodeItem | undefined {
  if (nodes.length === 0) return undefined
  const usable = nodes.filter((n) => n.status === 'online' && n.docker_available)
  if (usable.length > 0) {
    return [...usable].sort((a, b) => getNodeLoadMeta(a, 'en').score - getNodeLoadMeta(b, 'en').score)[0]
  }
  return nodes.find((n) => n.status === 'online') ?? nodes[0]
}

function metricTone(val: number, warnAt = 55, highAt = 80): string {
  if (val >= highAt) return 'text-rose-600 dark:text-rose-400 font-medium'
  if (val >= warnAt) return 'text-amber-600 dark:text-amber-400 font-medium'
  return 'text-emerald-600 dark:text-emerald-400'
}

interface NodeSelectProps {
  nodes: NodeItem[]
  value: string
  onValueChange: (id: string) => void
  placeholder?: string
  disabled?: boolean
  fallbackName?: string
  showMetricsSummary?: boolean
}

export function NodeSelect({
  nodes,
  value,
  onValueChange,
  placeholder,
  disabled,
  fallbackName,
  showMetricsSummary = true,
}: NodeSelectProps) {
  const { lang } = useI18n()
  const selectedNode = nodes.find((n) => n.id === value)
  const selectedMeta = selectedNode ? getNodeLoadMeta(selectedNode, lang) : null
  const missingSelected = !!value && !selectedNode

  return (
    <div className="space-y-1.5">
      <Select value={value} onValueChange={onValueChange} disabled={disabled || (nodes.length === 0 && !missingSelected)}>
        <SelectTrigger className={cn('[&>span]:min-w-0 [&>span]:flex [&>span]:items-center [&>span]:truncate', selectedMeta?.triggerClass)}>
          <SelectValue placeholder={placeholder} />
        </SelectTrigger>
        <SelectContent>
          {missingSelected && (
            <SelectItem value={value} disabled>
              <span className="inline-flex min-w-0 items-center gap-2">
                <span className="h-2 w-2 shrink-0 rounded-full bg-zinc-400" />
                <span className="truncate">{fallbackName || value}</span>
                <span className="shrink-0 rounded-full border border-zinc-500/25 bg-zinc-500/10 px-1.5 py-0.5 font-mono text-[10px] leading-none text-muted-foreground">
                  {lang === 'zh' ? '不可用' : 'Unavailable'}
                </span>
              </span>
            </SelectItem>
          )}
          {nodes.map((n) => {
            const meta = getNodeLoadMeta(n, lang)
            return (
              <SelectItem key={n.id} value={n.id}>
                <span className="inline-flex min-w-0 items-center gap-2">
                  <span className={cn('h-2 w-2 shrink-0 rounded-full', meta.dotClass)} />
                  <span className="truncate font-medium">{n.name}</span>
                  <span
                    className={cn(
                      'shrink-0 rounded-full border px-1.5 py-0.5 font-mono text-[10px] leading-none font-medium tabular-nums',
                      meta.badgeClass,
                    )}
                  >
                    {meta.shortLabel}
                  </span>
                </span>
              </SelectItem>
            )
          })}
        </SelectContent>
      </Select>

      {showMetricsSummary && selectedNode && selectedMeta && (
        <div className="flex flex-wrap items-center gap-x-2.5 gap-y-0.5 px-0.5 font-mono text-[10px] tabular-nums text-muted-foreground">
          {selectedMeta.cpuPct !== undefined && selectedMeta.memPct !== undefined && selectedMeta.diskPct !== undefined ? (
            <>
              <span className="inline-flex items-center gap-1">
                <span className={cn('h-1.5 w-1.5 rounded-full', selectedMeta.dotClass)} />
                CPU <span className={metricTone(selectedMeta.cpuPct)}>{selectedMeta.cpuPct.toFixed(0)}%</span>
              </span>
              <span>
                {lang === 'zh' ? '内存' : 'RAM'}{' '}
                <span className={metricTone(selectedMeta.memPct)}>{selectedMeta.memPct.toFixed(0)}%</span>
              </span>
              <span>
                {lang === 'zh' ? '磁盘' : 'Disk'}{' '}
                <span className={metricTone(selectedMeta.diskPct, 80, 90)}>{selectedMeta.diskPct.toFixed(0)}%</span>
              </span>
            </>
          ) : (
            <span className={cn('inline-flex items-center gap-1', selectedMeta.textClass)}>
              <span className={cn('h-1.5 w-1.5 rounded-full', selectedMeta.dotClass)} />
              {selectedMeta.shortLabel}
            </span>
          )}
        </div>
      )}
    </div>
  )
}
