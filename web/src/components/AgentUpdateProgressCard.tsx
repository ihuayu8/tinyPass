import React, { useState } from 'react'
import {
  CheckCircle2,
  ChevronDown,
  ChevronUp,
  Clock,
  Download,
  Loader2,
  RefreshCw,
  RotateCcw,
  SkipForward,
  X,
  XCircle,
} from 'lucide-react'
import { type AgentNodeUpdateState, type AgentUpdateJob } from '@/lib/api'
import { useI18n } from '@/lib/i18n'
import { Badge, Button, Card, CardContent, CardDescription, CardHeader, CardTitle, MetricBar } from '@/components/ui/primitives'

interface AgentUpdateProgressCardProps {
  job: AgentUpdateJob
  onDismiss: () => void
  onRetryNode: (nodeId: string) => void
}

function statusMeta(st: AgentNodeUpdateState['status'], lang: 'zh' | 'en') {
  switch (st) {
    case 'queued':
      return {
        label: lang === 'zh' ? '排队中' : 'Queued',
        variant: 'secondary' as const,
        icon: Clock,
        spin: false,
        barColor: 'sky' as const,
      }
    case 'checking':
      return {
        label: lang === 'zh' ? '校验版本' : 'Checking',
        variant: 'info' as const,
        icon: Loader2,
        spin: true,
        barColor: 'sky' as const,
      }
    case 'pulling':
      return {
        label: lang === 'zh' ? '拉取镜像中' : 'Pulling image',
        variant: 'info' as const,
        icon: Download,
        spin: false,
        barColor: 'sky' as const,
      }
    case 'restarting':
      return {
        label: lang === 'zh' ? '重建重启中' : 'Restarting',
        variant: 'warning' as const,
        icon: RefreshCw,
        spin: true,
        barColor: 'amber' as const,
      }
    case 'verifying':
      return {
        label: lang === 'zh' ? '等待上线校验' : 'Verifying',
        variant: 'warning' as const,
        icon: Loader2,
        spin: true,
        barColor: 'violet' as const,
      }
    case 'up_to_date':
      return {
        label: lang === 'zh' ? '已是最新' : 'Up to date',
        variant: 'success' as const,
        icon: CheckCircle2,
        spin: false,
        barColor: 'emerald' as const,
      }
    case 'succeeded':
      return {
        label: lang === 'zh' ? '更新成功' : 'Updated',
        variant: 'success' as const,
        icon: CheckCircle2,
        spin: false,
        barColor: 'emerald' as const,
      }
    case 'skipped':
      return {
        label: lang === 'zh' ? '离线跳过' : 'Skipped',
        variant: 'outline' as const,
        icon: SkipForward,
        spin: false,
        barColor: 'sky' as const,
      }
    case 'failed':
      return {
        label: lang === 'zh' ? '更新失败' : 'Failed',
        variant: 'destructive' as const,
        icon: XCircle,
        spin: false,
        barColor: 'rose' as const,
      }
  }
}

