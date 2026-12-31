import React, { useEffect, useMemo, useState } from 'react'
import { toast } from 'sonner'
import {
  Bot,
  Check,
  Copy,
  Database,
  KeyRound,
  Loader2,
  Plug,
  Save,
  Sparkles,
  Terminal,
  Wrench,
} from 'lucide-react'
import { api, type AIConfig, type MCPInfo, type User } from '@/lib/api'
import { useI18n } from '@/lib/i18n'
import { cn } from '@/lib/utils'
import {
  Badge,
  Button,
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
  Input,
  Label,
  Switch,
  Textarea,
} from '@/components/ui/primitives'
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
  Tabs,
  TabsContent,
  TabsList,
  TabsTrigger,
} from '@/components/ui/overlays'
import { AI_PROVIDER_PRESETS } from '@/components/AIAssistant'

export function MCPAISettingsTab({ user }: { user: User }) {
  const { lang } = useI18n()
  const isAdmin = user.global_role === 'owner' || user.global_role === 'admin'

  const [mcpInfo, setMcpInfo] = useState<MCPInfo | null>(null)
  const [toolSearch, setToolSearch] = useState('')
  const [toolFilter, setToolFilter] = useState<'all' | 'read' | 'write'>('all')
  const [aiCfg, setAiCfg] = useState<AIConfig | null>(null)
  const [generatedToken, setGeneratedToken] = useState('')
  const [creatingToken, setCreatingToken] = useState(false)
  const [copiedKey, setCopiedKey] = useState('')

  // AI form state
  const [provider, setProvider] = useState('deepseek')
  const [baseUrl, setBaseUrl] = useState('https://api.deepseek.com/v1')
  const [apiKey, setApiKey] = useState('')
  const [model, setModel] = useState('deepseek-chat')
  const [systemPrompt, setSystemPrompt] = useState('')
  const [savingAI, setSavingAI] = useState(false)
  const [testingAI, setTestingAI] = useState(false)

  const load = async () => {
    try {
      const [m, a] = await Promise.all([api.getMCPInfo(), api.getAIConfig()])
      setMcpInfo(m)
      setAiCfg(a)
      setProvider(a.provider || 'deepseek')
      setBaseUrl(a.base_url || 'https://api.deepseek.com/v1')
      setModel(a.model || 'deepseek-chat')
      setSystemPrompt(a.system_prompt || '')
    } catch {}
  }

  useEffect(() => {
    load()
  }, [])

  const copyText = (key: string, text: string) => {
    navigator.clipboard.writeText(text)
    setCopiedKey(key)
    toast.success(lang === 'zh' ? '已复制到剪贴板' : 'Copied to clipboard')
    setTimeout(() => setCopiedKey(''), 1800)
  }

  const handleToggleMCP = async (enabled: boolean) => {
    try {
      await api.updateMCPSettings(enabled)
      setMcpInfo((prev) => (prev ? { ...prev, enabled } : prev))
      toast.success(
        enabled
          ? lang === 'zh'
            ? '已开启对外 MCP 服务'
            : 'External MCP server enabled'
          : lang === 'zh'
            ? '已关闭对外 MCP 服务'
            : 'External MCP server disabled',
      )
    } catch (err: any) {
      toast.error(err?.message || 'Failed to update MCP settings')
    }
  }

  const handleGenerateMCPToken = async () => {
    setCreatingToken(true)
    try {
      const res = await api.createToken({ name: `mcp-client-${new Date().toISOString().slice(0, 10)}` })
      setGeneratedToken(res.plaintext)
      toast.info(lang === 'zh' ? '默认只读状态检查；如需发布等权限，请在用户页创建服务级令牌' : 'Read-only inspection token. For deployment or other permissions, create a service-scoped token on the Users page.')
      toast.success(lang === 'zh' ? '已生成专用 MCP API Token（请及时复制保存）' : 'MCP API token created')
    } catch (err: any) {
      toast.error(err?.message || 'Failed to create token')
    } finally {
      setCreatingToken(false)
    }
  }

  const handleSelectProvider = (val: string) => {
    setProvider(val)
    const preset = AI_PROVIDER_PRESETS.find((p) => p.id === val)
    if (preset && preset.id !== 'custom') {
      setBaseUrl(preset.baseUrl)
      if (preset.models.length > 0) setModel(preset.models[0])
    }
  }

  const handleSaveAI = async (e: React.FormEvent) => {
    e.preventDefault()
    setSavingAI(true)
    try {
      const updated = await api.updateAIConfig({
        provider,
        base_url: baseUrl,
        api_key: apiKey,
        model,
        system_prompt: systemPrompt,
      })
      setAiCfg(updated)
      setApiKey('')
      toast.success(lang === 'zh' ? 'AI 助手配置已保存生效' : 'AI Assistant settings saved')
    } catch (err: any) {
      toast.error(err?.message || 'Save failed')
    } finally {
      setSavingAI(false)
    }
  }

  const handleTestAI = async () => {
    setTestingAI(true)
    try {
      const res = await api.testAIConfig({
        provider,
        base_url: baseUrl,
        api_key: apiKey || undefined,
        model,
      })
      if (res.ok) {
        toast.success(res.message || (lang === 'zh' ? '大模型连接正常' : 'Connection succeeded'))
      } else {
        toast.error(res.error || 'Test failed')
      }
    } catch (err: any) {
      toast.error(err?.message || 'Connection test failed')
    } finally {
      setTestingAI(false)
    }
  }

  const tokenDisplay = generatedToken || '<YOUR_TINYPASS_API_TOKEN>'
  const httpUrl = mcpInfo?.streamable_http_url || `${window.location.origin}/mcp`
  const sseUrl = mcpInfo?.sse_url || `${window.location.origin}/mcp/sse`

  const snippets = useMemo(
    () => ({
      streamable: JSON.stringify(
        {
          mcpServers: {
            tinypass: {
              url: httpUrl,
              headers: {
                Authorization: `Bearer ${tokenDisplay}`,
              },
            },
          },
        },
        null,
        2,
      ),
      claudeDesktop: JSON.stringify(
        {
          mcpServers: {
            tinypass: {
              command: 'npx',
              args: ['-y', 'mcp-remote', httpUrl, '--header', `Authorization: Bearer ${tokenDisplay}`],
            },
          },
        },
        null,
        2,
      ),
      sse: JSON.stringify(
        {
          mcpServers: {
            tinypass: {
              type: 'sse',
              url: sseUrl,
              headers: {
                Authorization: `Bearer ${tokenDisplay}`,
              },
            },
          },
        },
        null,
        2,
      ),
      curl: `curl -sS -X POST "${httpUrl}" \\
  -H "Authorization: Bearer ${tokenDisplay}" \\
  -H "Content-Type: application/json" \\
  -d '{"jsonrpc":"2.0","id":1,"method":"tools/list"}'`,
    }),
    [httpUrl, sseUrl, tokenDisplay],
  )

  const activePreset = AI_PROVIDER_PRESETS.find((p) => p.id === provider)
  const filteredTools = useMemo(() => {
    if (!mcpInfo) return []
    const q = toolSearch.trim().toLowerCase()
    return mcpInfo.tools.filter((tool) => {
      if (toolFilter === 'read' && tool.mutating) return false
      if (toolFilter === 'write' && !tool.mutating) return false
      if (!q) return true
      return tool.name.toLowerCase().includes(q) || tool.description.toLowerCase().includes(q)
    })
  }, [mcpInfo, toolSearch, toolFilter])
  const readToolCount = mcpInfo ? mcpInfo.tools.filter((t) => !t.mutating).length : 0
  const writeToolCount = mcpInfo ? mcpInfo.tools.filter((t) => t.mutating).length : 0

  return (
    <div className="space-y-6">
      {/* 1. External MCP Server Card */}
      <Card>
        <CardHeader>
          <div className="flex flex-wrap items-start justify-between gap-3">
            <div className="min-w-0">
              <CardTitle className="flex flex-wrap items-center gap-x-2 gap-y-1">
                <Plug className="h-4 w-4 shrink-0 text-blue-400" />
                {lang === 'zh' ? '对外 MCP 服务器 (Model Context Protocol)' : 'External MCP Server'}
                <Badge variant={mcpInfo?.enabled ? 'success' : 'secondary'} className="shrink-0 whitespace-nowrap text-[10px]">
                  {mcpInfo?.enabled ? (lang === 'zh' ? '运行中' : 'Active') : lang === 'zh' ? '已关闭' : 'Disabled'}
                </Badge>
              </CardTitle>
              <CardDescription className="mt-1">
                {lang === 'zh'
                  ? '兼容 Streamable HTTP (2025-03-26) 与传统 SSE 传输，可直接接入 Cursor、Claude Desktop、Antigravity、Windsurf、Cline 等任意外部 AI 客户端。所有操作自动遵循 RBAC 权限并写入审计日志。'
                  : 'Compliant with Streamable HTTP (2025-03-26) and legacy SSE transports for Cursor, Claude Desktop, Antigravity, Windsurf, and Cline with RBAC & audit logging.'}
              </CardDescription>
            </div>
            {isAdmin && mcpInfo && (
              <div className="flex items-center gap-2.5">
                <span className="text-xs text-muted-foreground">{lang === 'zh' ? '启用对外 MCP' : 'Enable MCP'}</span>
                <Switch checked={mcpInfo.enabled} onCheckedChange={handleToggleMCP} />
              </div>
            )}
          </div>
        </CardHeader>
        <CardContent className="space-y-5">
          {/* Endpoints & Token */}
          <div className="grid grid-cols-1 md:grid-cols-2 gap-3">
            <div className="rounded-lg border border-border bg-secondary/20 p-3 space-y-1.5">
              <div className="flex items-center justify-between">
                <span className="text-[11px] font-medium text-muted-foreground">Streamable HTTP Endpoint (推荐)</span>
                <Button size="sm" variant="ghost" className="h-6 px-2 text-[11px]" onClick={() => copyText('http', httpUrl)}>
                  {copiedKey === 'http' ? <Check className="h-3 w-3 text-emerald-400" /> : <Copy className="h-3 w-3" />}
                  {lang === 'zh' ? '复制' : 'Copy'}
                </Button>
              </div>
              <div className="font-mono text-xs text-foreground break-all">{httpUrl}</div>
            </div>

            <div className="rounded-lg border border-border bg-secondary/20 p-3 space-y-1.5">
              <div className="flex items-center justify-between">
                <span className="text-[11px] font-medium text-muted-foreground">Legacy SSE Endpoint</span>
                <Button size="sm" variant="ghost" className="h-6 px-2 text-[11px]" onClick={() => copyText('sse-url', sseUrl)}>
                  {copiedKey === 'sse-url' ? <Check className="h-3 w-3 text-emerald-400" /> : <Copy className="h-3 w-3" />}
                  {lang === 'zh' ? '复制' : 'Copy'}
                </Button>
              </div>
              <div className="font-mono text-xs text-foreground break-all">{sseUrl}</div>
            </div>
          </div>

          {/* 1-Click MCP Token Generator */}
          <div className="rounded-lg border border-blue-500/25 bg-blue-500/5 p-3.5 flex flex-wrap items-center justify-between gap-3">
            <div className="space-y-1 min-w-0">
              <div className="flex items-center gap-2 text-xs font-medium">
                <KeyRound className="h-3.5 w-3.5 text-blue-400" />
                {lang === 'zh' ? 'MCP 认证凭据 (Personal API Token)' : 'MCP Authentication Token'}
              </div>
              {generatedToken ? (
                <div className="flex items-center gap-2">
                  <code className="rounded bg-black/50 px-2 py-0.5 font-mono text-[11px] text-emerald-300 break-all">
                    {generatedToken}
                  </code>
                  <Button size="sm" variant="ghost" className="h-6 px-2 text-[11px]" onClick={() => copyText('tok', generatedToken)}>
                    {copiedKey === 'tok' ? <Check className="h-3 w-3 text-emerald-400" /> : <Copy className="h-3 w-3" />}
                  </Button>
                </div>
              ) : (
                <p className="text-[11px] text-muted-foreground">
                  {lang === 'zh'
                    ? '点击右侧一键签发专用 Token（已自动填充至下方客户端 JSON 配置中），也可在「用户与权限」页管理所有 Token。'
                    : 'Generate a dedicated Bearer API token (auto-filled into client config snippets below).'}
                </p>
              )}
            </div>
            <Button size="sm" variant="secondary" onClick={handleGenerateMCPToken} disabled={creatingToken}>
              {creatingToken ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <KeyRound className="h-3.5 w-3.5" />}
              {lang === 'zh' ? '一键生成 MCP Token' : 'Generate MCP Token'}
            </Button>
          </div>

          {/* Client Config Snippets */}
          <div className="space-y-2">
            <Label className="text-xs">{lang === 'zh' ? '客户端一键接入配置' : 'Client Integration Config'}</Label>
            <Tabs defaultValue="streamable">
              <TabsList className="h-8">
                <TabsTrigger value="streamable" className="text-xs">Cursor / Antigravity / Windsurf</TabsTrigger>
                <TabsTrigger value="claude" className="text-xs">Claude Desktop</TabsTrigger>
                <TabsTrigger value="sse" className="text-xs">SSE (旧版客户端)</TabsTrigger>
                <TabsTrigger value="curl" className="text-xs">
                  <Terminal className="h-3 w-3" /> cURL
                </TabsTrigger>
              </TabsList>

              {(
                [
                  ['streamable', snippets.streamable],
                  ['claude', snippets.claudeDesktop],
                  ['sse', snippets.sse],
                  ['curl', snippets.curl],
                ] as const
              ).map(([tabKey, code]) => (
                <TabsContent key={tabKey} value={tabKey}>
                  <div className="relative rounded-lg border border-border bg-black/70 p-3.5 font-mono text-[11px] text-zinc-200 overflow-x-auto">
                    <div className="mb-2 flex justify-end sm:absolute sm:right-2.5 sm:top-2.5 sm:mb-0">
                      <Button
                        size="sm"
                        variant="secondary"
                        className="h-8 px-2.5 text-[11px] sm:h-7"
                        onClick={() => copyText(tabKey, code)}
                      >
                        {copiedKey === tabKey ? <Check className="h-3 w-3 text-emerald-400" /> : <Copy className="h-3 w-3" />}
                        {copiedKey === tabKey ? (lang === 'zh' ? '已复制' : 'Copied') : lang === 'zh' ? '复制配置' : 'Copy'}
                      </Button>
                    </div>
                    <pre className="leading-relaxed sm:pr-24">{code}</pre>
                  </div>
                </TabsContent>
              ))}
            </Tabs>
          </div>

          {/* Exposed Tools & Resources Catalog */}
          {mcpInfo && (
            <div className="space-y-3 pt-2 border-t border-border/70">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <div className="flex items-center gap-2 text-xs font-semibold">
                  <Wrench className="h-3.5 w-3.5 text-muted-foreground" />
                  {lang === 'zh' ? `已开放 MCP 工具 (${mcpInfo.tools.length})` : `Exposed MCP Tools (${mcpInfo.tools.length})`}
                </div>
                <div className="flex flex-wrap items-center gap-2">
                  <div className="flex items-center gap-1 rounded-md border border-border/70 bg-secondary/20 p-0.5 text-[10px]">
                    {(
                      [
                        ['all', lang === 'zh' ? `全部 ${mcpInfo.tools.length}` : `All ${mcpInfo.tools.length}`],
                        ['read', lang === 'zh' ? `只读/诊断 ${readToolCount}` : `Read ${readToolCount}`],
                        ['write', lang === 'zh' ? `写操作 ${writeToolCount}` : `Write ${writeToolCount}`],
                      ] as const
                    ).map(([key, label]) => (
                      <button
                        key={key}
                        type="button"
                        onClick={() => setToolFilter(key)}
                        className={cn(
                          'rounded px-2 py-0.5 transition-colors cursor-pointer',
                          toolFilter === key ? 'bg-accent text-foreground font-medium' : 'text-muted-foreground hover:text-foreground',
                        )}
                      >
                        {label}
                      </button>
                    ))}
                  </div>
                  <Input
                    value={toolSearch}
                    onChange={(e) => setToolSearch(e.target.value)}
                    placeholder={lang === 'zh' ? '搜索工具...' : 'Filter tools...'}
                    className="h-7 w-40 text-xs"
                  />
                  <div className="flex items-center gap-1.5 text-[11px] text-muted-foreground">
                    <Database className="h-3 w-3" />
                    {mcpInfo.resources.length} {lang === 'zh' ? '个只读资源 URI' : 'Resources'}
                  </div>
                </div>
              </div>
              <div className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-3 gap-2">
                {filteredTools.map((tool) => (
                  <div
                    key={tool.name}
                    className="rounded-lg border border-border/70 bg-secondary/15 p-2.5 space-y-1 hover:border-border transition-colors"
                  >
                    <div className="flex items-center justify-between gap-2">
                      <span className="font-mono text-[11px] font-semibold text-foreground truncate">{tool.name}</span>
                      <Badge
                        variant={tool.mutating ? 'warning' : 'outline'}
                        className="text-[9px] px-1.5 py-0 h-4 shrink-0"
                      >
                        {tool.mutating ? (lang === 'zh' ? '写操作' : 'Write') : lang === 'zh' ? '只读' : 'Read'}
                      </Badge>
                    </div>
                    <p className="text-[11px] text-muted-foreground line-clamp-2 leading-snug">{tool.description}</p>
                  </div>
                ))}
              </div>
            </div>
          )}
        </CardContent>
      </Card>

      {/* 2. In-page AI Assistant Model Configuration Card */}
      <Card>
        <CardHeader>
          <CardTitle className="flex items-center gap-2">
            <Bot className="h-4 w-4 text-emerald-400" />
            {lang === 'zh' ? '页面内 AI 助手模型配置' : 'In-Page AI Assistant Model Settings'}
            {aiCfg?.configured && (
              <Badge variant="success" className="text-[10px]">
                <Sparkles className="h-2.5 w-2.5" /> {aiCfg.model}
              </Badge>
            )}
          </CardTitle>
          <CardDescription>
            {lang === 'zh'
              ? `按 ⌘J / Ctrl+J 或点击左侧栏「AI 运维助手」即可在任意页面唤起 AI 对话。AI 助手直接复用上方全部 ${mcpInfo ? mcpInfo.tools.length : ''} 项 MCP 运维与故障诊断工具，并自动感知当前所在集群节点、项目与服务上下文。`
              : `Press ⌘J / Ctrl+J anywhere to launch the built-in DevOps AI Copilot backed by all ${mcpInfo ? mcpInfo.tools.length : ''} MCP ops & diagnostic tools and live page context.`}
          </CardDescription>
        </CardHeader>
        <CardContent>
          {!isAdmin ? (
            <div className="rounded-lg border border-border bg-secondary/20 p-3 text-xs text-muted-foreground">
              {lang === 'zh' ? '仅管理员可修改全局大模型 API Key 配置。' : 'Admin permission required to edit LLM credentials.'}
            </div>
          ) : (
            <form onSubmit={handleSaveAI} className="space-y-4 max-w-2xl">
              <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
                <div className="space-y-1.5">
                  <Label>{lang === 'zh' ? '模型服务商' : 'Provider'}</Label>
                  <Select value={provider} onValueChange={handleSelectProvider}>
                    <SelectTrigger>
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

                <div className="space-y-1.5">
                  <Label>{lang === 'zh' ? '模型名称 (Model ID)' : 'Model ID'}</Label>
                  <Input
                    className="font-mono"
                    value={model}
                    onChange={(e) => setModel(e.target.value)}
                    placeholder="deepseek-chat / gpt-4o-mini / claude-sonnet-4-5"
                    required
                  />
                </div>
              </div>

              {activePreset && activePreset.models.length > 0 && (
                <div className="flex flex-wrap items-center gap-1.5">
                  <span className="text-[11px] text-muted-foreground mr-1">{lang === 'zh' ? '常用模型：' : 'Presets:'}</span>
                  {activePreset.models.map((m) => (
                    <button
                      type="button"
                      key={m}
                      onClick={() => setModel(m)}
                      className={cn(
                        'rounded-md border px-2 py-0.5 font-mono text-[11px] transition-colors cursor-pointer',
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

              <div className="space-y-1.5">
                <Label>API Base URL</Label>
                <Input
                  className="font-mono"
                  value={baseUrl}
                  onChange={(e) => setBaseUrl(e.target.value)}
                  placeholder="https://api.deepseek.com/v1"
                  required
                />
              </div>

              <div className="space-y-1.5">
                <Label className="flex items-center gap-2">
                  <span>API Key</span>
                  {aiCfg?.api_key_set && (
                    <Badge variant="success" className="text-[10px]">
                      {lang === 'zh' ? '已 AES-256-GCM 加密保存' : 'Encrypted & Saved'}
                    </Badge>
                  )}
                </Label>
                <Input
                  type="password"
                  className="font-mono"
                  value={apiKey}
                  onChange={(e) => setApiKey(e.target.value)}
                  placeholder={
                    aiCfg?.api_key_set
                      ? lang === 'zh'
                        ? '留空保持原有密钥不变'
                        : 'Leave blank to keep saved key'
                      : activePreset?.keyHint || 'sk-...'
                  }
                />
              </div>

              <div className="space-y-1.5">
                <Label>{lang === 'zh' ? '附加系统提示词（可选）' : 'Additional System Prompt (optional)'}</Label>
                <Textarea
                  rows={3}
                  value={systemPrompt}
                  onChange={(e) => setSystemPrompt(e.target.value)}
                  placeholder={
                    lang === 'zh'
                      ? '例如：所有生产环境变更前先确认副本数与备份状态；部署新服务优先使用新加坡节点。'
                      : 'e.g. Always double-check backups before restarting databases; prefer Singapore nodes for new apps.'
                  }
                />
              </div>

              <div className="flex flex-wrap items-center gap-2.5 pt-1">
                <Button type="submit" disabled={savingAI}>
                  {savingAI ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Save className="h-3.5 w-3.5" />}
                  {lang === 'zh' ? '保存 AI 配置' : 'Save AI Config'}
                </Button>
                <Button type="button" variant="outline" onClick={handleTestAI} disabled={testingAI}>
                  {testingAI ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Sparkles className="h-3.5 w-3.5" />}
                  {lang === 'zh' ? '测试大模型连接' : 'Test Connection'}
                </Button>
              </div>
            </form>
          )}
        </CardContent>
      </Card>
    </div>
  )
}
