import React, { useEffect, useRef, useState } from 'react'
import { Terminal } from '@xterm/xterm'
import { FitAddon } from '@xterm/addon-fit'
import '@xterm/xterm/css/xterm.css'
import { Plug, Power, RefreshCw, Terminal as TerminalIcon } from 'lucide-react'
import { useI18n } from '@/lib/i18n'
import { Badge, Button, Input, StatusDot } from '@/components/ui/primitives'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/overlays'

interface ContainerTerminalProps {
  serviceId: string
  isCompose?: boolean
}

export function ContainerTerminal({ serviceId, isCompose = false }: ContainerTerminalProps) {
  const { lang } = useI18n()
  const containerRef = useRef<HTMLDivElement>(null)
  const termRef = useRef<Terminal | null>(null)
  const fitRef = useRef<FitAddon | null>(null)
  const wsRef = useRef<WebSocket | null>(null)

  const [shell, setShell] = useState('/bin/sh')
  const [subService, setSubService] = useState('')
  const [connected, setConnected] = useState(false)
  const [connecting, setConnecting] = useState(false)

  const disconnect = () => {
    if (wsRef.current) {
      wsRef.current.close()
      wsRef.current = null
    }
    setConnected(false)
    setConnecting(false)
  }

  const connect = () => {
    disconnect()
    if (!containerRef.current) return

    if (!termRef.current) {
      const term = new Terminal({
        cursorBlink: true,
        fontSize: 12.5,
        fontFamily: '"JetBrains Mono", ui-monospace, SFMono-Regular, Menlo, monospace',
        lineHeight: 1.35,
        theme: {
          background: '#06070a',
          foreground: '#e4e4e7',
          cursor: '#38bdf8',
          selectionBackground: 'rgba(56, 189, 248, 0.25)',
          black: '#18181b',
          red: '#f43f5e',
          green: '#10b981',
          yellow: '#f59e0b',
          blue: '#38bdf8',
          magenta: '#a78bfa',
          cyan: '#22d3ee',
          white: '#f4f4f5',
        },
      })
      const fit = new FitAddon()
      term.loadAddon(fit)
      term.open(containerRef.current)
      fit.fit()
      termRef.current = term
      fitRef.current = fit
    } else {
      termRef.current.clear()
      fitRef.current?.fit()
    }

    const term = termRef.current
    const fit = fitRef.current
    setConnecting(true)

    const proto = window.location.protocol === 'https:' ? 'wss:' : 'ws:'
    const qs = new URLSearchParams({ shell })
    if (isCompose && subService.trim()) {
      qs.set('sub_service', subService.trim())
    }
    const wsURL = `${proto}//${window.location.host}/api/v1/services/${serviceId}/terminal?${qs.toString()}`
    const ws = new WebSocket(wsURL)
    ws.binaryType = 'arraybuffer'
    wsRef.current = ws

    ws.onopen = () => {
      setConnecting(false)
      setConnected(true)
      term.focus()
      if (fit) {
        fit.fit()
        ws.send(JSON.stringify({ type: 'resize', rows: term.rows, cols: term.cols }))
      }
    }

    ws.onmessage = (evt) => {
      if (evt.data instanceof ArrayBuffer) {
        term.write(new Uint8Array(evt.data))
      } else if (typeof evt.data === 'string') {
        term.write(evt.data)
      }
    }

    ws.onclose = () => {
      setConnected(false)
      setConnecting(false)
    }

    ws.onerror = () => {
      setConnected(false)
      setConnecting(false)
      term.writeln(`\r\n\x1b[31m[${lang === 'zh' ? '连接断开或容器未运行' : 'Connection error or container not running'}]\x1b[0m`)
    }

    const dataDisp = term.onData((data) => {
      if (ws.readyState === WebSocket.OPEN) {
        ws.send(JSON.stringify({ type: 'input', data }))
      }
    })

    const resizeDisp = term.onResize(({ rows, cols }) => {
      if (ws.readyState === WebSocket.OPEN) {
        ws.send(JSON.stringify({ type: 'resize', rows, cols }))
      }
    })

    ws.addEventListener('close', () => {
      dataDisp.dispose()
      resizeDisp.dispose()
    })
  }

  useEffect(() => {
    const el = containerRef.current
    if (!el) return
    const ro = new ResizeObserver(() => {
      fitRef.current?.fit()
    })
    ro.observe(el)
    return () => {
      ro.disconnect()
      disconnect()
      termRef.current?.dispose()
      termRef.current = null
    }
  }, [serviceId])

  return (
    <div className="space-y-3">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex flex-wrap items-center gap-2">
          <Badge variant={connected ? 'success' : 'secondary'} className="font-mono text-[10px]">
            <StatusDot status={connected ? 'online' : 'stopped'} pulse={connected} />
            {connected ? (lang === 'zh' ? '已连接 PTY' : 'PTY Connected') : lang === 'zh' ? '未连接' : 'Disconnected'}
          </Badge>
          <div className="w-32 max-w-full">
            <Select value={shell} onValueChange={setShell}>
              <SelectTrigger className="h-8 text-xs font-mono">
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value="/bin/sh">/bin/sh</SelectItem>
                <SelectItem value="/bin/bash">/bin/bash</SelectItem>
                <SelectItem value="/bin/ash">/bin/ash</SelectItem>
              </SelectContent>
            </Select>
          </div>
          {isCompose && (
            <Input
              className="h-8 w-40 text-xs font-mono"
              placeholder={lang === 'zh' ? '子服务名（可选）' : 'Sub-service (opt)'}
              value={subService}
              onChange={(e) => setSubService(e.target.value)}
            />
          )}
        </div>
        <div className="flex items-center gap-2">
          {!connected ? (
            <Button size="sm" onClick={connect} disabled={connecting}>
              <Plug className="h-3.5 w-3.5" />
              {connecting ? (lang === 'zh' ? '正在接入...' : 'Connecting...') : lang === 'zh' ? '连接容器终端' : 'Connect Shell'}
            </Button>
          ) : (
            <>
              <Button size="sm" variant="outline" onClick={connect}>
                <RefreshCw className="h-3.5 w-3.5" /> {lang === 'zh' ? '重连' : 'Reconnect'}
              </Button>
              <Button size="sm" variant="destructive" onClick={disconnect}>
                <Power className="h-3.5 w-3.5" /> {lang === 'zh' ? '断开' : 'Disconnect'}
              </Button>
            </>
          )}
        </div>
      </div>

      <div className="relative overflow-hidden rounded-lg border border-border bg-[#06070a]">
        {!connected && !connecting && (
          <div className="pointer-events-none absolute inset-0 z-10 flex flex-col items-center justify-center bg-[#06070a]/85 text-center p-6">
            <TerminalIcon className="h-7 w-7 text-muted-foreground/50 mb-2" />
            <div className="text-xs font-medium text-zinc-300">
              {lang === 'zh' ? '交互式容器 PTY 终端（支持本地与远端 Agent 节点）' : 'Interactive Container PTY Terminal (Local & Remote Agents)'}
            </div>
            <p className="text-[11px] text-muted-foreground mt-1">
              {lang === 'zh' ? '点击上方「连接容器终端」直接进入容器 Shell，支持自动窗口尺寸适配。' : 'Click "Connect Shell" to attach an interactive TTY inside the running container.'}
            </p>
          </div>
        )}
        <div ref={containerRef} className="h-[340px] w-full p-1.5 sm:h-[460px] sm:p-2" />
      </div>
    </div>
  )
}
