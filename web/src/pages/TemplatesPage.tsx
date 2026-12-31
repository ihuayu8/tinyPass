import React, { useEffect, useMemo, useState } from 'react'
import { useNavigate } from 'react-router-dom'
import { toast } from 'sonner'
import { Globe, Layers, Rocket, Search, Sparkles } from 'lucide-react'
import { api, ApiError, type AppTemplate, type DomainDNSCheck, type NodeItem, type Project, type Environment } from '@/lib/api'
import { useI18n } from '@/lib/i18n'
import { Badge, Button, Card, CardContent, CardDescription, CardHeader, CardTitle, Input, Label, Switch } from '@/components/ui/primitives'
import { NodeSelect } from '@/components/NodeSelect'
import { DomainDNSHelp } from '@/components/DomainDNSHelp'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/overlays'

const categoryLabels: Record<string, { zh: string; en: string }> = {
  all: { zh: '全部模板', en: 'All' },
  monitoring: { zh: '监控与统计', en: 'Monitoring' },
  dev: { zh: '开发与搜索', en: 'Dev & Search' },
  storage: { zh: '对象存储', en: 'Storage' },
  automation: { zh: '工作流 / AI', en: 'Automation' },
  cms: { zh: '博客与笔记', en: 'CMS & Notes' },
  'database-ui': { zh: '数据库工具', en: 'DB Tools' },
}

