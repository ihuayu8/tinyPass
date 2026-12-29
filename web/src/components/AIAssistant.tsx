import React, { useEffect, useMemo, useRef, useState } from 'react'
import { useLocation, useNavigate } from 'react-router-dom'
import { toast } from 'sonner'
import {
  AlertCircle,
  Bot,
  Brain,
  Check,
  CheckCircle2,
  ChevronDown,
  ChevronRight,
  Copy,
  Loader2,
  Maximize2,
  Minimize2,
  Plug,
  Send,
  Settings2,
  Sparkles,
  Square,
  Trash2,
  Wrench,
  X,
} from 'lucide-react'
import { api, streamAIChat, type AIConfig, type AIStreamEvent, type User } from '@/lib/api'
import { useI18n } from '@/lib/i18n'
import { cn } from '@/lib/utils'
import { Badge, Button, Input, Label, Textarea } from '@/components/ui/primitives'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/overlays'

interface ToolTrace {
  id: string
  name: string
  arguments?: Record<string, any>
  result?: string
  status: 'running' | 'success' | 'error'
  durationMs?: number
}

interface UIMessage {
  id: string
  role: 'user' | 'assistant'
  content: string
  thinking?: string
  tools?: ToolTrace[]
  error?: string
  ts: number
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

const STORAGE_KEY = 'tinypass_ai_messages_v1'

function detectPageContext(pathname: string) {
  const svcMatch = pathname.match(/^\/services\/([^/]+)/)
  const projMatch = pathname.match(/^\/projects\/([^/]+)/)
  return {
    path: pathname,
    service_id: svcMatch?.[1] || '',
    project_id: projMatch?.[1] || '',
  }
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

  // Quick settings form state
  const [provider, setProvider] = useState('deepseek')
  const [baseUrl, setBaseUrl] = useState('https://api.deepseek.com/v1')
  const [apiKey, setApiKey] = useState('')
  const [model, setModel] = useState('deepseek-chat')
  const [testing, setTesting] = useState(false)
  const [saving, setSaving] = useState(false)

  // Chat state
  const [messages, setMessages] = useState<UIMessage[]>(() => {
    try {
      const raw = localStorage.getItem(STORAGE_KEY)
      if (raw) return JSON.parse(raw)
    } catch {}
    return []
  })
  const [input, setInput] = useState('')
  const [streaming, setStreaming] = useState(false)
  const abortRef = useRef<AbortController | null>(null)
  const scrollRef = useRef<HTMLDivElement | null>(null)
  const inputRef = useRef<HTMLTextAreaElement | null>(null)

  const pageCtx = useMemo(() => detectPageContext(location.pathname), [location.pathname])

  const loadConfig = async () => {
    try {
      const cfg = await api.getAIConfig()
      setAiCfg(cfg)
      setProvider(cfg.provider || 'deepseek')
      setBaseUrl(cfg.base_url || 'https://api.deepseek.com/v1')
      setModel(cfg.model || 'deepseek-chat')
    } catch {}
  }

  useEffect(() => {
    if (open) {
      loadConfig()
      setTimeout(() => inputRef.current?.focus(), 120)
    }
  }, [open])

  useEffect(() => {
    try {
      localStorage.setItem(STORAGE_KEY, JSON.stringify(messages.slice(-30)))
    } catch {}
  }, [messages])

  useEffect(() => {
    if (scrollRef.current) {
      scrollRef.current.scrollTop = scrollRef.current.scrollHeight
    }
  }, [messages, streaming])

  const contextLabel = useMemo(() => {
    if (pageCtx.service_id) {
      return lang === 'zh' ? `当前服务 · ${pageCtx.service_id.slice(-8)}` : `Service · ${pageCtx.service_id.slice(-8)}`
    }
    if (pageCtx.project_id) {
      return lang === 'zh' ? `当前项目 · ${pageCtx.project_id.slice(-8)}` : `Project · ${pageCtx.project_id.slice(-8)}`
    }
    if (location.pathname.startsWith('/nodes')) return lang === 'zh' ? '服务器节点' : 'Nodes'
    if (location.pathname.startsWith('/monitoring')) return lang === 'zh' ? '监控中心' : 'Monitoring'
    if (location.pathname.startsWith('/alerts')) return lang === 'zh' ? '告警中心' : 'Alerts'
    if (location.pathname.startsWith('/templates')) return lang === 'zh' ? '应用商店' : 'Templates'
    return lang === 'zh' ? '全局控制台' : 'Global Console'
  }, [pageCtx, location.pathname, lang])

  const starterPrompts = useMemo(() => {
    if (pageCtx.service_id) {
      return lang === 'zh'
        ? [
            '诊断当前服务的 Swarm 任务状态与最新日志',
            '分析当前服务最近 1 小时的 CPU、内存与网络监控',
            '查看当前服务的配置、端口映射与挂载卷',
            '帮我把当前服务重新滚动部署一次',
          ]
        : [
            'Diagnose current service Swarm tasks and recent logs',
            'Analyze CPU, memory and network metrics for this service',
            'Summarize current service config, ports, and mounts',
            'Trigger a rolling redeploy for this service',
          ]
    }
    if (pageCtx.project_id) {
      return lang === 'zh'
        ? [
            '列出当前项目下所有服务与运行状态',
            '帮我在当前项目部署一个 Redis 数据库',
            '帮我在当前项目部署一个 nginx:alpine 测试应用',
            '检查当前项目是否有异常或重启过的服务',
          ]
        : [
            'List all services and status in this project',
            'Deploy a managed Redis database in this project',
            'Deploy an nginx:alpine test app in this project',
            'Check for unhealthy or restarting services here',
          ]
    }
    return lang === 'zh'
      ? [
          '巡检所有服务器节点在线状态、负载和告警',
          '汇总当前所有项目和服务运行情况',
          '查看应用商店有哪些可以一键部署的模板',
          '如何将外部 Claude / Cursor 通过 MCP 接入 tinyPass？',
        ]
      : [
          'Audit all servers, resource load, and firing alerts',
          'Summarize all projects and running Swarm services',
          'Browse available one-click app templates',
          'How do I connect Claude or Cursor via MCP?',
        ]
  }, [pageCtx, lang])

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

  const sendMessage = async (textOverride?: string) => {
    const prompt = (textOverride ?? input).trim()
    if (!prompt || streaming) return

    const userMsg: UIMessage = {
      id: `u-${Date.now()}`,
      role: 'user',
      content: prompt,
      ts: Date.now(),
    }
    const asstID = `a-${Date.now() + 1}`
    const asstMsg: UIMessage = {
      id: asstID,
      role: 'assistant',
      content: '',
      thinking: '',
      tools: [],
      ts: Date.now(),
    }

    const historyForAPI = [...messages, userMsg]
      .filter((m) => m.content.trim() !== '')
      .slice(-16)
      .map((m) => ({ role: m.role, content: m.content }))

    setMessages((prev) => [...prev, userMsg, asstMsg])
    if (!textOverride) setInput('')
    setStreaming(true)

    const ctrl = new AbortController()
    abortRef.current = ctrl

    const handleEvent = (evt: AIStreamEvent) => {
      setMessages((prev) =>
        prev.map((m) => {
          if (m.id !== asstID) return m
          switch (evt.type) {
            case 'delta':
              return { ...m, content: m.content + (evt.content || '') }
            case 'thinking':
              return { ...m, thinking: (m.thinking || '') + (evt.content || '') }
            case 'tool_start': {
              const tools = [...(m.tools || [])]
              tools.push({
                id: evt.tool_id || `t-${tools.length}`,
                name: evt.tool_name || 'tool',
                arguments: evt.arguments,
                status: 'running',
              })
              return { ...m, tools }
            }
            case 'tool_result': {
              const tools = (m.tools || []).map((t) =>
                t.id === evt.tool_id
                  ? {
                      ...t,
                      result: evt.result,
                      status: evt.is_error ? ('error' as const) : ('success' as const),
                      durationMs: evt.duration_ms,
                    }
                  : t,
              )
              return { ...m, tools }
            }
            case 'error':
              return { ...m, error: evt.content || 'Unknown AI error' }
            default:
              return m
          }
        }),
      )
    }

    try {
      await streamAIChat(
        {
          messages: historyForAPI,
          context: { ...pageCtx, lang },
        },
        handleEvent,
        ctrl.signal,
      )
    } catch (err: any) {
      if (err?.name !== 'AbortError') {
        handleEvent({ type: 'error', content: err?.message || 'Request failed' })
      }
    } finally {
      setStreaming(false)
      abortRef.current = null
    }
  }

  const stopStreaming = () => {
    abortRef.current?.abort()
    setStreaming(false)
  }

  const clearChat = () => {
    if (streaming) stopStreaming()
    setMessages([])
    localStorage.removeItem(STORAGE_KEY)
  }

  if (!open) return null

  const activePreset = AI_PROVIDER_PRESETS.find((p) => p.id === provider)

  return (
    <div className="fixed inset-0 z-50 flex justify-end">
      {/* Subtle Backdrop */}
      <div className="fixed inset-0 bg-black/50 backdrop-blur-[2px] transition-opacity" onClick={onClose} />

      {/* Slide-over Obsidian Panel */}
      <div
        className={cn(
          'relative z-10 flex h-[100dvh] flex-col border-l border-border bg-background/95 shadow-2xl backdrop-blur-xl transition-all duration-200',
          wide ? 'w-full max-w-[700px]' : 'w-full max-w-[460px]',
        )}
      >
        {/* Header */}
        <div className="flex items-center justify-between gap-2 border-b border-border/80 px-3 pt-[max(0.75rem,env(safe-area-inset-top))] pb-3 sm:px-4">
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
                <span className="inline-block h-1.5 w-1.5 rounded-full bg-emerald-400" />
                <span className="truncate">{contextLabel}</span>
                {aiCfg?.configured && (
                  <span className="font-mono text-[10px] text-muted-foreground/70">· {aiCfg.model}</span>
                )}
              </div>
            </div>
          </div>

          <div className="flex shrink-0 items-center gap-0.5 sm:gap-1">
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
            {messages.length > 0 && (
              <Button
                variant="ghost"
                size="icon"
                className="h-8 w-8 text-muted-foreground hover:text-destructive sm:h-7 sm:w-7"
                title={lang === 'zh' ? '清空对话' : 'Clear chat'}
                onClick={clearChat}
              >
                <Trash2 className="h-3.5 w-3.5" />
              </Button>
            )}
            <Button variant="ghost" size="icon" className="h-8 w-8 sm:h-7 sm:w-7" onClick={onClose}>
              <X className="h-4 w-4" />
            </Button>
          </div>
        </div>

        {/* Inline Model Config View */}
        {(configMode || (aiCfg && !aiCfg.configured)) && (
          <div className="max-h-[55dvh] space-y-3 overflow-y-auto border-b border-border bg-card/70 p-4 sm:max-h-[70vh]">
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
        <div ref={scrollRef} className="flex-1 overflow-y-auto px-4 py-4 space-y-4">
          {messages.length === 0 ? (
            <div className="flex h-full flex-col justify-center py-6 space-y-5">
              <div className="text-center space-y-2">
                <div className="mx-auto flex h-11 w-11 items-center justify-center rounded-2xl bg-gradient-to-br from-blue-500/20 via-indigo-500/15 to-emerald-500/20 border border-blue-500/25 text-blue-400">
                  <Bot className="h-5 w-5" />
                </div>
                <h3 className="text-sm font-semibold">
                  {lang === 'zh' ? 'tinyPass 智能运维助手' : 'tinyPass DevOps Copilot'}
                </h3>
                <p className="text-xs text-muted-foreground max-w-xs mx-auto leading-relaxed">
                  {lang === 'zh'
                    ? '内置 19 项原生 MCP 运维工具，可直接查询节点负载、排查 Swarm 日志、扩缩容、绑定域名或一键部署应用。'
                    : 'Equipped with 19 native MCP tools to inspect nodes, debug Swarm logs, scale replicas, bind domains, and deploy apps.'}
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
            messages.map((m) => (
              <div key={m.id} className={cn('flex flex-col gap-2', m.role === 'user' ? 'items-end' : 'items-start')}>
                {m.role === 'user' ? (
                  <div className="max-w-[85%] rounded-2xl rounded-tr-sm bg-foreground text-background px-3.5 py-2 text-xs leading-relaxed whitespace-pre-wrap">
                    {m.content}
                  </div>
                ) : (
                  <div className="w-full space-y-2">
                    {/* Optional Reasoning / Thinking trace */}
                    {m.thinking && <ThinkingBlock text={m.thinking} lang={lang} />}

                    {/* MCP Tool Executions */}
                    {m.tools && m.tools.length > 0 && (
                      <div className="space-y-1.5">
                        {m.tools.map((tool) => (
                          <ToolCallCard key={tool.id} tool={tool} lang={lang} />
                        ))}
                      </div>
                    )}

                    {/* Assistant Markdown Response */}
                    {m.content ? (
                      <div className="rounded-xl border border-border/70 bg-card/60 px-3.5 py-3 text-xs leading-relaxed text-foreground">
                        <SimpleMarkdown content={m.content} />
                      </div>
                    ) : (
                      !m.error &&
                      streaming &&
                      m.id === messages[messages.length - 1]?.id && (
                        <div className="flex items-center gap-2 text-xs text-muted-foreground px-1">
                          <Loader2 className="h-3.5 w-3.5 animate-spin text-blue-400" />
                          <span>{lang === 'zh' ? '正在思考并调用工具...' : 'Thinking...'}</span>
                        </div>
                      )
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
            ))
          )}
        </div>

        {/* Input Composer */}
        <div className="border-t border-border/80 bg-card/40 px-3 pt-3 pb-[max(0.75rem,env(safe-area-inset-bottom))] sm:pb-3">
          <div className="relative flex items-end gap-2 rounded-xl border border-border bg-background/80 p-2 focus-within:border-foreground/30 transition-colors">
            <Textarea
              ref={inputRef}
              rows={2}
              value={input}
              onChange={(e) => setInput(e.target.value)}
              onKeyDown={(e) => {
                if (e.key === 'Enter' && !e.shiftKey) {
                  e.preventDefault()
                  sendMessage()
                }
              }}
              placeholder={
                aiCfg?.configured
                  ? lang === 'zh'
                    ? '输入运维指令，Enter 发送，Shift+Enter 换行...'
                    : 'Ask tinyPass AI... (Enter to send)'
                  : lang === 'zh'
                    ? '请先在上方完成大模型 API Key 配置...'
                    : 'Configure AI model above to start...'
              }
              disabled={!aiCfg?.configured}
              className="min-h-[44px] max-h-[140px] resize-none border-0 bg-transparent px-1.5 py-1 text-xs shadow-none focus-visible:ring-0"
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
                disabled={!input.trim() || !aiCfg?.configured}
              >
                <Send className="h-3.5 w-3.5" />
              </Button>
            )}
          </div>
          <div className="mt-1.5 flex items-center justify-between px-1 text-[10px] text-muted-foreground">
            <span>{lang === 'zh' ? '快捷键 ⌘J / Ctrl+J 随时唤起' : 'Press ⌘J / Ctrl+J anywhere'}</span>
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
    </div>
  )
}

function ThinkingBlock({ text, lang }: { text: string; lang: string }) {
  const [expanded, setExpanded] = useState(false)
  return (
    <div className="rounded-lg border border-border/60 bg-secondary/30 text-[11px]">
      <button
        type="button"
        onClick={() => setExpanded((v) => !v)}
        className="flex w-full items-center gap-1.5 px-2.5 py-1.5 text-muted-foreground hover:text-foreground cursor-pointer"
      >
        <Brain className="h-3 w-3 text-purple-400" />
        <span>{lang === 'zh' ? '深度思考过程' : 'Reasoning'}</span>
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

/** Lightweight zero-dependency Markdown renderer (code blocks, inline code, bold, headings, lists) */
function SimpleMarkdown({ content }: { content: string }) {
  const [copiedIdx, setCopiedIdx] = useState<number | null>(null)
  const segments = useMemo(() => {
    const out: { type: 'text' | 'code'; lang?: string; body: string }[] = []
    const regex = /```(\w*)\n?([\s\S]*?)```/g
    let last = 0
    let m: RegExpExecArray | null
    while ((m = regex.exec(content)) !== null) {
      if (m.index > last) out.push({ type: 'text', body: content.slice(last, m.index) })
      out.push({ type: 'code', lang: m[1] || '', body: m[2].replace(/\n$/, '') })
      last = regex.lastIndex
    }
    if (last < content.length) out.push({ type: 'text', body: content.slice(last) })
    return out
  }, [content])

  const copyCode = (idx: number, code: string) => {
    navigator.clipboard.writeText(code)
    setCopiedIdx(idx)
    setTimeout(() => setCopiedIdx(null), 1500)
  }

  return (
    <div className="space-y-2 break-words">
      {segments.map((seg, idx) =>
        seg.type === 'code' ? (
          <div key={idx} className="relative rounded-lg border border-border bg-black/70 overflow-hidden my-1.5">
            <div className="flex items-center justify-between border-b border-border/60 px-2.5 py-1 text-[10px] text-muted-foreground font-mono">
              <span>{seg.lang || 'code'}</span>
              <button
                type="button"
                onClick={() => copyCode(idx, seg.body)}
                className="flex items-center gap-1 hover:text-foreground cursor-pointer"
              >
                {copiedIdx === idx ? <Check className="h-3 w-3 text-emerald-400" /> : <Copy className="h-3 w-3" />}
                {copiedIdx === idx ? 'Copied' : 'Copy'}
              </button>
            </div>
            <pre className="p-2.5 overflow-x-auto font-mono text-[11px] leading-relaxed text-zinc-200">{seg.body}</pre>
          </div>
        ) : (
          <div key={idx} className="space-y-1.5">
            {seg.body.split('\n').map((line, lIdx) => {
              if (line.trim() === '') return <div key={lIdx} className="h-1" />
              if (line.startsWith('### ')) {
                return (
                  <div key={lIdx} className="font-semibold text-foreground text-xs pt-1">
                    {renderInline(line.slice(4))}
                  </div>
                )
              }
              if (line.startsWith('## ')) {
                return (
                  <div key={lIdx} className="font-semibold text-foreground text-[13px] pt-1">
                    {renderInline(line.slice(3))}
                  </div>
                )
              }
              if (/^[-*]\s+/.test(line)) {
                return (
                  <div key={lIdx} className="flex gap-1.5 pl-1">
                    <span className="text-muted-foreground select-none">•</span>
                    <span className="flex-1">{renderInline(line.replace(/^[-*]\s+/, ''))}</span>
                  </div>
                )
              }
              if (/^\d+\.\s+/.test(line)) {
                const match = line.match(/^(\d+\.)\s+(.*)$/)
                if (match) {
                  return (
                    <div key={lIdx} className="flex gap-1.5 pl-1">
                      <span className="font-mono text-muted-foreground select-none">{match[1]}</span>
                      <span className="flex-1">{renderInline(match[2])}</span>
                    </div>
                  )
                }
              }
              return <p key={lIdx}>{renderInline(line)}</p>
            })}
          </div>
        ),
      )}
    </div>
  )
}

function renderInline(text: string): React.ReactNode[] {
  const parts = text.split(/(`[^`]+`|\*\*[^*]+\*\*)/g)
  return parts.map((part, i) => {
    if (part.startsWith('`') && part.endsWith('`') && part.length > 2) {
      return (
        <code key={i} className="rounded bg-secondary/80 px-1 py-0.5 font-mono text-[11px] text-blue-300">
          {part.slice(1, -1)}
        </code>
      )
    }
    if (part.startsWith('**') && part.endsWith('**') && part.length > 4) {
      return (
        <strong key={i} className="font-semibold text-foreground">
          {part.slice(2, -2)}
        </strong>
      )
    }
    return <React.Fragment key={i}>{part}</React.Fragment>
  })
}
