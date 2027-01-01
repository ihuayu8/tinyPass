import React, { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { useLocation, useNavigate } from 'react-router-dom'
import { toast } from 'sonner'
import {
  AlertCircle,
  ArrowDown,
  Bot,
  Brain,
  CheckCircle2,
  ChevronDown,
  ChevronRight,
  FileText,
  History,
  Image as ImageIcon,
  Loader2,
  Maximize2,
  MessageSquare,
  Minimize2,
  Paperclip,
  Plug,
  Plus,
  Send,
  Settings2,
  Sparkles,
  Square,
  Trash2,
  Upload,
  Wrench,
  X,
} from 'lucide-react'
import {
  api,
  streamAISession,
  type AIAttachment,
  type AIConfig,
  type AIMessage,
  type AISession,
  type AIStreamEvent,
  type User,
} from '@/lib/api'
import { useI18n } from '@/lib/i18n'
import { cn, formatRelativeTime } from '@/lib/utils'
import { Badge, Button, Input, Label, Textarea } from '@/components/ui/primitives'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/overlays'
import { Markdown } from '@/components/Markdown'

interface ToolTrace {
  id: string
  name: string
  arguments?: Record<string, any>
  result?: string
  status: 'running' | 'success' | 'error'
  durationMs?: number
}

type UIMessageBlock =
  | { type: 'thinking'; content: string }
  | { type: 'text'; content: string }
  | { type: 'tool'; tool: ToolTrace }

interface UIMessage {
  id: string
  role: 'user' | 'assistant'
  content: string
  thinking?: string
  tools?: ToolTrace[]
  blocks: UIMessageBlock[]
  attachments?: AIAttachment[]
  error?: string
  status?: 'running' | 'done' | 'error' | 'stopped'
  ts: number
}

const MAX_ATTACHMENTS = 5
const MAX_IMAGE_BYTES = 4 * 1024 * 1024
const MAX_TEXT_FILE_BYTES = 1024 * 1024
const MAX_TEXT_CHARS = 120000
const ALLOWED_IMAGE_TYPES = new Set(['image/png', 'image/jpeg', 'image/webp', 'image/gif'])
const ATTACHMENT_ACCEPT =
  'image/png,image/jpeg,image/webp,image/gif,.txt,.log,.md,.json,.yaml,.yml,.toml,.ini,.env,.conf,.cfg,.sh,.bash,.py,.go,.ts,.tsx,.js,.jsx,.css,.html,.xml,.sql,.csv,Dockerfile'

function formatFileSize(bytes: number): string {
  if (bytes < 1024) return `${bytes} B`
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`
  return `${(bytes / 1024 / 1024).toFixed(1)} MB`
}

function readFileAsDataURL(file: File): Promise<string> {
  return new Promise((resolve, reject) => {
    const reader = new FileReader()
    reader.onload = () => resolve(String(reader.result || ''))
    reader.onerror = () => reject(reader.error || new Error('Failed to read file'))
    reader.readAsDataURL(file)
  })
}

function readFileAsText(file: File): Promise<string> {
  return new Promise((resolve, reject) => {
    const reader = new FileReader()
    reader.onload = () => resolve(String(reader.result || ''))
    reader.onerror = () => reject(reader.error || new Error('Failed to read file'))
    reader.readAsText(file, 'utf-8')
  })
}

export const AI_PROVIDER_PRESETS: {
  id: string
  label: string
  baseUrl: string
  models: string[]
  keyHint: string
}[] = [
  {
    id: 'deepseek',
    label: 'DeepSeek',
    baseUrl: 'https://api.deepseek.com/v1',
    models: ['deepseek-chat', 'deepseek-reasoner'],
    keyHint: 'sk-...',
  },
  {
    id: 'openai',
    label: 'OpenAI',
    baseUrl: 'https://api.openai.com/v1',
    models: ['gpt-4o-mini', 'gpt-4o', 'gpt-4.1-mini', 'gpt-4.1'],
    keyHint: 'sk-proj-...',
  },
  {
    id: 'gemini',
    label: 'Google Gemini',
    baseUrl: 'https://generativelanguage.googleapis.com/v1beta/openai',
    models: ['gemini-2.5-flash', 'gemini-2.5-pro'],
    keyHint: 'AIza...',
  },
  {
    id: 'anthropic',
    label: 'Anthropic Claude',
    baseUrl: 'https://api.anthropic.com/v1',
    models: ['claude-sonnet-4-5', 'claude-haiku-4-5'],
    keyHint: 'sk-ant-...',
  },
  {
    id: 'openrouter',
    label: 'OpenRouter',
    baseUrl: 'https://openrouter.ai/api/v1',
    models: ['openai/gpt-4o-mini', 'anthropic/claude-sonnet-4.5', 'deepseek/deepseek-chat'],
    keyHint: 'sk-or-...',
  },
  {
    id: 'ollama',
    label: 'Ollama (本地)',
    baseUrl: 'http://localhost:11434/v1',
    models: ['qwen2.5:7b', 'llama3.2:latest'],
    keyHint: '本地无需填写',
  },
  {
    id: 'custom',
    label: '自定义 OpenAI 兼容',
    baseUrl: '',
    models: [],
    keyHint: 'sk-...',
  },
]

const SESSION_KEY = 'tinypass_ai_session_v1'
const SCROLL_BOTTOM_THRESHOLD = 40

function detectPageContext(pathname: string) {
  const svcMatch = pathname.match(/^\/services\/([^/]+)/)
  const projMatch = pathname.match(/^\/projects\/([^/]+)/)
  const serverMatch = pathname.match(/^\/monitoring\/servers\/([^/]+)/)
  return {
    path: pathname,
    service_id: svcMatch?.[1] ? decodeURIComponent(svcMatch[1]) : '',
    project_id: projMatch?.[1] ? decodeURIComponent(projMatch[1]) : '',
    node_id: serverMatch?.[1] ? decodeURIComponent(serverMatch[1]) : '',
  }
}

function toUIMessage(m: AIMessage): UIMessage {
  const mappedTools: ToolTrace[] = (m.tools || []).map((t) => ({
    id: t.id,
    name: t.name,
    arguments: t.arguments,
    result: t.result,
    status: t.status,
    durationMs: t.duration_ms,
  }))

  let blocks: UIMessageBlock[] = []
  if (m.blocks && m.blocks.length > 0) {
    blocks = m.blocks
      .map((blk): UIMessageBlock | null => {
        if (blk.type === 'thinking' && blk.content) {
          return { type: 'thinking', content: blk.content }
        }
        if (blk.type === 'text' && blk.content) {
          return { type: 'text', content: blk.content }
        }
        if (blk.type === 'tool' && blk.tool) {
          return {
            type: 'tool',
            tool: {
              id: blk.tool.id,
              name: blk.tool.name,
              arguments: blk.tool.arguments,
              result: blk.tool.result,
              status: blk.tool.status,
              durationMs: blk.tool.duration_ms,
            },
          }
        }
        return null
      })
      .filter((b): b is UIMessageBlock => b !== null)
  } else if (m.role === 'assistant') {
    // Fallback for legacy persisted messages created before ordered blocks were stored.
    if (m.thinking) blocks.push({ type: 'thinking', content: m.thinking })
    for (const t of mappedTools) {
      blocks.push({ type: 'tool', tool: t })
    }
    if (m.content) blocks.push({ type: 'text', content: m.content })
  }

  return {
    id: m.id,
    role: m.role,
    content: m.content || '',
    thinking: m.thinking || '',
    tools: mappedTools,
    blocks,
    attachments: m.attachments && m.attachments.length > 0 ? m.attachments : undefined,
    error: m.error || undefined,
    status: m.status,
    ts: (m.created_at || 0) * 1000,
  }
}

function applyEventToMessages(prev: UIMessage[], evt: AIStreamEvent): UIMessage[] {
  let idx = evt.message_id ? prev.findIndex((m) => m.id === evt.message_id) : -1
  if (idx === -1) {
    for (let i = prev.length - 1; i >= 0; i--) {
      if (prev[i].role === 'assistant') {
        idx = i
        break
      }
    }
  }
  if (idx === -1) return prev
  return prev.map((m, i) => {
    if (i !== idx) return m
    switch (evt.type) {
      case 'delta': {
        const chunk = evt.content || ''
        if (!chunk) return m
        const blocks = [...m.blocks]
        const last = blocks[blocks.length - 1]
        if (last && last.type === 'text') {
          blocks[blocks.length - 1] = { type: 'text', content: last.content + chunk }
        } else {
          blocks.push({ type: 'text', content: chunk })
        }
        return { ...m, content: m.content + chunk, blocks, status: 'running' as const }
      }
      case 'thinking': {
        const chunk = evt.content || ''
        if (!chunk) return m
        const blocks = [...m.blocks]
        const last = blocks[blocks.length - 1]
        if (last && last.type === 'thinking') {
          blocks[blocks.length - 1] = { type: 'thinking', content: last.content + chunk }
        } else {
          blocks.push({ type: 'thinking', content: chunk })
        }
        return { ...m, thinking: (m.thinking || '') + chunk, blocks, status: 'running' as const }
      }
      case 'tool_start': {
        const tools = [...(m.tools || [])]
        const trace: ToolTrace = {
          id: evt.tool_id || `t-${tools.length}`,
          name: evt.tool_name || 'tool',
          arguments: evt.arguments,
          status: 'running' as const,
        }
        tools.push(trace)
        const blocks: UIMessageBlock[] = [...m.blocks, { type: 'tool', tool: trace }]
        return { ...m, tools, blocks, status: 'running' as const }
      }
      case 'tool_result': {
        const nextStatus = evt.is_error ? ('error' as const) : ('success' as const)
        let matchedTool = false
        const tools = (m.tools || []).map((t) => {
          if (evt.tool_id && t.id === evt.tool_id) {
            matchedTool = true
            return { ...t, result: evt.result, status: nextStatus, durationMs: evt.duration_ms }
          }
          return t
        })
        if (!matchedTool) {
          for (let j = tools.length - 1; j >= 0; j--) {
            if (tools[j].status === 'running') {
              tools[j] = { ...tools[j], result: evt.result, status: nextStatus, durationMs: evt.duration_ms }
              break
            }
          }
        }

        let matchedBlock = false
        const blocks = m.blocks.map((b) => {
          if (b.type === 'tool' && evt.tool_id && b.tool.id === evt.tool_id) {
            matchedBlock = true
            return {
              type: 'tool' as const,
              tool: { ...b.tool, result: evt.result, status: nextStatus, durationMs: evt.duration_ms },
            }
          }
          return b
        })
        if (!matchedBlock) {
          for (let j = blocks.length - 1; j >= 0; j--) {
            const b = blocks[j]
            if (b.type === 'tool' && b.tool.status === 'running') {
              blocks[j] = {
                type: 'tool',
                tool: { ...b.tool, result: evt.result, status: nextStatus, durationMs: evt.duration_ms },
              }
              break
            }
          }
        }
        return { ...m, tools, blocks }
      }
      case 'error':
        return { ...m, error: evt.content || 'Unknown AI error', status: 'error' as const }
      case 'done':
        return { ...m, status: m.status === 'running' ? ('done' as const) : m.status }
      default:
        return m
    }
  })
}

export function AIAssistant({
  open,
  onClose,
  user,
}: {
  open: boolean
  onClose: () => void
  user: User
}) {
  const { lang } = useI18n()
  const location = useLocation()
  const navigate = useNavigate()
  const isAdmin = user.global_role === 'owner' || user.global_role === 'admin'

  const [wide, setWide] = useState(false)
  const [configMode, setConfigMode] = useState(false)
  const [aiCfg, setAiCfg] = useState<AIConfig | null>(null)
  const [mcpToolCount, setMcpToolCount] = useState<number | null>(null)

  // Quick settings form state
  const [provider, setProvider] = useState('deepseek')
  const [baseUrl, setBaseUrl] = useState('https://api.deepseek.com/v1')
  const [apiKey, setApiKey] = useState('')
  const [model, setModel] = useState('deepseek-chat')
  const [testing, setTesting] = useState(false)
  const [saving, setSaving] = useState(false)

  // Chat state (sessions live on the server so tasks keep running when the drawer/page closes)
  const [messages, setMessages] = useState<UIMessage[]>([])
  const [sessions, setSessions] = useState<AISession[]>([])
  const [sessionId, setSessionId] = useState('')
  const [streaming, setStreaming] = useState(false)
  const [sending, setSending] = useState(false)
  const [historyOpen, setHistoryOpen] = useState(false)
  const [input, setInput] = useState('')
  const [pendingAttachments, setPendingAttachments] = useState<AIAttachment[]>([])
  const [dragActive, setDragActive] = useState(false)
  const [previewImage, setPreviewImage] = useState<{ name: string; src: string } | null>(null)
  const [showScrollToBottom, setShowScrollToBottom] = useState(false)
  const abortRef = useRef<AbortController | null>(null)
  const attemptAbortRef = useRef<AbortController | null>(null)
  const retryTimerRef = useRef<number | null>(null)
  const watchdogTimerRef = useRef<number | null>(null)
  const lastStreamActivityRef = useRef(0)
  const cursorRef = useRef(0)
  const sessionIdRef = useRef('')
  const openRef = useRef(open)
  const prevOpenRef = useRef(open)
  const streamingRef = useRef(false)
  streamingRef.current = streaming
  const scrollRef = useRef<HTMLDivElement | null>(null)
  const contentRef = useRef<HTMLDivElement | null>(null)
  const shouldAutoScrollRef = useRef(true)
  const programmaticSmoothRef = useRef(false)
  const smoothScrollTimerRef = useRef<number | null>(null)
  const lastScrollTopRef = useRef(0)
  const touchStartRef = useRef<{ x: number; y: number } | null>(null)
  const inputRef = useRef<HTMLTextAreaElement | null>(null)
  const fileInputRef = useRef<HTMLInputElement | null>(null)

  const pageCtx = useMemo(() => detectPageContext(location.pathname), [location.pathname])

  const getDistanceFromBottom = (el: HTMLElement) =>
    Math.max(0, el.scrollHeight - el.scrollTop - el.clientHeight)

  const clearSmoothScrollTimer = useCallback(() => {
    if (smoothScrollTimerRef.current !== null) {
      window.clearTimeout(smoothScrollTimerRef.current)
      smoothScrollTimerRef.current = null
    }
  }, [])

  const syncScrollToBottomButton = useCallback((el: HTMLElement | null) => {
    if (!el) {
      setShowScrollToBottom(false)
      return
    }
    const shouldShow = getDistanceFromBottom(el) > SCROLL_BOTTOM_THRESHOLD
    setShowScrollToBottom((prev) => (prev === shouldShow ? prev : shouldShow))
  }, [])

  const scheduleSmoothScrollFinish = useCallback(() => {
    clearSmoothScrollTimer()
    smoothScrollTimerRef.current = window.setTimeout(() => {
      smoothScrollTimerRef.current = null
      if (!programmaticSmoothRef.current) return
      programmaticSmoothRef.current = false
      const el = scrollRef.current
      if (!el) return
      if (shouldAutoScrollRef.current) {
        el.scrollTop = el.scrollHeight
        lastScrollTopRef.current = el.scrollTop
        setShowScrollToBottom(false)
      } else {
        syncScrollToBottomButton(el)
      }
    }, 160)
  }, [clearSmoothScrollTimer, syncScrollToBottomButton])

  const resetAutoScroll = useCallback(() => {
    shouldAutoScrollRef.current = true
    programmaticSmoothRef.current = false
    clearSmoothScrollTimer()
    setShowScrollToBottom(false)
  }, [clearSmoothScrollTimer])

  const handleScrollToBottomClick = useCallback(() => {
    const el = scrollRef.current
    if (!el) return
    shouldAutoScrollRef.current = true
    programmaticSmoothRef.current = true
    setShowScrollToBottom(false)
    el.scrollTo({ top: el.scrollHeight, behavior: 'smooth' })
    scheduleSmoothScrollFinish()
  }, [scheduleSmoothScrollFinish])

  const handleMessagesScroll = useCallback(
    (e: React.UIEvent<HTMLDivElement>) => {
      const el = e.currentTarget
      const distance = getDistanceFromBottom(el)
      const deltaTop = el.scrollTop - lastScrollTopRef.current
      lastScrollTopRef.current = el.scrollTop

      if (deltaTop < 0) {
        if (distance > 1) {
          clearSmoothScrollTimer()
          programmaticSmoothRef.current = false
          shouldAutoScrollRef.current = false
          syncScrollToBottomButton(el)
        } else {
          setShowScrollToBottom(false)
        }
        return
      }

      if (distance <= SCROLL_BOTTOM_THRESHOLD) {
        if (deltaTop > 0 || distance <= 1 || programmaticSmoothRef.current) {
          clearSmoothScrollTimer()
          programmaticSmoothRef.current = false
          shouldAutoScrollRef.current = true
        }
        setShowScrollToBottom(false)
        return
      }

      if (programmaticSmoothRef.current) {
        scheduleSmoothScrollFinish()
        return
      }

      syncScrollToBottomButton(el)
    },
    [clearSmoothScrollTimer, scheduleSmoothScrollFinish, syncScrollToBottomButton],
  )

  const handleMessagesWheel = useCallback(
    (e: React.WheelEvent<HTMLDivElement>) => {
      const el = scrollRef.current
      if (!el || el.scrollHeight <= el.clientHeight + 2) return
      if (e.deltaY < 0 && Math.abs(e.deltaY) > Math.abs(e.deltaX)) {
        clearSmoothScrollTimer()
        programmaticSmoothRef.current = false
        shouldAutoScrollRef.current = false
      }
    },
    [clearSmoothScrollTimer],
  )

  const handleMessagesTouchStart = useCallback((e: React.TouchEvent<HTMLDivElement>) => {
    const touch = e.touches[0]
    touchStartRef.current = touch ? { x: touch.clientX, y: touch.clientY } : null
  }, [])

  const handleMessagesTouchMove = useCallback(
    (e: React.TouchEvent<HTMLDivElement>) => {
      const touch = e.touches[0]
      const prev = touchStartRef.current
      if (!touch || !prev) return
      const dx = touch.clientX - prev.x
      const dy = touch.clientY - prev.y
      const el = scrollRef.current
      // Finger dragging downward scrolls the message viewport upward toward older messages.
      if (dy > 4 && Math.abs(dy) > Math.abs(dx) && el && el.scrollHeight > el.clientHeight + 2) {
        clearSmoothScrollTimer()
        programmaticSmoothRef.current = false
        shouldAutoScrollRef.current = false
      }
      touchStartRef.current = { x: touch.clientX, y: touch.clientY }
    },
    [clearSmoothScrollTimer],
  )

  const handleMessagesTouchEnd = useCallback(() => {
    touchStartRef.current = null
  }, [])

  const handleMessagesPointerDown = useCallback(() => {
    if (!programmaticSmoothRef.current) return
    clearSmoothScrollTimer()
    programmaticSmoothRef.current = false
    const el = scrollRef.current
    if (el && getDistanceFromBottom(el) > SCROLL_BOTTOM_THRESHOLD) {
      shouldAutoScrollRef.current = false
      syncScrollToBottomButton(el)
    }
  }, [clearSmoothScrollTimer, syncScrollToBottomButton])

  const loadConfig = async () => {
    try {
      const [cfg, mcpInfo] = await Promise.all([api.getAIConfig(), api.getMCPInfo().catch(() => null)])
      setAiCfg(cfg)
      setProvider(cfg.provider || 'deepseek')
      setBaseUrl(cfg.base_url || 'https://api.deepseek.com/v1')
      setModel(cfg.model || 'deepseek-chat')
      if (mcpInfo?.tools?.length) {
        setMcpToolCount(mcpInfo.tools.length)
      }
    } catch {}
  }

  useLayoutEffect(() => {
    const justOpened = open && !prevOpenRef.current
    prevOpenRef.current = open
    if (!open) return
    if (justOpened) {
      resetAutoScroll()
    }
    const el = scrollRef.current
    if (!el) return
    if (messages.length === 0) {
      resetAutoScroll()
      lastScrollTopRef.current = 0
      return
    }
    if (programmaticSmoothRef.current) return
    if (shouldAutoScrollRef.current) {
      el.scrollTop = el.scrollHeight
      lastScrollTopRef.current = el.scrollTop
      setShowScrollToBottom(false)
    } else {
      syncScrollToBottomButton(el)
    }
  }, [messages, streaming, open, resetAutoScroll, syncScrollToBottomButton])

  useEffect(() => {
    if (!open) return
    const scrollEl = scrollRef.current
    const contentEl = contentRef.current
    if (!scrollEl || !contentEl || typeof ResizeObserver === 'undefined') return

    const handleResize = (isViewportResize: boolean) => {
      if (programmaticSmoothRef.current) return
      if (shouldAutoScrollRef.current && (streamingRef.current || isViewportResize)) {
        scrollEl.scrollTop = scrollEl.scrollHeight
        lastScrollTopRef.current = scrollEl.scrollTop
        setShowScrollToBottom(false)
      } else {
        syncScrollToBottomButton(scrollEl)
      }
    }

    const viewportObserver = new ResizeObserver(() => handleResize(true))
    const contentObserver = new ResizeObserver(() => handleResize(false))
    viewportObserver.observe(scrollEl)
    contentObserver.observe(contentEl)
    return () => {
      viewportObserver.disconnect()
      contentObserver.disconnect()
    }
  }, [open, syncScrollToBottomButton])

  useEffect(() => () => clearSmoothScrollTimer(), [clearSmoothScrollTimer])

  const contextLabel = useMemo(() => {
    if (pageCtx.service_id) {
      return lang === 'zh' ? `当前服务 · ${pageCtx.service_id.slice(-8)}` : `Service · ${pageCtx.service_id.slice(-8)}`
    }
    if (pageCtx.project_id) {
      return lang === 'zh' ? `当前项目 · ${pageCtx.project_id.slice(-8)}` : `Project · ${pageCtx.project_id.slice(-8)}`
    }
    if (pageCtx.node_id) {
      return lang === 'zh' ? `当前服务器 · ${pageCtx.node_id.slice(-8)}` : `Server · ${pageCtx.node_id.slice(-8)}`
    }
    if (location.pathname.startsWith('/nodes')) return lang === 'zh' ? '服务器集群' : 'Clusters & Nodes'
    if (location.pathname.startsWith('/monitoring')) return lang === 'zh' ? '监控中心' : 'Monitoring'
    if (location.pathname.startsWith('/alerts')) return lang === 'zh' ? '告警中心' : 'Alerts'
    if (location.pathname.startsWith('/templates')) return lang === 'zh' ? '应用商店' : 'Templates'
    return lang === 'zh' ? '全局控制台' : 'Global Console'
  }, [pageCtx, location.pathname, lang])

  const starterPrompts = useMemo(() => {
    if (pageCtx.service_id) {
      return lang === 'zh'
        ? [
            '全面排查当前服务的故障、端口连通性、DNS 与 HTTPS 证书状态',
            '诊断当前服务的 Swarm 任务节点分布与最近报错日志',
            '执行 Swarm 集群多节点端口互测，检查当前服务发布端口是否通畅',
            '分析当前服务最近 1 小时的 CPU、内存与网络监控',
          ]
        : [
            'Run full fault, port, DNS & HTTPS TLS diagnostics for this service',
            'Inspect Swarm tasks, node placement, and recent error logs for this service',
            'Run multi-node Swarm port diagnostics for this service',
            'Analyze CPU, memory and network metrics for this service',
          ]
    }
    if (pageCtx.node_id) {
      return lang === 'zh'
        ? [
            '查看当前服务器的详细状态、Swarm 角色、IP 与资源负载',
            '列出当前服务器上运行中的容器，检查是否有不健康或频繁重启的容器',
            '检查当前服务器所属集群的节点连通性与健康巡检结果',
            '分析当前服务器最近 1 小时的 CPU、内存和磁盘趋势',
          ]
        : [
            'Inspect this server status, Swarm role, IPs, and resource metrics',
            'List live containers on this server and flag unhealthy or restarting ones',
            'Check cluster connectivity and health patrol for this server',
            'Analyze CPU, memory and disk trends for this server over 1h',
          ]
    }
    if (location.pathname.startsWith('/nodes')) {
      return lang === 'zh'
        ? [
            '列出所有集群及 Swarm 成员节点的状态、IP、Agent 版本与负载',
            '执行 Swarm 集群节点双向连通性与端口故障诊断',
            '执行全平台故障巡检（节点、Swarm 成员、服务、端口与证书）',
            '测试各节点 Agent 在线连通性与延迟 (Ping)',
          ]
        : [
            'List all clusters and Swarm member nodes with IPs, Agent version and load',
            'Run bidirectional Swarm cluster network & port diagnostics',
            'Run a full platform health & fault patrol across clusters and services',
            'Ping all registered cluster nodes to check connectivity and latency',
          ]
    }
    if (pageCtx.project_id) {
      return lang === 'zh'
        ? [
            '对当前项目执行故障巡检，检查异常服务、端口、容器重启与证书状态',
            '列出当前项目下所有服务、所属节点与运行状态',
            '帮我在当前项目部署一个 Redis 数据库',
            '帮我在当前项目部署一个 nginx:alpine 测试应用',
          ]
        : [
            'Run a health & fault check for services, ports, and domains in this project',
            'List all services, nodes, and status in this project',
            'Deploy a managed Redis database in this project',
            'Deploy an nginx:alpine test app in this project',
          ]
    }
    return lang === 'zh'
      ? [
          '执行全平台故障巡检（集群节点、Swarm 成员、服务、容器、证书与告警）',
          '查看所有集群节点与 Swarm 成员服务器的 IP、状态和资源负载',
          '执行 Swarm 集群网络连通性与端口排查诊断',
          '汇总当前所有项目和服务运行情况',
        ]
      : [
          'Run a full platform fault patrol (clusters, Swarm nodes, services, TLS & alerts)',
          'Inspect all cluster nodes and Swarm member servers with IPs and load',
          'Run Swarm cluster network connectivity and port diagnostics',
          'Summarize all projects and running Swarm services',
        ]
  }, [pageCtx, location.pathname, lang])

  const handleSelectProvider = (val: string) => {
    setProvider(val)
    const preset = AI_PROVIDER_PRESETS.find((p) => p.id === val)
    if (preset && preset.id !== 'custom') {
      setBaseUrl(preset.baseUrl)
      if (preset.models.length > 0) setModel(preset.models[0])
    }
  }

  const handleSaveQuickConfig = async (e: React.FormEvent) => {
    e.preventDefault()
    setSaving(true)
    try {
      const updated = await api.updateAIConfig({
        provider,
        base_url: baseUrl,
        api_key: apiKey,
        model,
      })
      setAiCfg(updated)
      setApiKey('')
      setConfigMode(false)
      toast.success(lang === 'zh' ? 'AI 模型配置已加密保存' : 'AI configuration saved')
    } catch (err: any) {
      toast.error(err?.message || 'Save failed')
    } finally {
      setSaving(false)
    }
  }

  const handleTestQuickConfig = async () => {
    setTesting(true)
    try {
      const res = await api.testAIConfig({
        provider,
        base_url: baseUrl,
        api_key: apiKey || undefined,
        model,
      })
      if (res.ok) {
        toast.success(res.message || (lang === 'zh' ? '连接测试成功' : 'Connection OK'))
      } else {
        toast.error(res.error || 'Connection failed')
      }
    } catch (err: any) {
      toast.error(err?.message || 'Connection test failed')
    } finally {
      setTesting(false)
    }
  }

  const setActiveSession = (id: string) => {
    sessionIdRef.current = id
    setSessionId(id)
    try {
      if (id) localStorage.setItem(SESSION_KEY, id)
      else localStorage.removeItem(SESSION_KEY)
    } catch {}
  }

  const clearWatchdog = () => {
    if (watchdogTimerRef.current !== null) {
      window.clearTimeout(watchdogTimerRef.current)
      watchdogTimerRef.current = null
    }
  }

  const stopConnection = () => {
    clearWatchdog()
    attemptAbortRef.current?.abort()
    attemptAbortRef.current = null
    abortRef.current?.abort()
    abortRef.current = null
    if (retryTimerRef.current !== null) {
      window.clearTimeout(retryTimerRef.current)
      retryTimerRef.current = null
    }
  }

  const refreshSessions = async () => {
    try {
      const list = await api.listAISessions()
      setSessions(list)
    } catch {}
  }

  const startStream = (sid: string, after: number) => {
    if (!openRef.current || sessionIdRef.current !== sid) return
    stopConnection()
    const ctrl = new AbortController()
    abortRef.current = ctrl
    setStreaming(true)
    let cursor = after
    let finished = false
    let consecutiveFailures = 0
    cursorRef.current = after
    lastStreamActivityRef.current = Date.now()

    const MAX_CONSECUTIVE_FAILURES = 12
    const SSE_STALE_TIMEOUT_MS = 35_000

    const armWatchdog = (attemptCtrl: AbortController) => {
      clearWatchdog()
      lastStreamActivityRef.current = Date.now()
      watchdogTimerRef.current = window.setTimeout(() => {
        watchdogTimerRef.current = null
        if (abortRef.current !== ctrl || attemptAbortRef.current !== attemptCtrl || finished) return
        // No bytes (including 10s server heartbeats) for 35s: recycle stale/half-open connection.
        attemptCtrl.abort()
      }, SSE_STALE_TIMEOUT_MS)
    }

    const scheduleRetry = (from: number, failures: number) => {
      if (abortRef.current !== ctrl || ctrl.signal.aborted || finished) return
      if (!openRef.current || sessionIdRef.current !== sid) return
      if (failures > MAX_CONSECUTIVE_FAILURES) {
        setStreaming(false)
        toast.error(
          lang === 'zh'
            ? 'AI 流式连接多次中断，请重新打开助手以同步最新进度'
            : 'AI stream disconnected repeatedly; reopen the assistant to resync',
        )
        return
      }
      if (retryTimerRef.current !== null) window.clearTimeout(retryTimerRef.current)
      // Clean proxy recycles or watchdog recoveries reconnect promptly without burning failure budget.
      const delay =
        failures === 0 ? 400 : Math.min(1000 * Math.pow(1.6, Math.min(failures, 5)), 10000)
      retryTimerRef.current = window.setTimeout(async () => {
        retryTimerRef.current = null
        if (abortRef.current !== ctrl || ctrl.signal.aborted || !openRef.current || sessionIdRef.current !== sid) return
        try {
          const detail = await api.getAISession(sid)
          if (abortRef.current !== ctrl || ctrl.signal.aborted || sessionIdRef.current !== sid) return
          consecutiveFailures = 0
          setMessages(detail.messages.map(toUIMessage))
          cursor = detail.cursor || 0
          cursorRef.current = cursor
          if (detail.running) {
            finished = false
            connect(cursor)
          } else {
            finished = true
            setStreaming(false)
            void refreshSessions()
          }
        } catch {
          consecutiveFailures = failures + 1
          scheduleRetry(from, consecutiveFailures)
        }
      }, delay)
    }

    const connect = (from: number) => {
      if (abortRef.current !== ctrl || ctrl.signal.aborted || !openRef.current || sessionIdRef.current !== sid) return
      attemptAbortRef.current?.abort()
      const attemptCtrl = new AbortController()
      attemptAbortRef.current = attemptCtrl

      const onOuterAbort = () => attemptCtrl.abort()
      ctrl.signal.addEventListener('abort', onOuterAbort, { once: true })
      armWatchdog(attemptCtrl)

      streamAISession(
        sid,
        from,
        (evt) => {
          if (abortRef.current !== ctrl || ctrl.signal.aborted) return
          consecutiveFailures = 0
          if (evt.seq && evt.seq > cursor) {
            cursor = evt.seq
            cursorRef.current = cursor
          }
          if (evt.type === 'done') {
            finished = true
            clearWatchdog()
            api
              .getAISession(sid)
              .then((detail) => {
                if (abortRef.current !== ctrl || ctrl.signal.aborted || sessionIdRef.current !== sid) return
                setMessages(detail.messages.map(toUIMessage))
                cursor = detail.cursor || cursor
                cursorRef.current = cursor
                if (detail.running && openRef.current) {
                  finished = false
                  setStreaming(true)
                  connect(cursor)
                } else {
                  setStreaming(false)
                  void refreshSessions()
                }
              })
              .catch(() => {
                if (abortRef.current !== ctrl || ctrl.signal.aborted) return
                finished = false
                consecutiveFailures += 1
                scheduleRetry(cursor, consecutiveFailures)
              })
            return
          }
          setMessages((prev) => applyEventToMessages(prev, evt))
        },
        attemptCtrl.signal,
        () => {
          if (abortRef.current !== ctrl || attemptAbortRef.current !== attemptCtrl) return
          consecutiveFailures = 0
          armWatchdog(attemptCtrl)
        },
      )
        .then(() => {
          ctrl.signal.removeEventListener('abort', onOuterAbort)
          if (attemptAbortRef.current === attemptCtrl) {
            clearWatchdog()
            attemptAbortRef.current = null
          }
          if (abortRef.current !== ctrl || ctrl.signal.aborted || finished) return
          if (openRef.current && sessionIdRef.current === sid) {
            // Proxy/gateway closed the stream cleanly before "done": reconnect promptly.
            scheduleRetry(cursor, 0)
          }
        })
        .catch((err: any) => {
          ctrl.signal.removeEventListener('abort', onOuterAbort)
          if (attemptAbortRef.current === attemptCtrl) {
            clearWatchdog()
            attemptAbortRef.current = null
          }
          if (abortRef.current !== ctrl || ctrl.signal.aborted || finished) return
          if (err?.name === 'AbortError' && attemptCtrl.signal.aborted) {
            // Watchdog or tab-resume aborted a stale fetch: resync and reconnect immediately.
            scheduleRetry(cursor, 0)
            return
          }
          consecutiveFailures += 1
          scheduleRetry(cursor, consecutiveFailures)
        })
    }

    connect(after)
  }

  const loadSessionDetail = async (id: string, autoSubscribe = true) => {
    try {
      const detail = await api.getAISession(id)
      if (sessionIdRef.current !== id) return
      setMessages(detail.messages.map(toUIMessage))
      cursorRef.current = detail.cursor || 0
      if (detail.running && autoSubscribe && openRef.current) {
        startStream(id, detail.cursor || 0)
      } else {
        setStreaming(false)
        if (!detail.running) void refreshSessions()
      }
    } catch (err: any) {
      const msg = String(err?.message || '').toLowerCase()
      if (sessionIdRef.current === id && (msg.includes('not found') || msg.includes('404'))) {
        setActiveSession('')
        setMessages([])
      }
    }
  }

  const syncActiveSession = async () => {
    stopConnection()
    try {
      const list = await api.listAISessions()
      setSessions(list)
      if (!openRef.current) return
      let target = ''
      try {
        target = localStorage.getItem(SESSION_KEY) || ''
      } catch {}
      if (target && !list.some((s) => s.id === target)) target = ''
      if (!target && list.length > 0) target = list[0].id
      if (target) {
        setActiveSession(target)
        await loadSessionDetail(target)
      } else {
        setActiveSession('')
        setMessages([])
        setStreaming(false)
      }
    } catch {}
  }

  useEffect(() => {
    openRef.current = open
    if (open) {
      loadConfig()
      void syncActiveSession()
      setTimeout(() => inputRef.current?.focus(), 120)
    } else {
      // Closing the drawer only detaches the SSE connection; the server task keeps running.
      stopConnection()
      resetAutoScroll()
      setStreaming(false)
      setHistoryOpen(false)
    }
  }, [open, resetAutoScroll])

  useEffect(() => {
    if (!open || !streaming) return
    const handleResume = () => {
      if (document.visibilityState === 'hidden') return
      if (!sessionIdRef.current) return
      if (Date.now() - lastStreamActivityRef.current > 12_000) {
        attemptAbortRef.current?.abort()
      }
    }
    document.addEventListener('visibilitychange', handleResume)
    window.addEventListener('online', handleResume)
    return () => {
      document.removeEventListener('visibilitychange', handleResume)
      window.removeEventListener('online', handleResume)
    }
  }, [open, streaming])

  useEffect(() => () => stopConnection(), [])

  const addFiles = async (fileList: FileList | File[]) => {
    const incoming = Array.from(fileList)
    if (incoming.length === 0) return

    const remainingSlots = MAX_ATTACHMENTS - pendingAttachments.length
    if (remainingSlots <= 0) {
      toast.error(
        lang === 'zh'
          ? `单条消息最多添加 ${MAX_ATTACHMENTS} 个附件`
          : `Maximum ${MAX_ATTACHMENTS} attachments per message`,
      )
      return
    }
    const batch = incoming.slice(0, remainingSlots)
    if (incoming.length > remainingSlots) {
      toast.warning(
        lang === 'zh'
          ? `已超出上限，仅添加前 ${remainingSlots} 个附件`
          : `Attachment limit reached; added first ${remainingSlots} file(s)`,
      )
    }

    const added: AIAttachment[] = []
    for (const file of batch) {
      const mime = (file.type || '').toLowerCase() === 'image/jpg' ? 'image/jpeg' : (file.type || '').toLowerCase()
      const lowerName = file.name.toLowerCase()
      const isImageByExt = /\.(png|jpe?g|webp|gif)$/.test(lowerName)
      const isImage = mime.startsWith('image/') || isImageByExt

      if (isImage) {
        const resolvedMime =
          mime && ALLOWED_IMAGE_TYPES.has(mime)
            ? mime
            : lowerName.endsWith('.png')
              ? 'image/png'
              : lowerName.endsWith('.webp')
                ? 'image/webp'
                : lowerName.endsWith('.gif')
                  ? 'image/gif'
                  : 'image/jpeg'
        if (!ALLOWED_IMAGE_TYPES.has(resolvedMime)) {
          toast.error(
            lang === 'zh'
              ? `图片 ${file.name} 格式不支持（支持 PNG/JPEG/WebP/GIF）`
              : `Unsupported image format for ${file.name} (PNG/JPEG/WebP/GIF only)`,
          )
          continue
        }
        if (file.size > MAX_IMAGE_BYTES) {
          toast.error(
            lang === 'zh'
              ? `图片 ${file.name} 超过 4 MB 大小限制`
              : `Image ${file.name} exceeds the 4 MB limit`,
          )
          continue
        }
        try {
          const dataUrl = await readFileAsDataURL(file)
          added.push({
            id: `att-${Date.now()}-${Math.random().toString(36).slice(2, 8)}`,
            name: file.name || `screenshot-${Date.now()}.png`,
            mime_type: resolvedMime,
            kind: 'image',
            size: file.size,
            data_url: dataUrl,
          })
        } catch {
          toast.error(lang === 'zh' ? `读取图片 ${file.name} 失败` : `Failed to read ${file.name}`)
        }
        continue
      }

      if (file.size > MAX_TEXT_FILE_BYTES) {
        toast.error(
          lang === 'zh'
            ? `文件 ${file.name} 超过 1 MB 大小限制`
            : `File ${file.name} exceeds the 1 MB limit`,
        )
        continue
      }
      try {
        let text = await readFileAsText(file)
        if (text.includes('\0')) {
          toast.error(
            lang === 'zh'
              ? `文件 ${file.name} 为二进制文件，请上传图片或纯文本/日志/配置文件`
              : `${file.name} appears to be binary; upload images or text/log/config files`,
          )
          continue
        }
        let truncated = false
        if (text.length > MAX_TEXT_CHARS) {
          text = text.slice(0, MAX_TEXT_CHARS)
          truncated = true
        }
        added.push({
          id: `att-${Date.now()}-${Math.random().toString(36).slice(2, 8)}`,
          name: file.name || 'file.txt',
          mime_type: mime || 'text/plain',
          kind: 'text',
          size: file.size,
          text,
          truncated,
        })
      } catch {
        toast.error(lang === 'zh' ? `读取文件 ${file.name} 失败` : `Failed to read ${file.name}`)
      }
    }

    if (added.length > 0) {
      setPendingAttachments((prev) => [...prev, ...added].slice(0, MAX_ATTACHMENTS))
    }
  }

  const removePendingAttachment = (id: string) => {
    setPendingAttachments((prev) => prev.filter((a) => a.id !== id))
  }

  const handleComposerPaste = (e: React.ClipboardEvent<HTMLTextAreaElement>) => {
    const files: File[] = []
    if (e.clipboardData?.files && e.clipboardData.files.length > 0) {
      for (const f of Array.from(e.clipboardData.files)) {
        files.push(f)
      }
    } else if (e.clipboardData?.items) {
      for (const item of Array.from(e.clipboardData.items)) {
        if (item.kind === 'file') {
          const f = item.getAsFile()
          if (f) files.push(f)
        }
      }
    }
    if (files.length > 0) {
      e.preventDefault()
      void addFiles(files)
    }
  }

  const sendMessage = async (textOverride?: string) => {
    const prompt = (textOverride ?? input).trim()
    const attachmentsToSend = textOverride !== undefined ? [] : pendingAttachments
    if ((!prompt && attachmentsToSend.length === 0) || sending || streaming) return
    if (!aiCfg?.configured) {
      toast.error(lang === 'zh' ? '请先配置 AI 模型' : 'Configure an AI model first')
      return
    }

    setInput('')
    if (textOverride === undefined) {
      setPendingAttachments([])
    }
    resetAutoScroll()
    setSending(true)
    const tempId = `temp-u-${Date.now()}`
    const tempUser: UIMessage = {
      id: tempId,
      role: 'user',
      content: prompt,
      blocks: [],
      attachments: attachmentsToSend.length > 0 ? attachmentsToSend : undefined,
      ts: Date.now(),
      status: 'done',
    }
    setMessages((prev) => [...prev, tempUser])

    try {
      let sid = sessionIdRef.current
      if (!sid) {
        const created = await api.createAISession({ context: { ...pageCtx, lang } })
        sid = created.id
        setActiveSession(sid)
        setSessions((prev) => [created, ...prev])
      }
      const res = await api.sendAISessionMessage(sid, {
        content: prompt,
        attachments: attachmentsToSend.length > 0 ? attachmentsToSend : undefined,
        context: { ...pageCtx, lang },
      })
      if (sessionIdRef.current !== sid) return
      setMessages((prev) => {
        const cleaned = prev.filter((m) => m.id !== tempId)
        return [...cleaned, toUIMessage(res.user_message), toUIMessage(res.assistant_message)]
      })
      cursorRef.current = res.cursor || 0
      void refreshSessions()
      startStream(sid, res.cursor || 0)
    } catch (err: any) {
      setMessages((prev) => prev.filter((m) => m.id !== tempId))
      setInput(prompt)
      if (attachmentsToSend.length > 0) {
        setPendingAttachments(attachmentsToSend)
      }
      toast.error(err?.message || 'Failed to send')
    } finally {
      setSending(false)
    }
  }

  const stopStreaming = async () => {
    const sid = sessionIdRef.current
    stopConnection()
    setStreaming(false)
    if (!sid) return
    try {
      await api.stopAISession(sid)
    } catch {}
    if (sessionIdRef.current === sid) {
      await loadSessionDetail(sid, false)
      void refreshSessions()
    }
  }

  const newChat = () => {
    stopConnection()
    resetAutoScroll()
    setActiveSession('')
    setMessages([])
    setPendingAttachments([])
    setStreaming(false)
    setHistoryOpen(false)
    cursorRef.current = 0
    if (openRef.current) setTimeout(() => inputRef.current?.focus(), 80)
  }

  const selectSession = (id: string) => {
    if (id === sessionIdRef.current) {
      setHistoryOpen(false)
      return
    }
    stopConnection()
    resetAutoScroll()
    setStreaming(false)
    setActiveSession(id)
    setMessages([])
    setHistoryOpen(false)
    void loadSessionDetail(id)
  }

  const deleteSession = async (id: string, e: React.MouseEvent) => {
    e.stopPropagation()
    if (!confirm(lang === 'zh' ? '确定删除该会话及其全部记录吗？' : 'Delete this conversation and all its messages?')) return
    try {
      await api.deleteAISession(id)
      if (sessionIdRef.current === id) {
        stopConnection()
        setActiveSession('')
        setMessages([])
        setStreaming(false)
      }
      await refreshSessions()
      toast.success(lang === 'zh' ? '会话已删除' : 'Conversation deleted')
    } catch (err: any) {
      toast.error(err?.message || 'Delete failed')
    }
  }

  if (!open) return null

  const activePreset = AI_PROVIDER_PRESETS.find((p) => p.id === provider)

  return (
    <div className="fixed inset-0 z-50 flex justify-end">
      {/* Subtle Backdrop */}
      <div className="fixed inset-0 bg-black/50 backdrop-blur-[2px] transition-opacity" onClick={onClose} />

      {/* Slide-over Obsidian Panel */}
      <div
        onDragOver={(e) => {
          if (e.dataTransfer?.types?.includes('Files')) {
            e.preventDefault()
            setDragActive(true)
          }
        }}
        onDragLeave={(e) => {
          if (e.currentTarget === e.target || !e.currentTarget.contains(e.relatedTarget as Node)) {
            setDragActive(false)
          }
        }}
        onDrop={(e) => {
          e.preventDefault()
          setDragActive(false)
          if (e.dataTransfer?.files && e.dataTransfer.files.length > 0) {
            void addFiles(e.dataTransfer.files)
          }
        }}
        className={cn(
          'relative z-10 flex h-[100dvh] flex-col overflow-hidden border-l border-border bg-background/95 shadow-2xl backdrop-blur-xl transition-all duration-200',
          wide ? 'w-full max-w-[700px]' : 'w-full max-w-[460px]',
        )}
      >
        {dragActive && (
          <div className="pointer-events-none absolute inset-0 z-30 flex flex-col items-center justify-center gap-2 border-2 border-dashed border-blue-400/70 bg-background/85 backdrop-blur-sm">
            <div className="flex h-12 w-12 items-center justify-center rounded-2xl bg-blue-500/15 text-blue-400">
              <Upload className="h-6 w-6" />
            </div>
            <div className="text-sm font-medium text-foreground">
              {lang === 'zh' ? '释放文件以添加为附件' : 'Drop files to attach'}
            </div>
            <div className="text-[11px] text-muted-foreground">
              {lang === 'zh'
                ? '支持图片截图、日志、Compose YAML、配置文件与代码'
                : 'Supports screenshots, logs, Compose YAML, configs & code'}
            </div>
          </div>
        )}
        {/* Header */}
        <div className="flex shrink-0 items-center justify-between gap-2 border-b border-border/80 px-3 pt-[max(0.75rem,env(safe-area-inset-top))] pb-3 sm:px-4">
          <div className="flex items-center gap-2.5 min-w-0">
            <div className="flex h-8 w-8 shrink-0 items-center justify-center rounded-lg bg-gradient-to-br from-blue-500/20 via-indigo-500/20 to-emerald-500/20 border border-blue-500/30 text-blue-400">
              <Sparkles className="h-4 w-4" />
            </div>
            <div className="min-w-0">
              <div className="flex items-center gap-2">
                <span className="text-sm font-semibold tracking-tight">tinyPass AI</span>
                <Badge variant="outline" className="text-[10px] font-mono px-1.5 py-0 h-4 border-blue-500/30 text-blue-400">
                  MCP
                </Badge>
              </div>
              <div className="flex items-center gap-1.5 mt-0.5 text-[11px] text-muted-foreground truncate">
                <span
                  className={cn(
                    'inline-block h-1.5 w-1.5 rounded-full',
                    streaming ? 'animate-pulse bg-blue-400' : 'bg-emerald-400',
                  )}
                />
                <span className="truncate">{contextLabel}</span>
                {streaming && (
                  <span className="shrink-0 text-[10px] text-blue-400">
                    · {lang === 'zh' ? '任务运行中' : 'Running'}
                  </span>
                )}
                {aiCfg?.configured && (
                  <span className="font-mono text-[10px] text-muted-foreground/70">· {aiCfg.model}</span>
                )}
              </div>
            </div>
          </div>

          <div className="flex shrink-0 items-center gap-0.5 sm:gap-1">
            <Button
              variant={historyOpen ? 'secondary' : 'ghost'}
              size="icon"
              className="h-8 w-8 sm:h-7 sm:w-7"
              title={lang === 'zh' ? '历史会话' : 'Conversation history'}
              onClick={() => {
                setHistoryOpen((v) => !v)
                if (!historyOpen) void refreshSessions()
              }}
            >
              <History className="h-3.5 w-3.5" />
            </Button>
            <Button
              variant="ghost"
              size="icon"
              className="h-8 w-8 sm:h-7 sm:w-7"
              title={lang === 'zh' ? '新建对话' : 'New chat'}
              onClick={newChat}
            >
              <Plus className="h-3.5 w-3.5" />
            </Button>
            <Button
              variant="ghost"
              size="icon"
              className="h-8 w-8 sm:h-7 sm:w-7"
              title={lang === 'zh' ? 'MCP 外部接入设置' : 'External MCP Settings'}
              onClick={() => {
                onClose()
                navigate('/settings?tab=mcp-ai')
              }}
            >
              <Plug className="h-3.5 w-3.5" />
            </Button>
            {isAdmin && (
              <Button
                variant={configMode ? 'secondary' : 'ghost'}
                size="icon"
                className="h-8 w-8 sm:h-7 sm:w-7"
                title={lang === 'zh' ? '模型配置' : 'Model Settings'}
                onClick={() => setConfigMode((v) => !v)}
              >
                <Settings2 className="h-3.5 w-3.5" />
              </Button>
            )}
            <Button
              variant="ghost"
              size="icon"
              className="hidden h-7 w-7 sm:inline-flex"
              title={wide ? (lang === 'zh' ? '窄屏模式' : 'Compact') : (lang === 'zh' ? '宽屏模式' : 'Expand')}
              onClick={() => setWide((w) => !w)}
            >
              {wide ? <Minimize2 className="h-3.5 w-3.5" /> : <Maximize2 className="h-3.5 w-3.5" />}
            </Button>
            <Button variant="ghost" size="icon" className="h-8 w-8 sm:h-7 sm:w-7" onClick={onClose}>
              <X className="h-4 w-4" />
            </Button>
          </div>
        </div>

        {/* Conversation History Panel */}
        {historyOpen && (
          <div className="max-h-[42dvh] shrink-0 space-y-1 overflow-y-auto border-b border-border/80 bg-card/60 p-2">
            <div className="flex items-center justify-between px-1.5 pb-1">
              <span className="text-[10px] font-semibold uppercase tracking-wider text-muted-foreground">
                {lang === 'zh' ? '历史会话' : 'Conversations'}
              </span>
              <button
                type="button"
                onClick={newChat}
                className="flex items-center gap-1 rounded-md px-1.5 py-0.5 text-[10px] text-blue-400 hover:bg-accent cursor-pointer"
              >
                <Plus className="h-3 w-3" /> {lang === 'zh' ? '新对话' : 'New'}
              </button>
            </div>
            {sessions.length === 0 ? (
              <div className="px-2 py-3 text-center text-[11px] text-muted-foreground">
                {lang === 'zh' ? '暂无历史会话' : 'No conversations yet'}
              </div>
            ) : (
              sessions.map((s) => (
                <div
                  key={s.id}
                  onClick={() => selectSession(s.id)}
                  className={cn(
                    'group flex cursor-pointer items-center gap-2 rounded-lg px-2.5 py-2 text-xs transition-colors',
                    s.id === sessionId ? 'bg-accent text-foreground' : 'text-foreground/85 hover:bg-accent/60',
                  )}
                >
                  {s.running ? (
                    <Loader2 className="h-3.5 w-3.5 shrink-0 animate-spin text-blue-400" />
                  ) : (
                    <MessageSquare className="h-3.5 w-3.5 shrink-0 text-muted-foreground" />
                  )}
                  <div className="min-w-0 flex-1">
                    <div className="truncate text-[11px] font-medium">{s.title || (lang === 'zh' ? '新对话' : 'New chat')}</div>
                    <div className="mt-0.5 truncate font-mono text-[10px] text-muted-foreground">
                      {formatRelativeTime(s.updated_at, lang)}
                      {s.running ? (lang === 'zh' ? ' · 任务运行中' : ' · Running') : ''}
                    </div>
                  </div>
                  <button
                    type="button"
                    title={lang === 'zh' ? '删除会话' : 'Delete conversation'}
                    onClick={(e) => deleteSession(s.id, e)}
                    className="shrink-0 rounded p-1 text-muted-foreground opacity-100 transition-colors hover:bg-destructive/15 hover:text-rose-400 sm:opacity-0 sm:group-hover:opacity-100"
                  >
                    <Trash2 className="h-3 w-3" />
                  </button>
                </div>
              ))
            )}
          </div>
        )}

        {/* Inline Model Config View */}
        {(configMode || (aiCfg && !aiCfg.configured)) && (
          <div className="max-h-[55dvh] shrink-0 space-y-3 overflow-y-auto border-b border-border bg-card/70 p-4 sm:max-h-[70vh]">
            <div className="flex items-center justify-between">
              <div>
                <div className="text-xs font-semibold">
                  {lang === 'zh' ? '配置 AI 助手大模型' : 'Configure AI Assistant Model'}
                </div>
                <p className="text-[11px] text-muted-foreground mt-0.5">
                  {lang === 'zh'
                    ? '支持 DeepSeek、OpenAI、Gemini、Claude、Ollama 及任意 OpenAI 兼容中转接口；密钥采用 AES-256-GCM 加密存储。'
                    : 'Supports DeepSeek, OpenAI, Gemini, Anthropic Claude, Ollama, or any OpenAI-compatible endpoint.'}
                </p>
              </div>
              {aiCfg?.configured && (
                <Button size="sm" variant="ghost" className="h-7 text-xs" onClick={() => setConfigMode(false)}>
                  {lang === 'zh' ? '返回对话' : 'Back'}
                </Button>
              )}
            </div>

            {!isAdmin ? (
              <div className="rounded-lg border border-amber-500/30 bg-amber-500/5 p-3 text-xs text-amber-400">
                {lang === 'zh' ? '请联系管理员在「系统设置 → MCP 与 AI 助手」中配置大模型 API Key。' : 'Ask an admin to configure the AI model in Settings → MCP & AI.'}
              </div>
            ) : (
              <form onSubmit={handleSaveQuickConfig} className="space-y-3">
                <div className="grid grid-cols-1 gap-2.5 sm:grid-cols-2">
                  <div className="space-y-1">
                    <Label className="text-[11px]">{lang === 'zh' ? '模型服务商' : 'Provider'}</Label>
                    <Select value={provider} onValueChange={handleSelectProvider}>
                      <SelectTrigger className="h-8 text-xs">
                        <SelectValue />
                      </SelectTrigger>
                      <SelectContent>
                        {AI_PROVIDER_PRESETS.map((p) => (
                          <SelectItem key={p.id} value={p.id}>
                            {p.label}
                          </SelectItem>
                        ))}
                      </SelectContent>
                    </Select>
                  </div>
                  <div className="space-y-1">
                    <Label className="text-[11px]">{lang === 'zh' ? '模型名称' : 'Model'}</Label>
                    <Input
                      className="h-8 text-xs font-mono"
                      value={model}
                      onChange={(e) => setModel(e.target.value)}
                      placeholder="deepseek-chat"
                      required
                    />
                  </div>
                </div>

                {activePreset && activePreset.models.length > 0 && (
                  <div className="flex flex-wrap gap-1.5">
                    {activePreset.models.map((m) => (
                      <button
                        type="button"
                        key={m}
                        onClick={() => setModel(m)}
                        className={cn(
                          'rounded-md border px-2 py-0.5 font-mono text-[10px] transition-colors cursor-pointer',
                          model === m
                            ? 'border-blue-500/50 bg-blue-500/15 text-blue-300'
                            : 'border-border bg-secondary/40 text-muted-foreground hover:text-foreground',
                        )}
                      >
                        {m}
                      </button>
                    ))}
                  </div>
                )}

                <div className="space-y-1">
                  <Label className="text-[11px]">Base URL</Label>
                  <Input
                    className="h-8 text-xs font-mono"
                    value={baseUrl}
                    onChange={(e) => setBaseUrl(e.target.value)}
                    placeholder="https://api.deepseek.com/v1"
                    required
                  />
                </div>

                <div className="space-y-1">
                  <Label className="text-[11px] flex items-center gap-2">
                    <span>API Key</span>
                    {aiCfg?.api_key_set && (
                      <Badge variant="success" className="text-[10px] px-1.5 py-0 h-4">
                        {lang === 'zh' ? '已加密保存' : 'Saved'}
                      </Badge>
                    )}
                  </Label>
                  <Input
                    type="password"
                    className="h-8 text-xs font-mono"
                    value={apiKey}
                    onChange={(e) => setApiKey(e.target.value)}
                    placeholder={
                      aiCfg?.api_key_set
                        ? lang === 'zh'
                          ? '留空保持原有密钥不变'
                          : 'Leave blank to keep existing key'
                        : activePreset?.keyHint || 'sk-...'
                    }
                  />
                </div>

                <div className="flex items-center justify-end gap-2 pt-1">
                  <Button type="button" size="sm" variant="outline" className="h-8 text-xs" onClick={handleTestQuickConfig} disabled={testing}>
                    {testing && <Loader2 className="h-3 w-3 animate-spin" />}
                    {lang === 'zh' ? '测试连接' : 'Test'}
                  </Button>
                  <Button type="submit" size="sm" className="h-8 text-xs" disabled={saving}>
                    {saving && <Loader2 className="h-3 w-3 animate-spin" />}
                    {lang === 'zh' ? '保存并启用' : 'Save & Enable'}
                  </Button>
                </div>
              </form>
            )}
          </div>
        )}

        {/* Messages Scroll Area */}
        <div className="relative min-h-0 flex-1">
          <div
            ref={scrollRef}
            onScroll={handleMessagesScroll}
            onWheel={handleMessagesWheel}
            onTouchStart={handleMessagesTouchStart}
            onTouchMove={handleMessagesTouchMove}
            onTouchEnd={handleMessagesTouchEnd}
            onTouchCancel={handleMessagesTouchEnd}
            onPointerDown={handleMessagesPointerDown}
            className="h-full overflow-y-auto overscroll-contain px-4 py-4 [overflow-anchor:none]"
          >
            <div
              ref={contentRef}
              className={cn(
                messages.length === 0 ? 'flex min-h-full flex-col justify-center' : 'space-y-4',
              )}
            >
              {messages.length === 0 ? (
                <div className="flex flex-col justify-center py-6 space-y-5">
              <div className="text-center space-y-2">
                <div className="mx-auto flex h-11 w-11 items-center justify-center rounded-2xl bg-gradient-to-br from-blue-500/20 via-indigo-500/15 to-emerald-500/20 border border-blue-500/25 text-blue-400">
                  <Bot className="h-5 w-5" />
                </div>
                <h3 className="text-sm font-semibold">
                  {lang === 'zh' ? 'tinyPass 智能运维助手' : 'tinyPass DevOps Copilot'}
                </h3>
                <p className="text-xs text-muted-foreground max-w-xs mx-auto leading-relaxed">
                  {lang === 'zh'
                    ? `内置 ${mcpToolCount ?? '多项'} 项原生 MCP 运维工具，支持集群与 Swarm 成员节点巡检、网络与端口连通性诊断、服务故障与 DNS/TLS 排查、日志检索及部署控制。`
                    : `Equipped with ${mcpToolCount ?? 'native'} MCP tools for cluster & Swarm node inspection, network/port diagnostics, service & DNS/TLS troubleshooting, logs, and deployments.`}
                </p>
              </div>

              <div className="space-y-2">
                <div className="text-[10px] font-semibold uppercase tracking-wider text-muted-foreground px-1">
                  {lang === 'zh' ? '推荐指令' : 'Suggested Prompts'}
                </div>
                <div className="grid gap-2">
                  {starterPrompts.map((p) => (
                    <button
                      key={p}
                      type="button"
                      onClick={() => sendMessage(p)}
                      disabled={streaming || !aiCfg?.configured}
                      className="group flex items-center justify-between gap-2 rounded-lg border border-border/80 bg-card/50 px-3 py-2.5 text-left text-xs text-foreground/90 transition-all hover:border-blue-500/40 hover:bg-accent/60 disabled:opacity-50 cursor-pointer"
                    >
                      <span>{p}</span>
                      <ChevronRight className="h-3.5 w-3.5 shrink-0 text-muted-foreground transition-transform group-hover:translate-x-0.5 group-hover:text-blue-400" />
                    </button>
                  ))}
                </div>
              </div>
            </div>
          ) : (
            messages.map((m, msgIdx) => {
              const isLastMsg = msgIdx === messages.length - 1
              const isRunning = !m.error && (streaming || m.status === 'running') && isLastMsg
              const lastBlock = m.blocks.length > 0 ? m.blocks[m.blocks.length - 1] : null
              const hasActiveBlockSpinner =
                (lastBlock?.type === 'tool' && lastBlock.tool.status === 'running') ||
                lastBlock?.type === 'thinking'
              return (
                <div key={m.id} className={cn('flex flex-col gap-2', m.role === 'user' ? 'items-end' : 'items-start')}>
                  {m.role === 'user' ? (
                    <div className="flex max-w-[88%] flex-col items-end gap-1.5">
                      {m.attachments && m.attachments.length > 0 && (
                        <div className="flex flex-wrap justify-end gap-1.5">
                          {m.attachments.map((att) => (
                            <MessageAttachmentItem
                              key={att.id}
                              att={att}
                              lang={lang}
                              onPreviewImage={(src, name) => setPreviewImage({ src, name })}
                            />
                          ))}
                        </div>
                      )}
                      {m.content && (
                        <div className="rounded-2xl rounded-tr-sm bg-foreground text-background px-3.5 py-2 text-xs leading-relaxed whitespace-pre-wrap break-words">
                          {m.content}
                        </div>
                      )}
                    </div>
                  ) : (
                    <div className="w-full space-y-2">
                      {/* Render interleaved thinking, text, and tool blocks in exact chronological order */}
                      {m.blocks.map((block, idx) => {
                        const isLatestBlock = isRunning && idx === m.blocks.length - 1
                        if (block.type === 'thinking') {
                          return (
                            <ThinkingBlock
                              key={`${m.id}-think-${idx}`}
                              text={block.content}
                              streaming={isLatestBlock}
                              lang={lang}
                            />
                          )
                        }
                        if (block.type === 'tool') {
                          return <ToolCallCard key={`${m.id}-tool-${block.tool.id}-${idx}`} tool={block.tool} lang={lang} />
                        }
                        if (!block.content.trim()) return null
                        return (
                          <div
                            key={`${m.id}-text-${idx}`}
                            className="rounded-xl border border-border/70 bg-card/60 px-3.5 py-2.5 text-xs leading-relaxed text-foreground"
                          >
                            <Markdown content={block.content} />
                          </div>
                        )
                      })}

                      {/* Live progress indicator at the tail while agent is thinking / preparing next step */}
                      {isRunning && !hasActiveBlockSpinner && (
                        <div className="flex items-center gap-2 text-xs text-muted-foreground px-1">
                          <Loader2 className="h-3.5 w-3.5 animate-spin text-blue-400" />
                          <span>
                            {m.blocks.length === 0
                              ? lang === 'zh'
                                ? 'AI 正在思考并调用工具...'
                                : 'Thinking and calling tools...'
                              : lastBlock?.type === 'text'
                                ? lang === 'zh'
                                  ? 'AI 正在输出...'
                                  : 'Generating response...'
                                : lang === 'zh'
                                  ? 'AI 正在继续分析...'
                                  : 'Continuing analysis...'}
                          </span>
                        </div>
                      )}

                      {!isRunning && m.status === 'stopped' && m.blocks.length === 0 && (
                        <div className="px-1 text-[11px] text-muted-foreground">
                          {lang === 'zh' ? '已停止生成' : 'Generation stopped'}
                        </div>
                      )}

                      {/* Error banner */}
                      {m.error && (
                        <div className="flex items-start gap-2 rounded-lg border border-destructive/40 bg-destructive/10 px-3 py-2 text-xs text-red-400">
                          <AlertCircle className="h-3.5 w-3.5 shrink-0 mt-0.5" />
                          <span className="break-all">{m.error}</span>
                        </div>
                      )}
                    </div>
                  )}
                </div>
              )
            })
          )}
            </div>
          </div>

          {/* Floating Scroll-to-Bottom Icon Button */}
          <div
            className={cn(
              'pointer-events-none absolute inset-x-0 bottom-3 z-20 flex justify-center transition-all duration-200',
              showScrollToBottom && messages.length > 0
                ? 'translate-y-0 opacity-100'
                : 'translate-y-2 opacity-0',
            )}
          >
            <button
              type="button"
              onClick={handleScrollToBottomClick}
              tabIndex={showScrollToBottom && messages.length > 0 ? 0 : -1}
              aria-hidden={!(showScrollToBottom && messages.length > 0)}
              aria-label={lang === 'zh' ? '滚动到底部' : 'Scroll to bottom'}
              title={lang === 'zh' ? '滚动到底部' : 'Scroll to bottom'}
              className={cn(
                'relative flex h-8 w-8 items-center justify-center rounded-full border shadow-md backdrop-blur-md transition-all duration-150',
                'hover:scale-105 active:scale-95 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring',
                showScrollToBottom && messages.length > 0
                  ? 'pointer-events-auto cursor-pointer'
                  : 'pointer-events-none',
                streaming
                  ? 'border-blue-500/45 bg-background/95 text-blue-500 shadow-blue-500/15 hover:border-blue-400/70 hover:bg-accent dark:text-blue-400'
                  : 'border-border bg-background/95 text-muted-foreground shadow-black/15 hover:border-foreground/30 hover:bg-accent hover:text-foreground',
              )}
            >
              <ArrowDown className="h-4 w-4" />
              {streaming && (
                <span className="absolute -top-0.5 -right-0.5 flex h-2 w-2">
                  <span className="absolute inline-flex h-full w-full animate-ping rounded-full bg-blue-400 opacity-75" />
                  <span className="relative inline-flex h-2 w-2 rounded-full bg-blue-500" />
                </span>
              )}
            </button>
          </div>
        </div>

        {/* Input Composer */}
        <div className="shrink-0 border-t border-border/80 bg-card/40 px-3 pt-3 pb-[max(0.75rem,env(safe-area-inset-bottom))] sm:pb-3">
          <input
            ref={fileInputRef}
            type="file"
            multiple
            accept={ATTACHMENT_ACCEPT}
            className="hidden"
            onChange={(e) => {
              if (e.target.files && e.target.files.length > 0) {
                void addFiles(e.target.files)
              }
              e.target.value = ''
            }}
          />

          <div className="rounded-xl border border-border bg-background/80 p-2 focus-within:border-foreground/30 transition-colors space-y-2">
            {/* Pending Attachments Strip */}
            {pendingAttachments.length > 0 && (
              <div className="flex flex-wrap gap-1.5 px-1 pt-0.5">
                {pendingAttachments.map((att) => (
                  <div
                    key={att.id}
                    className="group relative flex items-center gap-2 rounded-lg border border-border/80 bg-secondary/40 pl-1.5 pr-1 py-1 text-[11px] max-w-[200px]"
                  >
                    {att.kind === 'image' && att.data_url ? (
                      <button
                        type="button"
                        onClick={() => setPreviewImage({ src: att.data_url!, name: att.name })}
                        className="h-7 w-7 shrink-0 overflow-hidden rounded border border-border/60 cursor-pointer"
                      >
                        <img src={att.data_url} alt={att.name} className="h-full w-full object-cover" />
                      </button>
                    ) : (
                      <div className="flex h-7 w-7 shrink-0 items-center justify-center rounded bg-blue-500/10 text-blue-400">
                        <FileText className="h-3.5 w-3.5" />
                      </div>
                    )}
                    <div className="min-w-0 flex-1">
                      <div className="truncate font-medium text-foreground">{att.name}</div>
                      <div className="text-[9px] text-muted-foreground font-mono">
                        {formatFileSize(att.size)}
                        {att.truncated ? (lang === 'zh' ? ' · 已截断' : ' · truncated') : ''}
                      </div>
                    </div>
                    <button
                      type="button"
                      onClick={() => removePendingAttachment(att.id)}
                      title={lang === 'zh' ? '移除附件' : 'Remove attachment'}
                      className="rounded p-0.5 text-muted-foreground hover:bg-accent hover:text-foreground cursor-pointer"
                    >
                      <X className="h-3 w-3" />
                    </button>
                  </div>
                ))}
              </div>
            )}

            <div className="relative flex items-end gap-1.5">
              <Button
                type="button"
                size="icon"
                variant="ghost"
                className="h-8 w-8 shrink-0 rounded-lg text-muted-foreground hover:text-foreground"
                title={
                  lang === 'zh'
                    ? `添加附件（图片/日志/配置/代码，最多 ${MAX_ATTACHMENTS} 个，支持拖拽或粘贴截图）`
                    : `Attach files (images/logs/configs/code, max ${MAX_ATTACHMENTS}; drag & drop or paste supported)`
                }
                disabled={!aiCfg?.configured || streaming || pendingAttachments.length >= MAX_ATTACHMENTS}
                onClick={() => fileInputRef.current?.click()}
              >
                <Paperclip className="h-4 w-4" />
              </Button>
              <Textarea
                ref={inputRef}
                rows={2}
                value={input}
                onChange={(e) => setInput(e.target.value)}
                onPaste={handleComposerPaste}
                onKeyDown={(e) => {
                  if (e.key === 'Enter' && !e.shiftKey) {
                    e.preventDefault()
                    sendMessage()
                  }
                }}
                placeholder={
                  aiCfg?.configured
                    ? lang === 'zh'
                      ? '输入运维指令，支持粘贴截图或拖拽日志/配置文件，Enter 发送...'
                      : 'Ask tinyPass AI... (paste screenshot or drop files, Enter to send)'
                    : lang === 'zh'
                      ? '请先在上方完成大模型 API Key 配置...'
                      : 'Configure AI model above to start...'
                }
                disabled={!aiCfg?.configured}
                className="min-h-[44px] max-h-[140px] resize-none border-0 bg-transparent px-1 py-1 text-xs shadow-none focus-visible:ring-0"
              />
              {streaming ? (
                <Button size="icon" variant="destructive" className="h-8 w-8 shrink-0 rounded-lg" onClick={stopStreaming}>
                  <Square className="h-3.5 w-3.5 fill-current" />
                </Button>
              ) : (
                <Button
                  size="icon"
                  className="h-8 w-8 shrink-0 rounded-lg"
                  onClick={() => sendMessage()}
                  disabled={(!input.trim() && pendingAttachments.length === 0) || !aiCfg?.configured || sending}
                >
                  {sending ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Send className="h-3.5 w-3.5" />}
                </Button>
              )}
            </div>
          </div>
          <div className="mt-1.5 flex items-center justify-between px-1 text-[10px] text-muted-foreground">
            <span>{lang === 'zh' ? '快捷键 ⌘J / Ctrl+J · 支持粘贴截图与拖拽附件' : '⌘J / Ctrl+J · Paste images or drop files'}</span>
            <button
              type="button"
              onClick={() => {
                onClose()
                navigate('/settings?tab=mcp-ai')
              }}
              className="hover:text-foreground transition-colors cursor-pointer"
            >
              {lang === 'zh' ? '外部 MCP 接入指南 →' : 'External MCP Guide →'}
            </button>
          </div>
        </div>
      </div>

      {/* Image Attachment Lightbox */}
      {previewImage && (
        <div
          className="fixed inset-0 z-[60] flex items-center justify-center bg-black/80 p-4 backdrop-blur-sm"
          onClick={() => setPreviewImage(null)}
        >
          <div className="relative max-h-[90vh] max-w-[90vw] space-y-2" onClick={(e) => e.stopPropagation()}>
            <div className="flex items-center justify-between gap-4 text-xs text-zinc-200">
              <span className="truncate font-mono">{previewImage.name}</span>
              <Button size="icon" variant="ghost" className="h-7 w-7 text-zinc-200 hover:bg-white/10" onClick={() => setPreviewImage(null)}>
                <X className="h-4 w-4" />
              </Button>
            </div>
            <img
              src={previewImage.src}
              alt={previewImage.name}
              className="max-h-[82vh] max-w-[88vw] rounded-lg border border-white/15 object-contain shadow-2xl"
            />
          </div>
        </div>
      )}
    </div>
  )
}

function MessageAttachmentItem({
  att,
  lang,
  onPreviewImage,
}: {
  att: AIAttachment
  lang: string
  onPreviewImage: (src: string, name: string) => void
}) {
  const [expanded, setExpanded] = useState(false)

  if (att.kind === 'image' && att.data_url) {
    return (
      <button
        type="button"
        onClick={() => onPreviewImage(att.data_url!, att.name)}
        className="group relative overflow-hidden rounded-xl border border-border/80 bg-card/70 transition-all hover:border-blue-400/60 cursor-pointer"
        title={att.name}
      >
        <img src={att.data_url} alt={att.name} className="max-h-36 max-w-[210px] object-cover" />
        <div className="flex items-center gap-1 bg-black/60 px-2 py-0.5 text-[10px] text-zinc-200">
          <ImageIcon className="h-2.5 w-2.5 shrink-0" />
          <span className="truncate max-w-[140px]">{att.name}</span>
        </div>
      </button>
    )
  }

  return (
    <div className="max-w-full rounded-xl border border-border/80 bg-card/80 text-[11px] overflow-hidden">
      <button
        type="button"
        onClick={() => att.text && setExpanded((v) => !v)}
        className={cn(
          'flex items-center gap-2 px-2.5 py-1.5 text-left transition-colors',
          att.text ? 'hover:bg-accent/50 cursor-pointer' : 'cursor-default',
        )}
      >
        <FileText className="h-3.5 w-3.5 shrink-0 text-blue-400" />
        <span className="font-mono font-medium text-foreground truncate max-w-[180px]">{att.name}</span>
        <span className="text-[10px] text-muted-foreground font-mono shrink-0">{formatFileSize(att.size)}</span>
        {att.truncated && (
          <Badge variant="outline" className="h-4 px-1 text-[9px]">
            {lang === 'zh' ? '已截断' : 'Truncated'}
          </Badge>
        )}
        {att.text && (expanded ? <ChevronDown className="h-3 w-3 text-muted-foreground" /> : <ChevronRight className="h-3 w-3 text-muted-foreground" />)}
      </button>
      {expanded && att.text && (
        <pre className="max-h-48 overflow-auto border-t border-border/60 bg-black/45 p-2.5 font-mono text-[10px] text-zinc-300 whitespace-pre-wrap break-all">
          {att.text.length > 8000 ? `${att.text.slice(0, 8000)}\n...(preview truncated)` : att.text}
        </pre>
      )}
    </div>
  )
}

function ThinkingBlock({ text, streaming, lang }: { text: string; streaming?: boolean; lang: string }) {
  const [expanded, setExpanded] = useState(false)
  return (
    <div className="rounded-lg border border-border/60 bg-secondary/30 text-[11px]">
      <button
        type="button"
        onClick={() => setExpanded((v) => !v)}
        className="flex w-full items-center gap-1.5 px-2.5 py-1.5 text-muted-foreground hover:text-foreground cursor-pointer"
      >
        <Brain className={cn('h-3 w-3 text-purple-400', streaming && 'animate-pulse')} />
        <span>
          {streaming
            ? lang === 'zh'
              ? '正在深度思考...'
              : 'Reasoning...'
            : lang === 'zh'
              ? '深度思考过程'
              : 'Reasoning'}
        </span>
        {expanded ? <ChevronDown className="h-3 w-3 ml-auto" /> : <ChevronRight className="h-3 w-3 ml-auto" />}
      </button>
      {expanded && (
        <div className="border-t border-border/50 px-2.5 py-2 text-muted-foreground whitespace-pre-wrap leading-relaxed max-h-48 overflow-y-auto">
          {text}
        </div>
      )}
    </div>
  )
}

function ToolCallCard({ tool, lang }: { tool: ToolTrace; lang: string }) {
  const [expanded, setExpanded] = useState(false)
  return (
    <div className="rounded-lg border border-border/80 bg-secondary/25 overflow-hidden text-[11px]">
      <button
        type="button"
        onClick={() => setExpanded((v) => !v)}
        className="flex w-full items-center justify-between gap-2 px-2.5 py-1.5 hover:bg-accent/40 transition-colors cursor-pointer"
      >
        <div className="flex items-center gap-2 min-w-0">
          {tool.status === 'running' ? (
            <Loader2 className="h-3 w-3 shrink-0 animate-spin text-blue-400" />
          ) : tool.status === 'success' ? (
            <CheckCircle2 className="h-3 w-3 shrink-0 text-emerald-400" />
          ) : (
            <AlertCircle className="h-3 w-3 shrink-0 text-red-400" />
          )}
          <Wrench className="h-3 w-3 shrink-0 text-muted-foreground" />
          <span className="font-mono font-medium text-foreground truncate">{tool.name}</span>
        </div>
        <div className="flex items-center gap-1.5 shrink-0 text-[10px] text-muted-foreground">
          {tool.durationMs !== undefined && <span className="font-mono tabular-nums">{tool.durationMs}ms</span>}
          {expanded ? <ChevronDown className="h-3 w-3" /> : <ChevronRight className="h-3 w-3" />}
        </div>
      </button>
      {expanded && (
        <div className="border-t border-border/60 bg-black/40 p-2.5 space-y-2 font-mono text-[10px]">
          {tool.arguments && Object.keys(tool.arguments).length > 0 && (
            <div>
              <div className="text-muted-foreground mb-1">{lang === 'zh' ? '参数' : 'Args'}</div>
              <pre className="overflow-x-auto text-zinc-300 whitespace-pre-wrap break-all">
                {JSON.stringify(tool.arguments, null, 2)}
              </pre>
            </div>
          )}
          {tool.result && (
            <div>
              <div className="text-muted-foreground mb-1">{lang === 'zh' ? '返回结果' : 'Result'}</div>
              <pre className="overflow-x-auto max-h-44 text-zinc-300 whitespace-pre-wrap break-all">
                {formatMaybeJSON(tool.result)}
              </pre>
            </div>
          )}
        </div>
      )}
    </div>
  )
}

function formatMaybeJSON(raw: string): string {
  try {
    return JSON.stringify(JSON.parse(raw), null, 2)
  } catch {
    return raw
  }
}
