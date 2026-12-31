import React from 'react'
import {
  Area,
  AreaChart,
  Bar,
  BarChart,
  CartesianGrid,
  ResponsiveContainer,
  Tooltip,
  XAxis,
  YAxis,
} from 'recharts'
import { formatBytes, formatHourShort, formatMonthDay, formatTimeShort } from '@/lib/utils'
import { useI18n } from '@/lib/i18n'

export interface SeriesConfig {
  key: string
  label: string
  color: string
  unit?: string
}

interface TelemetryAreaChartProps {
  data: Record<string, any>[]
  series: SeriesConfig[]
  height?: number
  yDomain?: [number | 'auto', number | 'auto']
  yUnit?: string
  valueFormatter?: (v: number) => string
  connectNulls?: boolean
  emptyText?: string
}

export function TelemetryAreaChart({
  data,
  series,
  height = 220,
  yDomain,
  yUnit = '',
  valueFormatter,
  connectNulls = false,
  emptyText,
}: TelemetryAreaChartProps) {
  const { t } = useI18n()

  if (!data || data.length === 0) {
    return (
      <div
        style={{ height }}
        className="flex items-center justify-center rounded-lg border border-dashed border-border/70 text-xs text-muted-foreground font-mono"
      >
        {emptyText || t('mon.chartCollecting')}
      </div>
    )
  }

  return (
    <div style={{ width: '100%', height }}>
      <ResponsiveContainer width="100%" height="100%">
        <AreaChart data={data} margin={{ top: 8, right: 16, left: -2, bottom: 0 }}>
          <defs>
            {series.map((s) => (
              <linearGradient key={s.key} id={`grad-${s.key}`} x1="0" y1="0" x2="0" y2="1">
                <stop offset="0%" stopColor={s.color} stopOpacity={0.28} />
                <stop offset="100%" stopColor={s.color} stopOpacity={0.01} />
              </linearGradient>
            ))}
          </defs>
          <CartesianGrid strokeDasharray="3 3" stroke="rgba(161,161,170,0.12)" vertical={false} />
          <XAxis
            dataKey="ts_sec"
            tickFormatter={(v) => formatTimeShort(Number(v))}
            tick={{ fontSize: 10, fill: '#71717a', fontFamily: 'JetBrains Mono' }}
            axisLine={false}
            tickLine={false}
            minTickGap={36}
          />
          <YAxis
            domain={yDomain}
            tickFormatter={(v) => (valueFormatter ? valueFormatter(Number(v)) : `${v}${yUnit}`)}
            tick={{ fontSize: 10, fill: '#71717a', fontFamily: 'JetBrains Mono' }}
            axisLine={false}
            tickLine={false}
            width={80}
          />
          <Tooltip
            contentStyle={{
              backgroundColor: 'var(--popover)',
              border: '1px solid var(--border)',
              borderRadius: '8px',
              fontSize: '11px',
              fontFamily: 'JetBrains Mono',
              boxShadow: '0 10px 30px rgba(0,0,0,0.35)',
            }}
            labelFormatter={(v) => formatTimeShort(Number(v))}
            formatter={(value: any, name: string) => {
              const cfg = series.find((s) => s.label === name || s.key === name)
              if (value === null || value === undefined) {
                return ['—', cfg?.label ?? name]
              }
              const num = Number(value)
              const formatted = valueFormatter ? valueFormatter(num) : `${num.toFixed(1)}${cfg?.unit ?? yUnit}`
              return [formatted, cfg?.label ?? name]
            }}
          />
          {series.map((s) => (
            <Area
              key={s.key}
              type="monotone"
              dataKey={s.key}
              name={s.label}
              stroke={s.color}
              strokeWidth={1.75}
              fill={`url(#grad-${s.key})`}
              connectNulls={connectNulls}
              dot={data.length <= 1 ? { r: 3, strokeWidth: 1.5 } : false}
              isAnimationActive={false}
            />
          ))}
        </AreaChart>
      </ResponsiveContainer>
    </div>
  )
}