export function TemplatesPage() {
  const { lang, t } = useI18n()
  const navigate = useNavigate()
  const [templates, setTemplates] = useState<AppTemplate[]>([])
  const [projects, setProjects] = useState<Project[]>([])
  const [nodes, setNodes] = useState<NodeItem[]>([])
  const [search, setSearch] = useState('')
  const [category, setCategory] = useState('all')
  const [feedUrl, setFeedUrl] = useState('')
  const [loadingFeed, setLoadingFeed] = useState(false)

  // Deploy modal
  const [activeTpl, setActiveTpl] = useState<AppTemplate | null>(null)
  const [projectId, setProjectId] = useState('')
  const [environments, setEnvironments] = useState<Environment[]>([])
  const [environmentId, setEnvironmentId] = useState('')
  const [templateSource, setTemplateSource] = useState('builtin')
  const [nodeId, setNodeId] = useState('')
  const [serviceName, setServiceName] = useState('')
  const [domainHost, setDomainHost] = useState('')
  const [httpsEnable, setHttpsEnable] = useState(true)
  const [envValues, setEnvValues] = useState<Record<string, string>>({})
  const [deploying, setDeploying] = useState(false)
  const [dnsHelp, setDNSHelp] = useState<DomainDNSCheck | null>(null)
  const publicIP = nodes.find((n) => n.id === nodeId)?.public_ip

  useEffect(() => {
    Promise.all([api.listTemplates(), api.listProjects(), api.listNodes()])
      .then(([t, p, n]) => {
        setTemplates(t)
        setProjects(p)
        setNodes(n)
        if (p.length > 0) setProjectId(p[0].id)
      })
      .catch(() => {})
  }, [])

  useEffect(() => {
    let current = true
    setEnvironments([])
    setEnvironmentId('')
    if (projectId) api.listEnvironments(projectId).then((list) => {
      if (!current) return
      setEnvironments(list)
    }).catch(() => {
      if (current) toast.error(lang === 'zh' ? '加载环境失败' : 'Could not load environments')
    })
    return () => { current = false }
  }, [projectId, lang])

  const openWizard = (tpl: AppTemplate) => {
    setActiveTpl(tpl)
    setEnvironmentId('')
    setNodeId('')
    setServiceName(tpl.id)
    setDomainHost('')
    const defaults: Record<string, string> = {}
    for (const f of tpl.env_fields ?? []) {
      defaults[f.key] = f.default || ''
    }
    setEnvValues(defaults)
    api.listNodes().then((list) => {
      setNodes(list)
      setNodeId((prev) => (prev && list.some((n) => n.id === prev) ? prev : ''))
    }).catch(() => {})
  }

  const handleLoadRemoteFeed = async (e: React.FormEvent) => {
    e.preventDefault()
    if (!feedUrl.trim()) return
    setLoadingFeed(true)
    try {
      const list = await api.listTemplates(feedUrl.trim())
      setTemplates(list)
      setTemplateSource(feedUrl.trim())
      toast.success(lang === 'zh' ? `已加载外部模板源，共 ${list.length} 个模板` : `Loaded ${list.length} templates`)
    } catch (err: any) {
      toast.error(err?.message || 'Failed to load remote feed')
    } finally {
      setLoadingFeed(false)
    }
  }

  const handleDeploy = async (skipDNSCheck = false) => {
    if (!activeTpl || deploying) return
    if (!projectId) {
      toast.error(lang === 'zh' ? '请先在「项目与服务」中创建一个项目' : 'Please create a project first')
      return
    }
    if (!environmentId || !environments.some(e => e.id === environmentId && e.project_id === projectId) || !nodeId) {
      toast.error(lang === 'zh' ? '请明确选择环境和节点' : 'Select an environment and a node')
      return
    }
    const target = [projects.find(p => p.id === projectId)?.name, environments.find(e => e.id === environmentId)?.name, nodes.find(n => n.id === nodeId)?.name].join(' / ')
    if (!window.confirm((lang === 'zh' ? '确认部署：' : 'Confirm deployment: ') + activeTpl.name + '\n' + target + (skipDNSCheck ? '\n' + (lang === 'zh' ? '跳过 DNS 检查' : 'Skip DNS verification') : ''))) return
    setDeploying(true)
    try {
      const res = await api.deployTemplate({
        confirm_change: true,
        template_id: activeTpl.id,
        project_id: projectId,
        environment_id: environmentId,
        template_source: templateSource,
        node_id: nodeId,
        service_name: serviceName,
        domain_host: domainHost.trim(),
        skip_dns_check: skipDNSCheck,
        https_enabled: httpsEnable,
        env_values: envValues,
        custom_template: activeTpl,
      })
      setDNSHelp(null)
      toast.success(lang === 'zh' ? `已一键部署「${activeTpl.name}」` : `Deploying ${activeTpl.name}...`)
      setActiveTpl(null)
      navigate(`/services/${res.service.id}`)
    } catch (err: any) {
      if (err instanceof ApiError && err.dnsCheck) {
        setDNSHelp(err.dnsCheck)
        return
      }
      setDNSHelp(null)
      toast.error(err?.message || 'Deploy failed')
    } finally {
      setDeploying(false)
    }
  }

  const filtered = useMemo(() => {
    return templates.filter((item) => {
      if (category !== 'all' && item.category !== category) return false
      if (!search.trim()) return true
      const q = search.toLowerCase()
      return (
        item.name.toLowerCase().includes(q) ||
        item.description.toLowerCase().includes(q) ||
        item.description_zh.toLowerCase().includes(q) ||
        item.tag.toLowerCase().includes(q)
      )
    })
  }, [templates, category, search])

  return (
    <div className="space-y-6">
      <div className="flex flex-wrap items-center justify-between gap-4">
        <div>
          <div className="flex items-center gap-2">
            <h1 className="text-xl font-semibold tracking-tight">
              {lang === 'zh' ? '一键模板商店' : 'One-Click Template Store'}
            </h1>
            <Badge variant="info" className="font-mono text-[10px]">
              <Sparkles className="h-3 w-3" /> {templates.length} {lang === 'zh' ? '精选应用' : 'blueprints'}
            </Badge>
          </div>
          <p className="text-xs text-muted-foreground mt-1">
            {lang === 'zh'
              ? '内置零臃肿精选开源应用蓝图，支持外部社区 JSON 模板源导入，一键部署并自动配置域名与 HTTPS。'
              : 'Zero-bloat self-hosted application blueprints with optional external JSON feed import.'}
          </p>
        </div>

        <form onSubmit={handleLoadRemoteFeed} className="flex w-full items-center gap-2 sm:w-auto">
          <Input
            className="h-9 min-w-0 flex-1 font-mono text-xs sm:h-8 sm:w-64 sm:flex-none"
            placeholder={lang === 'zh' ? '导入远程 JSON 模板源 URL（可选）' : 'Import remote JSON feed URL...'}
            value={feedUrl}
            onChange={(e) => setFeedUrl(e.target.value)}
          />
          <Button type="submit" size="sm" variant="outline" disabled={loadingFeed || !feedUrl.trim()}>
            {lang === 'zh' ? '加载源' : 'Load'}
          </Button>
        </form>
      </div>

      {/* Filter bar */}
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div className="flex flex-wrap items-center gap-1.5">
          {Object.entries(categoryLabels).map(([key, labels]) => (
            <button
              key={key}
              onClick={() => setCategory(key)}
              className={`rounded-lg px-3 py-1.5 text-xs font-medium transition-colors cursor-pointer ${
                category === key
                  ? 'bg-foreground text-background'
                  : 'bg-secondary/60 text-muted-foreground hover:text-foreground'
              }`}
            >
              {lang === 'zh' ? labels.zh : labels.en}
            </button>
          ))}
        </div>
        <div className="relative w-full sm:w-60">
          <Search className="pointer-events-none absolute left-2.5 top-2.5 h-3.5 w-3.5 text-muted-foreground" />
          <Input
            className="h-8 pl-8 text-xs"
            placeholder={lang === 'zh' ? '搜索应用模板...' : 'Search templates...'}
            value={search}
            onChange={(e) => setSearch(e.target.value)}
          />
        </div>
      </div>

      {/* Templates Grid */}
      <div className="grid grid-cols-1 gap-4 md:grid-cols-2 xl:grid-cols-3">
        {filtered.map((tpl) => (
          <Card key={tpl.id} className="flex flex-col justify-between transition-all hover:border-foreground/25">
            <CardHeader className="pb-3">
              <div className="flex items-start justify-between gap-2">
                <div className="flex items-center gap-2.5">
                  <div className="flex h-9 w-9 shrink-0 items-center justify-center rounded-lg bg-secondary border border-border font-mono text-xs font-bold text-sky-400">
                    {tpl.name.slice(0, 2).toUpperCase()}
                  </div>
                  <div>
                    <CardTitle>{tpl.name}</CardTitle>
                    <div className="flex items-center gap-1.5 mt-1">
                      <Badge variant="outline" className="text-[10px]">{tpl.tag}</Badge>
                      <Badge variant="secondary" className="font-mono text-[10px]">
                        {tpl.service_type === 'compose' ? 'Compose' : `:${tpl.default_port}`}
                      </Badge>
                    </div>
                  </div>
                </div>
              </div>
            </CardHeader>
            <CardContent className="space-y-4">
              <p className="text-xs text-muted-foreground leading-relaxed min-h-[2.5rem]">
                {lang === 'zh' ? tpl.description_zh : tpl.description}
              </p>
              <div className="flex items-center justify-between pt-3 border-t border-border/60">
                <span className="text-[10px] font-mono text-muted-foreground truncate max-w-[160px]">
                  {tpl.image || 'docker-compose stack'}
                </span>
                <Button size="sm" onClick={() => openWizard(tpl)}>
                  <Rocket className="h-3.5 w-3.5" /> {lang === 'zh' ? '一键部署' : 'Deploy'}
                </Button>
              </div>
            </CardContent>
          </Card>
        ))}
      </div>

      {/* Deploy Wizard Dialog */}
      <Dialog open={!!activeTpl} onOpenChange={(o) => !o && !deploying && !dnsHelp && setActiveTpl(null)}>
        <DialogContent className="max-w-lg">
          {activeTpl && (
            <>
              <DialogHeader>
                <DialogTitle className="flex items-center gap-2">
                  <Layers className="h-4 w-4 text-sky-400" />
                  {lang === 'zh' ? `一键部署 ${activeTpl.name}` : `Deploy ${activeTpl.name}`}
                </DialogTitle>
                <DialogDescription>
                  {lang === 'zh' ? activeTpl.description_zh : activeTpl.description}
                </DialogDescription>
              </DialogHeader>
              <form onSubmit={(e) => { e.preventDefault(); void handleDeploy() }}>
                <fieldset className="space-y-3.5" disabled={deploying}>
                  <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                    <div className="space-y-1.5">
                      <Label>{lang === 'zh' ? '所属项目' : 'Project'}</Label>
                      <Select value={projectId} onValueChange={(id) => { setEnvironmentId(''); setEnvironments([]); setProjectId(id) }}>
                        <SelectTrigger><SelectValue placeholder="Select project" /></SelectTrigger>
                        <SelectContent>
                          {projects.map((p) => (
                            <SelectItem key={p.id} value={p.id}>{p.name}</SelectItem>
                          ))}
                        </SelectContent>
                      </Select>
                    </div>
                    <div className="space-y-1.5">
                      <Label>{lang === 'zh' ? '部署服务器' : 'Target Node'}</Label>
                      <NodeSelect
                        nodes={nodes}
                        value={nodeId}
                        onValueChange={setNodeId}
                        placeholder={lang === 'zh' ? '选择部署节点' : 'Select server'}
                      />
                    </div>
                  </div>

                  <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                    <div className="space-y-1.5">
                      <Label>{lang === 'zh' ? '服务名称' : 'Service Name'}</Label>
                      <Input className="font-mono" value={serviceName} onChange={(e) => setServiceName(e.target.value)} required />
                    </div>
                    <div className="space-y-1.5">
                      <Label className="flex items-center gap-1">
                        <Globe className="h-3 w-3" /> {lang === 'zh' ? '绑定域名（可选）' : 'Domain (optional)'}
                      </Label>
                      <Input className="font-mono" placeholder={`${activeTpl.id}.example.com`} value={domainHost} onChange={(e) => setDomainHost(e.target.value)} />
                      {domainHost && (
                        <p className="break-all font-mono text-xs text-muted-foreground">
                          {publicIP ? `${t('nodes.publicIP')} · ${publicIP}` : t('nodes.noPublicIP')}
                        </p>
                      )}
                    </div>
                  </div>

                  <div className="space-y-1.5">
                    <Label>{lang === 'zh' ? '部署环境' : 'Environment'}</Label>
                    <Select value={environmentId} onValueChange={setEnvironmentId}>
                      <SelectTrigger><SelectValue placeholder={lang === 'zh' ? '请选择环境' : 'Choose environment'} /></SelectTrigger>
                      <SelectContent>{environments.map((env) => <SelectItem key={env.id} value={env.id}>{env.name}</SelectItem>)}</SelectContent>
                    </Select>
                  </div>
                  <div className="rounded-lg border border-border p-3 text-xs space-y-1">
                    <p className="font-medium">{lang === 'zh' ? '部署预览' : 'Deployment preview'}</p>
                    <p>{projects.find(p => p.id === projectId)?.name || '—'} / {environments.find(e => e.id === environmentId)?.name || '—'} / {nodes.find(n => n.id === nodeId)?.name || '—'}</p>
                    <p>{lang === 'zh' ? '镜像 / 端口' : 'Image / target port'}: {activeTpl.image || 'Compose'} / {activeTpl.default_port}</p>
                    <p>{lang === 'zh' ? '卷声明' : 'Volume declarations'}: {(activeTpl.volumes || []).join(', ') || '—'}</p>
                    {activeTpl.service_type === 'compose' && <pre className="max-h-32 overflow-auto whitespace-pre-wrap">{activeTpl.compose_yaml}</pre>}
                    <p>{lang === 'zh' ? '模板来源' : 'Template source'}: {templateSource === 'builtin' ? 'Built-in' : 'External JSON'}</p>
                  </div>
                  {domainHost && (
                    <div className="flex items-center justify-between">
                      <Label>{lang === 'zh' ? '自动签发 Let\'s Encrypt HTTPS 证书' : 'Enable Automatic HTTPS'}</Label>
                      <Switch checked={httpsEnable} onCheckedChange={setHttpsEnable} />
                    </div>
                  )}

                  {activeTpl.env_fields && activeTpl.env_fields.length > 0 && (
                    <div className="space-y-2.5 rounded-lg border border-border/70 bg-secondary/30 p-3">
                      <div className="text-[11px] font-medium text-muted-foreground">
                        {lang === 'zh' ? '应用环境变量配置' : 'Application Parameters'}
                      </div>
                      {activeTpl.env_fields.map((f) => (
                        <div key={f.key} className="space-y-1">
                          <Label className="font-mono text-[11px]">
                            {lang === 'zh' ? f.label_zh : f.label} <span className="text-muted-foreground">({f.key})</span>
                          </Label>
                          <Input
                            type={f.secret ? 'password' : 'text'}
                            className="h-8 font-mono text-xs"
                            value={envValues[f.key] ?? ''}
                            onChange={(e) => setEnvValues((prev) => ({ ...prev, [f.key]: e.target.value }))}
                          />
                        </div>
                      ))}
                    </div>
                  )}

                  <DialogFooter>
                    <Button type="submit" disabled={deploying || !environmentId || !nodeId}>
                      <Rocket className="h-3.5 w-3.5" />
                      {deploying ? (lang === 'zh' ? '正在创建并部署...' : 'Deploying...') : lang === 'zh' ? '确认并立即部署' : 'Deploy Now'}
                    </Button>
                  </DialogFooter>
                </fieldset>
              </form>
            </>
          )}
        </DialogContent>
      </Dialog>
      <DomainDNSHelp
        check={dnsHelp}
        busy={deploying}
        deploy
        onClose={() => setDNSHelp(null)}
        onRetry={() => handleDeploy()}
        onSkip={() => handleDeploy(true)}
      />
    </div>
  )
}
