import { clsx, type ClassValue } from 'clsx'
import { twMerge } from 'tailwind-merge'
import type { NodeItem, SwarmTask } from './api'

export function cn(...inputs: ClassValue[]) {
  return twMerge(clsx(inputs))
}

export function taskNodeInfo(task: SwarmTask, node: NodeItem | undefined, compose: boolean) {
  const member = task.node_id ? node?.cluster_members?.find((m) => m.swarm_node_id === task.node_id) : undefined
  const self = compose || (!!task.node_id && task.node_id === node?.system_info?.swarm_node_id)
  return {
    name: task.node_name || member?.node_name || (self ? node?.name : undefined),
    ip: member?.public_ip || (self ? node?.public_ip : undefined),
  }
}

export function formatBytes(bytes: number | undefined | null, decimals = 1): string {
  if (!bytes || bytes <= 0) return '0 B'
  const k = 1024
  const sizes = ['B', 'KB', 'MB', 'GB', 'TB']
  const i = Math.min(Math.floor(Math.log(bytes) / Math.log(k)), sizes.length - 1)
  return `${(bytes / Math.pow(k, i)).toFixed(decimals)} ${sizes[i]}`
}

export function formatRate(bps: number | undefined | null): string {
  if (!bps || bps <= 0) return '0 B/s'
  return `${formatBytes(bps, 1)}/s`
}

export function formatBitsRate(bytesPerSec: number | undefined | null): string {
  if (!bytesPerSec || bytesPerSec <= 0) return '0 bps'
  const bits = bytesPerSec * 8
  const k = 1000
  const units = ['bps', 'Kbps', 'Mbps', 'Gbps', 'Tbps']
  const i = Math.min(Math.floor(Math.log(bits) / Math.log(k)), units.length - 1)
  return `${(bits / Math.pow(k, i)).toFixed(i === 0 ? 0 : 1)} ${units[i]}`
}

export function formatLatency(ms: number | undefined | null, lang: 'zh' | 'en' = 'zh'): string {
  if (ms === undefined || ms === null || ms === 0) return '—'
  if (ms < 0) return lang === 'zh' ? '超时' : 'Timeout'
  if (ms < 10) return `${ms.toFixed(2)} ms`
  return `${ms.toFixed(1)} ms`
}

export function formatPPS(pps: number | undefined | null): string {
  if (!pps || pps <= 0) return '0 pps'
  if (pps >= 1_000_000) return `${(pps / 1_000_000).toFixed(1)}M pps`
  if (pps >= 1_000) return `${(pps / 1_000).toFixed(1)}K pps`
  return `${pps.toFixed(0)} pps`
}

export function formatHourShort(tsSec: number): string {
  if (!tsSec) return '—'
  const d = new Date(tsSec * 1000)
  return d.toLocaleTimeString([], { hour: '2-digit', minute: '2-digit', hour12: false })
}

export function formatMonthDay(tsSec: number): string {
  if (!tsSec) return '—'
  const d = new Date(tsSec * 1000)
  return `${String(d.getMonth() + 1).padStart(2, '0')}-${String(d.getDate()).padStart(2, '0')}`
}

export function formatUptime(sec: number | undefined | null, lang: 'zh' | 'en' = 'zh'): string {
  if (!sec || sec <= 0) return '—'
  const d = Math.floor(sec / 86400)
  const h = Math.floor((sec % 86400) / 3600)
  const m = Math.floor((sec % 3600) / 60)
  if (lang === 'zh') {
    if (d > 0) return `${d}天 ${h}时`
    if (h > 0) return `${h}时 ${m}分`
    return `${m}分钟`
  }
  if (d > 0) return `${d}d ${h}h`
  if (h > 0) return `${h}h ${m}m`
  return `${m}m`
}

export function formatTimeShort(tsSec: number): string {
  if (!tsSec) return '—'
  const d = new Date(tsSec * 1000)
  return d.toLocaleTimeString([], { hour: '2-digit', minute: '2-digit', second: '2-digit', hour12: false })
}

export function formatRelativeTime(tsSec: number, lang: 'zh' | 'en' = 'zh'): string {
  if (!tsSec) return lang === 'zh' ? '从未' : 'never'
  const diff = Math.max(0, Math.floor(Date.now() / 1000) - tsSec)
  if (lang === 'zh') {
    if (diff < 5) return '刚刚'
    if (diff < 60) return `${diff}秒前`
    if (diff < 3600) return `${Math.floor(diff / 60)}分钟前`
    if (diff < 86400) return `${Math.floor(diff / 3600)}小时前`
    return `${Math.floor(diff / 86400)}天前`
  }
  if (diff < 5) return 'just now'
  if (diff < 60) return `${diff}s ago`
  if (diff < 3600) return `${Math.floor(diff / 60)}m ago`
  if (diff < 86400) return `${Math.floor(diff / 3600)}h ago`
  return `${Math.floor(diff / 86400)}d ago`
}

export function formatDateTime(tsSec: number, lang: 'zh' | 'en' = 'zh'): string {
  if (!tsSec) return '—'
  return new Date(tsSec * 1000).toLocaleString(lang === 'zh' ? 'zh-CN' : 'en-US', {
    month: 'short',
    day: '2-digit',
    hour: '2-digit',
    minute: '2-digit',
    second: '2-digit',
    hour12: false,
  })
}