export function TrafficVolumeChart({
  data,
  mode,
  height = 220,
}: {
  data: { ts: number; rx_bytes: number; tx_bytes: number }[]
  mode: 'hourly' | 'daily'
  height?: number
}) {
  const { lang } = useI18n()

  if (!data || data.length === 0) {
    return (
      <div
        style={{ height }}
        className="flex items-center justify-center rounded-lg border border-dashed border-border/70 text-xs text-muted-foreground font-mono"
      >
        {lang === 'zh' ? '正在累计流量统计数据...' : 'Accumulating traffic volume statistics...'}
      </div>
    )
  }

  const fmtTick = (ts: number) => (mode === 'hourly' ? formatHourShort(ts) : formatMonthDay(ts))

  return (
    <div style={{ width: '100%', height }}>
      <ResponsiveContainer width="100%" height="100%">
        <BarChart data={data} margin={{ top: 8, right: 16, left: -2, bottom: 0 }}>
          <CartesianGrid strokeDasharray="3 3" stroke="rgba(161,161,170,0.12)" vertical={false} />
          <XAxis
            dataKey="ts"
            tickFormatter={(v) => fmtTick(Number(v))}
            tick={{ fontSize: 10, fill: '#71717a', fontFamily: 'JetBrains Mono' }}
            axisLine={false}
            tickLine={false}
            minTickGap={24}
          />
          <YAxis
            tickFormatter={(v) => formatBytes(Number(v), 0)}
            tick={{ fontSize: 10, fill: '#71717a', fontFamily: 'JetBrains Mono' }}
            axisLine={false}
            tickLine={false}
            width={72}
          />
          <Tooltip
            contentStyle={{
              backgroundColor: 'var(--popover)',
              border: '1px solid var(--border)',
              borderRadius: '8px',
              fontSize: '11px',
              fontFamily: 'JetBrains Mono',
              boxShadow: '0 10px 30px rgba(0,0,0,0.35)',
            }}
            labelFormatter={(v) => {
              const d = new Date(Number(v) * 1000)
              return mode === 'hourly'
                ? `${formatMonthDay(Number(v))} ${formatHourShort(Number(v))}`
                : d.toLocaleDateString(lang === 'zh' ? 'zh-CN' : 'en-US', {
                    year: 'numeric',
                    month: '2-digit',
                    day: '2-digit',
                  })
            }}
            formatter={(value: any, name: string) => [formatBytes(Number(value ?? 0), 2), name]}
          />
          <Bar
            dataKey="rx_bytes"
            name={lang === 'zh' ? '入站流量 (Rx)' : 'Inbound (Rx)'}
            stackId="traffic"
            fill="#10b981"
            isAnimationActive={false}
          />
          <Bar
            dataKey="tx_bytes"
            name={lang === 'zh' ? '出站流量 (Tx)' : 'Outbound (Tx)'}
            stackId="traffic"
            fill="#38bdf8"
            radius={[3, 3, 0, 0]}
            isAnimationActive={false}
          />
        </BarChart>
      </ResponsiveContainer>
    </div>
  )
}

export function StatusStackedChart({
  data,
  height = 200,
}: {
  data: Record<string, any>[]
  height?: number
}) {
  const { t, lang } = useI18n()

  if (!data || data.length === 0) {
    return (
      <div
        style={{ height }}
        className="flex items-center justify-center rounded-lg border border-dashed border-border/70 text-xs text-muted-foreground font-mono"
      >
        {t('mon.chartWaitingProxy')}
      </div>
    )
  }

  return (
    <div style={{ width: '100%', height }}>
      <ResponsiveContainer width="100%" height="100%">
        <BarChart data={data} margin={{ top: 8, right: 16, left: -6, bottom: 0 }}>
          <CartesianGrid strokeDasharray="3 3" stroke="rgba(161,161,170,0.12)" vertical={false} />
          <XAxis
            dataKey="ts_sec"
            tickFormatter={(v) => formatTimeShort(Number(v))}
            tick={{ fontSize: 10, fill: '#71717a', fontFamily: 'JetBrains Mono' }}
            axisLine={false}
            tickLine={false}
            minTickGap={36}
          />
          <YAxis
            tick={{ fontSize: 10, fill: '#71717a', fontFamily: 'JetBrains Mono' }}
            axisLine={false}
            tickLine={false}
          />
          <Tooltip
            contentStyle={{
              backgroundColor: 'var(--popover)',
              border: '1px solid var(--border)',
              borderRadius: '8px',
              fontSize: '11px',
              fontFamily: 'JetBrains Mono',
            }}
            labelFormatter={(v) => formatTimeShort(Number(v))}
          />
          <Bar dataKey="status_2xx" name={lang === 'zh' ? '2xx 成功' : '2xx OK'} stackId="s" fill="#10b981" isAnimationActive={false} />
          <Bar dataKey="status_3xx" name={lang === 'zh' ? '3xx 重定向' : '3xx Redirect'} stackId="s" fill="#38bdf8" isAnimationActive={false} />
          <Bar dataKey="status_4xx" name={lang === 'zh' ? '4xx 客户端错误' : '4xx Client'} stackId="s" fill="#f59e0b" isAnimationActive={false} />
          <Bar dataKey="status_5xx" name={lang === 'zh' ? '5xx 服务端错误' : '5xx Error'} stackId="s" fill="#f43f5e" radius={[2, 2, 0, 0]} isAnimationActive={false} />
        </BarChart>
      </ResponsiveContainer>
    </div>
  )
}