export function AgentUpdateProgressCard({ job, onDismiss, onRetryNode }: AgentUpdateProgressCardProps) {
  const { lang } = useI18n()
  const [expandedLogs, setExpandedLogs] = useState<Record<string, boolean>>({})

  const isRunning = job.status === 'running'
  const borderClass = isRunning
    ? 'border-sky-500/40 bg-sky-500/[0.03]'
    : job.failed > 0
      ? 'border-amber-500/40 bg-amber-500/[0.03]'
      : 'border-emerald-500/35 bg-emerald-500/[0.03]'

  return (
    <Card className={borderClass}>
      <CardHeader className="pb-3">
        <div className="flex flex-wrap items-start justify-between gap-3">
          <div className="min-w-0 space-y-1">
            <CardTitle className="flex flex-wrap items-center gap-2 text-sm">
              {isRunning ? (
                <Loader2 className="h-4 w-4 animate-spin text-sky-400" />
              ) : job.failed > 0 ? (
                <XCircle className="h-4 w-4 text-amber-500" />
              ) : (
                <CheckCircle2 className="h-4 w-4 text-emerald-500" />
              )}
              <span>
                {isRunning
                  ? lang === 'zh'
                    ? '正在校验并更新集群 Agent 版本...'
                    : 'Updating Cluster Agents...'
                  : lang === 'zh'
                    ? '集群 Agent 版本校验与更新完成'
                    : 'Cluster Agent Update Completed'}
              </span>
              <Badge variant="outline" className="font-mono text-[10px]">
                v{job.target_version}
              </Badge>
              <Badge variant={isRunning ? 'info' : job.failed > 0 ? 'warning' : 'success'} className="font-mono text-[10px] tabular-nums">
                {job.progress_pct}%
              </Badge>
            </CardTitle>
            <CardDescription className="flex flex-wrap items-center gap-x-3 gap-y-1 font-mono text-[11px]">
              <span>{job.image}</span>
              <span>·</span>
              <span className="text-emerald-500">
                {lang === 'zh' ? '最新' : 'Latest'}: {job.up_to_date}
              </span>
              <span className="text-emerald-400">
                {lang === 'zh' ? '成功' : 'Updated'}: {job.succeeded}
              </span>
              {job.updating > 0 && (
                <span className="text-sky-400">
                  {lang === 'zh' ? '进行中' : 'Running'}: {job.updating}
                </span>
              )}
              {job.skipped > 0 && (
                <span className="text-muted-foreground">
                  {lang === 'zh' ? '跳过' : 'Skipped'}: {job.skipped}
                </span>
              )}
              {job.failed > 0 && (
                <span className="text-rose-400">
                  {lang === 'zh' ? '失败' : 'Failed'}: {job.failed}
                </span>
              )}
            </CardDescription>
          </div>
          {!isRunning && (
            <Button variant="ghost" size="icon" className="h-7 w-7 shrink-0" onClick={onDismiss} aria-label="Dismiss">
              <X className="h-3.5 w-3.5" />
            </Button>
          )}
        </div>
        <div className="pt-2">
          <MetricBar
            value={job.progress_pct}
            color={isRunning ? 'sky' : job.failed > 0 ? 'amber' : 'emerald'}
          />
        </div>
      </CardHeader>

      <CardContent className="space-y-2 pt-0">
        {job.nodes.length === 0 ? (
          <div className="rounded-lg border border-border/60 bg-background/40 px-3 py-2.5 text-xs text-muted-foreground">
            {lang === 'zh' ? '当前没有在线的远端 Agent 节点需要校验或更新。' : 'No online remote agent nodes found to check or update.'}
          </div>
        ) : (
          job.nodes.map((n) => {
            const meta = statusMeta(n.status, lang)
            const Icon = meta.icon
            const hasLogs = (n.logs?.length ?? 0) > 0
            const showLog = !!expandedLogs[n.node_id]
            return (
              <div
                key={n.node_id}
                className="rounded-lg border border-border/70 bg-background/50 p-3 space-y-2"
              >
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <div className="flex min-w-0 flex-wrap items-center gap-2">
                    <span className="truncate text-xs font-semibold">{n.node_name}</span>
                    <span className="font-mono text-[10px] text-muted-foreground">
                      v{n.current_version || '—'}
                      {n.new_version && n.new_version !== n.current_version ? ` → v${n.new_version}` : ''}
                    </span>
                    <Badge variant={meta.variant} className="text-[10px]">
                      <Icon className={`h-3 w-3 ${meta.spin ? 'animate-spin' : ''}`} />
                      {meta.label}
                    </Badge>
                  </div>
                  <div className="flex items-center gap-2">
                    <span className="font-mono text-[11px] tabular-nums text-muted-foreground">{n.progress_pct}%</span>
                    {n.status === 'failed' && !isRunning && (
                      <Button
                        size="sm"
                        variant="outline"
                        className="h-6 px-2 text-[10px]"
                        onClick={() => onRetryNode(n.node_id)}
                      >
                        <RotateCcw className="h-3 w-3" /> {lang === 'zh' ? '重试' : 'Retry'}
                      </Button>
                    )}
                    {hasLogs && (
                      <Button
                        size="sm"
                        variant="ghost"
                        className="h-6 px-1.5 text-[10px] text-muted-foreground"
                        onClick={() => setExpandedLogs((prev) => ({ ...prev, [n.node_id]: !prev[n.node_id] }))}
                      >
                        {showLog ? <ChevronUp className="h-3 w-3" /> : <ChevronDown className="h-3 w-3" />}
                        {lang === 'zh' ? '日志' : 'Logs'}
                      </Button>
                    )}
                  </div>
                </div>

                <MetricBar value={n.progress_pct} color={meta.barColor} />

                <div className={`text-[11px] leading-relaxed ${n.error ? 'text-rose-500 dark:text-rose-400' : 'text-muted-foreground'}`}>
                  {n.error ? `${n.message}：${n.error}` : n.message}
                </div>

                {showLog && hasLogs && (
                  <pre className="max-h-40 overflow-y-auto rounded-md border border-border/60 bg-black/60 p-2.5 font-mono text-[10px] leading-relaxed text-zinc-300 whitespace-pre-wrap break-all">
                    {n.logs!.join('\n')}
                  </pre>
                )}
              </div>
            )
          })
        )}
      </CardContent>
    </Card>
  )
}
