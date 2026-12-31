import React, { useEffect, useMemo, useState } from 'react'
import { Link, useNavigate } from 'react-router-dom'
import { toast } from 'sonner'
import {
  Activity,
  ArrowRight,
  Box,
  Boxes,
  Database,
  ExternalLink,
  FolderKanban,
  Globe,
  LayoutGrid,
  Layers,
  List,
  Loader2,
  Lock,
  Pencil,
  Plus,
  RefreshCw,
  Rocket,
  Search,
  Server,
  ShieldAlert,
  Sparkles,
  Trash2,
  Users,
} from 'lucide-react'
import { api, type Project, type ProjectServicePreview } from '@/lib/api'
import { cn, formatRelativeTime } from '@/lib/utils'
import { useI18n } from '@/lib/i18n'
import { Badge, Button, Card, CardContent, CardHeader, CardTitle, Input, Label, StatusDot, Textarea } from '@/components/ui/primitives'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
  DialogTrigger,
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@/components/ui/overlays'

type ProjectFilter = 'all' | 'active' | 'attention' | 'idle'
type ProjectSort = 'updated' | 'deployed' | 'services' | 'name'
type ViewMode = 'grid' | 'list'

function previewSlug(raw: string): string {
  const s = raw
    .trim()
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, '-')
    .replace(/^-+|-+$/g, '')
  return s || 'project'
}

function ServiceTypeIcon({ svc }: { svc: ProjectServicePreview }) {
  if (svc.type === 'database') return <Database className="h-3 w-3 shrink-0 text-amber-400" />
  if (svc.type === 'compose') return <Layers className="h-3 w-3 shrink-0 text-violet-400" />
  return <Box className="h-3 w-3 shrink-0 text-sky-400" />
}

function projectHealthTone(p: Project): 'error' | 'running' | 'deploying' | 'idle' {
  if ((p.error_count ?? 0) > 0) return 'error'
  if ((p.deploying_count ?? 0) > 0) return 'deploying'
  if (p.running_count > 0) return 'running'
  return 'idle'
}

export function ProjectsPage() {
  const { lang, t, statusLabel } = useI18n()
  const zh = lang === 'zh'
  const navigate = useNavigate()

  const [projects, setProjects] = useState<Project[]>([])
  const [loaded, setLoaded] = useState(false)
  const [refreshing, setRefreshing] = useState(false)

  // Toolbar state
  const [search, setSearch] = useState('')
  const [statusFilter, setStatusFilter] = useState<ProjectFilter>('all')
  const [sortBy, setSortBy] = useState<ProjectSort>('updated')
  const [viewMode, setViewMode] = useState<ViewMode>('grid')

  // Create dialog
  const [createOpen, setCreateOpen] = useState(false)
  const [name, setName] = useState('')
  const [description, setDescription] = useState('')
  const [enterAfterCreate, setEnterAfterCreate] = useState(true)
  const [creating, setCreating] = useState(false)

  // Edit dialog
  const [editTarget, setEditTarget] = useState<Project | null>(null)
  const [editName, setEditName] = useState('')
  const [editDescription, setEditDescription] = useState('')
  const [savingEdit, setSavingEdit] = useState(false)

  // Delete dialog
  const [deleteTarget, setDeleteTarget] = useState<Project | null>(null)
  const [deleting, setDeleting] = useState(false)

  const load = async (showSpinner = false) => {
    if (showSpinner) setRefreshing(true)
    try {
      const list = await api.listProjects()
      setProjects(list ?? [])
    } catch (err: any) {
      toast.error(err?.message || 'Failed to load projects')
    } finally {
      setLoaded(true)
      if (showSpinner) setRefreshing(false)
    }
  }

  useEffect(() => {
    void load()
    const timer = window.setInterval(() => void load(false), 15000)
    return () => window.clearInterval(timer)
  }, [])

  const stats = useMemo(() => {
    let activeProjects = 0
    let attentionProjects = 0
    let totalServices = 0
    let runningServices = 0
    let errorServices = 0
    let appCount = 0
    let dbCount = 0
    let composeCount = 0
    let totalDomains = 0
    const nodeSet = new Set<string>()

    for (const p of projects) {
      if (p.running_count > 0) activeProjects++
      if ((p.error_count ?? 0) > 0) attentionProjects++
      totalServices += p.service_count ?? 0
      runningServices += p.running_count ?? 0
      errorServices += p.error_count ?? 0
      appCount += p.app_count ?? 0
      dbCount += p.database_count ?? 0
      composeCount += p.compose_count ?? 0
      totalDomains += p.domain_count ?? 0
      for (const n of p.nodes ?? []) {
        if (n) nodeSet.add(n)
      }
    }

    return {
      totalProjects: projects.length,
      activeProjects,
      attentionProjects,
      totalServices,
      runningServices,
      errorServices,
      appCount,
      dbCount,
      composeCount,
      totalDomains,
      nodeCount: nodeSet.size,
    }
  }, [projects])

  const filteredProjects = useMemo(() => {
    const q = search.trim().toLowerCase()
    const list = projects.filter((p) => {
      if (statusFilter === 'active' && p.running_count <= 0) return false
      if (statusFilter === 'attention' && (p.error_count ?? 0) <= 0) return false
      if (statusFilter === 'idle' && (p.running_count > 0 || (p.error_count ?? 0) > 0)) return false
      if (!q) return true
      return (
        p.name.toLowerCase().includes(q) ||
        (p.slug || '').toLowerCase().includes(q) ||
        (p.description || '').toLowerCase().includes(q) ||
        (p.services_preview ?? []).some((s) => s.name.toLowerCase().includes(q)) ||
        (p.primary_domains ?? []).some((d) => d.host.toLowerCase().includes(q)) ||
        (p.nodes ?? []).some((n) => n.toLowerCase().includes(q))
      )
    })

    return [...list].sort((a, b) => {
      switch (sortBy) {
        case 'deployed':
          return (b.latest_deployment?.started_at ?? 0) - (a.latest_deployment?.started_at ?? 0)
        case 'services':
          return (b.service_count ?? 0) - (a.service_count ?? 0) || b.updated_at - a.updated_at
        case 'name':
          return a.name.localeCompare(b.name)
        default:
          return (b.updated_at ?? 0) - (a.updated_at ?? 0)
      }
    })
  }, [projects, search, statusFilter, sortBy])

  const handleCreate = async (e: React.FormEvent) => {
    e.preventDefault()
    setCreating(true)
    try {
      const res = await api.createProject({ name: name.trim(), description: description.trim() })
      toast.success(zh ? `项目「${name.trim()}」创建成功` : `Project "${name.trim()}" created`)
      const createdId = res?.project?.id
      setName('')
      setDescription('')
      setCreateOpen(false)
      if (enterAfterCreate && createdId) {
        navigate(`/projects/${createdId}`)
      } else {
        await load()
      }
    } catch (err: any) {
      toast.error(err?.message || 'Failed')
    } finally {
      setCreating(false)
    }
  }

  const openEdit = (e: React.MouseEvent, p: Project) => {
    e.preventDefault()
    e.stopPropagation()
    setEditTarget(p)
    setEditName(p.name)
    setEditDescription(p.description || '')
  }

  const handleSaveEdit = async (e: React.FormEvent) => {
    e.preventDefault()
    if (!editTarget || !editName.trim()) return
    setSavingEdit(true)
    try {
      await api.updateProject(editTarget.id, { name: editName.trim(), description: editDescription.trim() })
      toast.success(zh ? '项目信息已更新' : 'Project updated')
      setEditTarget(null)
      await load()
    } catch (err: any) {
      toast.error(err?.message || 'Update failed')
    } finally {
      setSavingEdit(false)
    }
  }

  const openDelete = (e: React.MouseEvent, p: Project) => {
    e.preventDefault()
    e.stopPropagation()
    setDeleteTarget(p)
  }

  const handleConfirmDelete = async () => {
    if (!deleteTarget) return
    setDeleting(true)
    try {
      await api.deleteProject(deleteTarget.id)
      toast.success(zh ? `项目「${deleteTarget.name}」已删除` : `Project "${deleteTarget.name}" deleted`)
      setDeleteTarget(null)
      await load()
    } catch (err: any) {
      toast.error(err?.message || 'Delete failed')
    } finally {
      setDeleting(false)
    }
  }

  return (
    <div className="space-y-6">
      {/* Header */}
      <div className="flex flex-wrap items-center justify-between gap-4">
        <div>
          <h1 className="text-xl font-semibold tracking-tight">{t('projects.title')}</h1>
          <p className="mt-1 text-xs text-muted-foreground">{t('projects.subtitle')}</p>
        </div>

        <div className="flex flex-wrap items-center gap-2">
          <Button size="sm" variant="outline" asChild>
            <Link to="/templates">
              <Sparkles className="h-3.5 w-3.5 text-amber-400" />
              {zh ? '从模板部署' : 'Templates'}
            </Link>
          </Button>
          <Button size="sm" variant="outline" disabled={refreshing} onClick={() => load(true)}>
            <RefreshCw className={`h-3.5 w-3.5 ${refreshing ? 'animate-spin' : ''}`} />
            {zh ? '刷新' : 'Refresh'}
          </Button>

          <Dialog open={createOpen} onOpenChange={setCreateOpen}>
            <DialogTrigger asChild>
              <Button size="sm">
                <Plus className="h-3.5 w-3.5" /> {t('projects.new')}
              </Button>
            </DialogTrigger>
            <DialogContent className="max-w-md">
              <DialogHeader>
                <DialogTitle>{t('projects.createTitle')}</DialogTitle>
                <DialogDescription>{t('projects.createDesc')}</DialogDescription>
              </DialogHeader>
              <form onSubmit={handleCreate} className="space-y-4">
                <div className="space-y-1.5">
                  <Label>{t('projects.name')}</Label>
                  <Input
                    placeholder="core-platform"
                    value={name}
                    onChange={(e) => setName(e.target.value)}
                    required
                  />
                  {name.trim() && (
                    <div className="font-mono text-[11px] text-muted-foreground">
                      Slug: <span className="text-foreground">{previewSlug(name)}</span>
                    </div>
                  )}
                </div>
                <div className="space-y-1.5">
                  <Label>{t('projects.desc')}</Label>
                  <Textarea
                    placeholder={t('projects.descPlaceholder')}
                    value={description}
                    onChange={(e) => setDescription(e.target.value)}
                  />
                </div>
                <label className="flex cursor-pointer items-center gap-2 text-xs text-muted-foreground">
                  <input
                    type="checkbox"
                    checked={enterAfterCreate}
                    onChange={(e) => setEnterAfterCreate(e.target.checked)}
                  />
                  {zh ? '创建后直接进入项目工作台添加服务' : 'Open project workspace immediately after creation'}
                </label>
                <DialogFooter>
                  <Button type="button" variant="outline" onClick={() => setCreateOpen(false)} disabled={creating}>
                    {t('common.cancel')}
                  </Button>
                  <Button type="submit" disabled={creating}>
                    {creating && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
                    {creating ? t('projects.creating') : t('projects.createBtn')}
                  </Button>
                </DialogFooter>
              </form>
            </DialogContent>
          </Dialog>
        </div>
      </div>

      {/* Bento KPI Summary Strip */}
      {projects.length > 0 && (
        <div className="grid grid-cols-1 gap-3 sm:grid-cols-2 xl:grid-cols-4">
          <Card>
            <CardContent className="p-4">
              <div className="flex items-center justify-between text-[11px] text-muted-foreground">
                <span>{zh ? '项目空间' : 'Projects'}</span>
                <FolderKanban className="h-3.5 w-3.5 text-sky-400" />
              </div>
              <div className="mt-2 flex items-baseline gap-2 font-mono">
                <span className="text-xl font-semibold tabular-nums">{stats.totalProjects}</span>
                <span className="text-xs text-muted-foreground">
                  {stats.activeProjects} {zh ? '个运行中' : 'active'}
                </span>
                {stats.attentionProjects > 0 && (
                  <Badge variant="destructive" className="ml-auto text-[10px]">
                    {stats.attentionProjects} {zh ? '异常' : 'issues'}
                  </Badge>
                )}
              </div>
              <div className="mt-1 font-mono text-[10px] text-muted-foreground">
                {zh ? `分布于 ${stats.nodeCount || 1} 个集群节点` : `Across ${stats.nodeCount || 1} cluster node(s)`}
              </div>
            </CardContent>
          </Card>

          <Card>
            <CardContent className="p-4">
              <div className="flex items-center justify-between text-[11px] text-muted-foreground">
                <span>{zh ? '托管服务健康度' : 'Service Health'}</span>
                <Activity className="h-3.5 w-3.5 text-emerald-400" />
              </div>
              <div className="mt-2 flex items-baseline gap-1.5 font-mono">
                <span className="text-xl font-semibold tabular-nums text-emerald-500">{stats.runningServices}</span>
                <span className="text-xs text-muted-foreground">/ {stats.totalServices} {zh ? '运行中' : 'running'}</span>
                {stats.errorServices > 0 && (
                  <Badge variant="destructive" className="ml-auto text-[10px]">
                    {stats.errorServices} {zh ? '错误' : 'err'}
                  </Badge>
                )}
              </div>
              <div className="mt-1.5 h-1.5 w-full overflow-hidden rounded-full bg-secondary">
                <div
                  className="h-full rounded-full bg-emerald-500 transition-all"
                  style={{
                    width: `${stats.totalServices > 0 ? Math.round((stats.runningServices / stats.totalServices) * 100) : 0}%`,
                  }}
                />
              </div>
            </CardContent>
          </Card>

          <Card>
            <CardContent className="p-4">
              <div className="flex items-center justify-between text-[11px] text-muted-foreground">
                <span>{zh ? '工作负载构成' : 'Workload Mix'}</span>
                <Boxes className="h-3.5 w-3.5 text-violet-400" />
              </div>
              <div className="mt-2.5 flex flex-wrap items-center gap-1.5 font-mono text-[10px]">
                <Badge variant="info" className="text-[10px]">
                  <Box className="h-2.5 w-2.5" /> App {stats.appCount}
                </Badge>
                <Badge variant="warning" className="text-[10px]">
                  <Database className="h-2.5 w-2.5" /> DB {stats.dbCount}
                </Badge>
                <Badge variant="secondary" className="text-[10px]">
                  <Layers className="h-2.5 w-2.5" /> Compose {stats.composeCount}
                </Badge>
              </div>
              <div className="mt-1.5 font-mono text-[10px] text-muted-foreground">
                {zh ? '应用、数据库与编排栈统一纳管' : 'Apps, managed DBs & Compose stacks'}
              </div>
            </CardContent>
          </Card>

          <Card>
            <CardContent className="p-4">
              <div className="flex items-center justify-between text-[11px] text-muted-foreground">
                <span>{zh ? '对外域名入口' : 'Public Domains'}</span>
                <Globe className="h-3.5 w-3.5 text-amber-400" />
              </div>
              <div className="mt-2 flex items-baseline gap-2 font-mono">
                <span className="text-xl font-semibold tabular-nums">{stats.totalDomains}</span>
                <span className="text-xs text-muted-foreground">{zh ? '条反代路由' : 'routes bound'}</span>
              </div>
              <div className="mt-1 font-mono text-[10px] text-muted-foreground">
                {zh ? '支持自动 HTTPS 证书与多节点转发' : 'Auto HTTPS & multi-node ingress'}
              </div>
            </CardContent>
          </Card>
        </div>
      )}

      {/* Search, Filter, Sort & View Switcher Toolbar */}
      {projects.length > 0 && (
        <div className="flex flex-col gap-2.5 lg:flex-row lg:items-center lg:justify-between">
          <div className="relative w-full lg:max-w-sm">
            <Search className="pointer-events-none absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-muted-foreground" />
            <Input
              className="h-8 pl-8 text-xs"
              placeholder={
                zh
                  ? '搜索项目名称、服务名、域名或部署节点...'
                  : 'Search projects, services, domains or nodes...'
              }
              value={search}
              onChange={(e) => setSearch(e.target.value)}
            />
          </div>

          <div className="flex flex-wrap items-center gap-2">
            {/* Status segmented filter */}
            <div className="inline-flex rounded-lg border border-border bg-secondary/50 p-0.5 text-[11px]">
              {(
                [
                  { id: 'all', zh: '全部', en: 'All', count: projects.length },
                  { id: 'active', zh: '运行中', en: 'Active', count: stats.activeProjects },
                  { id: 'attention', zh: '异常', en: 'Issues', count: stats.attentionProjects },
                  {
                    id: 'idle',
                    zh: '空闲/停止',
                    en: 'Idle',
                    count: projects.filter((p) => p.running_count === 0 && (p.error_count ?? 0) === 0).length,
                  },
                ] as const
              ).map((tab) => (
                <button
                  key={tab.id}
                  type="button"
                  onClick={() => setStatusFilter(tab.id)}
                  className={cn(
                    'cursor-pointer rounded-md px-2.5 py-1 transition-colors',
                    statusFilter === tab.id
                      ? 'bg-background font-medium text-foreground shadow-xs'
                      : 'text-muted-foreground hover:text-foreground',
                  )}
                >
                  {zh ? tab.zh : tab.en}
                  <span className="ml-1 font-mono text-[10px] opacity-70">{tab.count}</span>
                </button>
              ))}
            </div>

            {/* Sort selector */}
            <div className="w-36">
              <Select value={sortBy} onValueChange={(v) => setSortBy(v as ProjectSort)}>
                <SelectTrigger className="h-8 text-xs">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value="updated">{zh ? '按最近更新' : 'Recently updated'}</SelectItem>
                  <SelectItem value="deployed">{zh ? '按最近部署' : 'Recently deployed'}</SelectItem>
                  <SelectItem value="services">{zh ? '按服务数量' : 'Most services'}</SelectItem>
                  <SelectItem value="name">{zh ? '按名称 A-Z' : 'Name A–Z'}</SelectItem>
                </SelectContent>
              </Select>
            </div>

            {/* Grid / List toggle */}
            <div className="inline-flex rounded-lg border border-border bg-secondary/50 p-0.5">
              <button
                type="button"
                onClick={() => setViewMode('grid')}
                className={cn(
                  'cursor-pointer rounded-md p-1.5 transition-colors',
                  viewMode === 'grid' ? 'bg-background text-foreground shadow-xs' : 'text-muted-foreground hover:text-foreground',
                )}
                title={zh ? '卡片网格视图' : 'Grid view'}
              >
                <LayoutGrid className="h-3.5 w-3.5" />
              </button>
              <button
                type="button"
                onClick={() => setViewMode('list')}
                className={cn(
                  'cursor-pointer rounded-md p-1.5 transition-colors',
                  viewMode === 'list' ? 'bg-background text-foreground shadow-xs' : 'text-muted-foreground hover:text-foreground',
                )}
                title={zh ? '紧凑列表视图' : 'List view'}
              >
                <List className="h-3.5 w-3.5" />
              </button>
            </div>
          </div>
        </div>
      )}

      {/* Projects Content */}
      {loaded && projects.length === 0 ? (
        <Card className="border-dashed">
          <CardContent className="flex flex-col items-center justify-center py-16 text-center">
            <div className="mb-3 flex h-12 w-12 items-center justify-center rounded-xl border border-border bg-secondary">
              <FolderKanban className="h-5 w-5 text-muted-foreground" />
            </div>
            <h3 className="text-sm font-medium">{t('projects.emptyTitle')}</h3>
            <p className="mt-1 max-w-sm text-xs text-muted-foreground">{t('projects.emptyDesc')}</p>
            <div className="mt-4 flex flex-wrap items-center justify-center gap-2">
              <Button size="sm" onClick={() => setCreateOpen(true)}>
                <Plus className="h-3.5 w-3.5" /> {t('projects.emptyBtn')}
              </Button>
              <Button size="sm" variant="outline" asChild>
                <Link to="/templates">
                  <Sparkles className="h-3.5 w-3.5 text-amber-400" /> {zh ? '逛逛模板商店' : 'Browse Templates'}
                </Link>
              </Button>
            </div>
          </CardContent>
        </Card>
      ) : filteredProjects.length === 0 ? (
        <Card className="border-dashed">
          <CardContent className="flex flex-col items-center justify-center py-14 text-center">
            <Search className="mb-2 h-6 w-6 text-muted-foreground/60" />
            <div className="text-xs font-medium">{zh ? '没有匹配当前筛选条件的项目' : 'No projects match your current filters'}</div>
            <Button
              size="sm"
              variant="ghost"
              className="mt-2 text-xs"
              onClick={() => {
                setSearch('')
                setStatusFilter('all')
              }}
            >
              {zh ? '重置筛选条件' : 'Reset filters'}
            </Button>
          </CardContent>
        </Card>
      ) : viewMode === 'grid' ? (
        <div className="grid grid-cols-1 gap-4 md:grid-cols-2 xl:grid-cols-3">
          {filteredProjects.map((p) => {
            const tone = projectHealthTone(p)
            const previews = p.services_preview ?? []
            const extraServices = Math.max(0, (p.service_count ?? 0) - previews.length)
            const primaryDomain = p.primary_domains?.[0]
            const extraDomains = Math.max(0, (p.domain_count ?? 0) - (primaryDomain ? 1 : 0))
            const latestDep = p.latest_deployment

            return (
              <Card
                key={p.id}
                onClick={() => navigate(`/projects/${p.id}`)}
                className={cn(
                  'group flex h-full cursor-pointer flex-col transition-all hover:border-foreground/25 hover:bg-card/90',
                  tone === 'error' && 'border-rose-500/30',
                )}
              >
                <CardHeader className="pb-3">
                  <div className="flex items-start justify-between gap-2">
                    <div className="flex min-w-0 items-center gap-2.5">
                      <div
                        className={cn(
                          'flex h-9 w-9 shrink-0 items-center justify-center rounded-lg border',
                          tone === 'error'
                            ? 'border-rose-500/30 bg-rose-500/10 text-rose-400'
                            : tone === 'running'
                              ? 'border-emerald-500/25 bg-emerald-500/10 text-emerald-400'
                              : tone === 'deploying'
                                ? 'border-amber-500/30 bg-amber-500/10 text-amber-400'
                                : 'border-border bg-secondary text-muted-foreground',
                        )}
                      >
                        <Boxes className="h-4 w-4" />
                      </div>
                      <div className="min-w-0">
                        <div className="flex items-center gap-1.5">
                          <CardTitle className="truncate group-hover:text-foreground">{p.name}</CardTitle>
                          {p.environment_names?.[0] && (
                            <Badge variant="outline" className="hidden shrink-0 font-mono text-[9px] sm:inline-flex">
                              {p.environment_names[0]}
                            </Badge>
                          )}
                        </div>
                        <div className="mt-0.5 truncate font-mono text-[11px] text-muted-foreground">{p.slug}</div>
                      </div>
                    </div>

                    <div className="flex shrink-0 items-center gap-0.5 lg:opacity-0 lg:transition-opacity lg:group-hover:opacity-100">
                      <Button
                        variant="ghost"
                        size="icon"
                        className="h-7 w-7 text-muted-foreground hover:text-foreground"
                        title={zh ? '编辑项目' : 'Edit project'}
                        onClick={(e) => openEdit(e, p)}
                      >
                        <Pencil className="h-3.5 w-3.5" />
                      </Button>
                      <Button
                        variant="ghost"
                        size="icon"
                        className="h-7 w-7 text-muted-foreground hover:text-rose-400"
                        title={zh ? '删除项目' : 'Delete project'}
                        onClick={(e) => openDelete(e, p)}
                      >
                        <Trash2 className="h-3.5 w-3.5" />
                      </Button>
                    </div>
                  </div>
                </CardHeader>

                <CardContent className="flex flex-1 flex-col justify-between space-y-3.5 pt-0">
                  <div className="space-y-3">
                    <p className="line-clamp-2 min-h-[2rem] text-xs text-muted-foreground">
                      {p.description || t('projects.noDesc')}
                    </p>

                    {/* Live Services Preview Pills (Railway / Dokploy style) */}
                    {previews.length > 0 ? (
                      <div className="flex flex-wrap gap-1.5">
                        {previews.slice(0, 4).map((sv) => (
                          <Link
                            key={sv.id}
                            to={`/services/${sv.id}`}
                            onClick={(e) => e.stopPropagation()}
                            className="inline-flex max-w-[155px] items-center gap-1.5 rounded-md border border-border/70 bg-secondary/50 px-2 py-1 font-mono text-[10px] transition-colors hover:border-foreground/30 hover:bg-secondary"
                            title={`${sv.name} (${sv.status})`}
                          >
                            <StatusDot status={sv.status} pulse={sv.status === 'running'} />
                            <ServiceTypeIcon svc={sv} />
                            <span className="truncate">{sv.name}</span>
                          </Link>
                        ))}
                        {extraServices + Math.max(0, previews.length - 4) > 0 && (
                          <span className="inline-flex items-center rounded-md border border-border/50 bg-secondary/30 px-2 py-1 font-mono text-[10px] text-muted-foreground">
                            +{extraServices + Math.max(0, previews.length - 4)}
                          </span>
                        )}
                      </div>
                    ) : (
                      <div className="rounded-md border border-dashed border-border/70 bg-secondary/20 px-2.5 py-2 text-[11px] text-muted-foreground">
                        {zh ? '尚未部署任何服务，点击进入工作台创建' : 'No services yet — click to open workspace'}
                      </div>
                    )}

                    {/* Primary Domain Quick Access */}
                    {primaryDomain && (
                      <div className="flex items-center gap-1.5 text-[11px] font-mono">
                        <a
                          href={`${primaryDomain.https_enabled ? 'https' : 'http'}://${primaryDomain.host}`}
                          target="_blank"
                          rel="noreferrer"
                          onClick={(e) => e.stopPropagation()}
                          className="inline-flex min-w-0 items-center gap-1 rounded border border-border/60 bg-background/60 px-2 py-0.5 text-sky-400 transition-colors hover:border-sky-400/50"
                        >
                          {primaryDomain.https_enabled ? (
                            <Lock className="h-2.5 w-2.5 shrink-0 text-emerald-400" />
                          ) : (
                            <Globe className="h-2.5 w-2.5 shrink-0" />
                          )}
                          <span className="truncate">{primaryDomain.host}</span>
                          <ExternalLink className="h-2.5 w-2.5 shrink-0 opacity-70" />
                        </a>
                        {extraDomains > 0 && (
                          <span className="shrink-0 text-[10px] text-muted-foreground">+{extraDomains}</span>
                        )}
                      </div>
                    )}
                  </div>

                  {/* Card Footer: Health + Nodes/Members + Latest Deployment */}
                  <div className="space-y-2 border-t border-border/60 pt-3">
                    <div className="flex flex-wrap items-center justify-between gap-2 text-xs">
                      <div className="flex flex-wrap items-center gap-1.5 font-mono">
                        <Badge
                          variant={
                            tone === 'error'
                              ? 'destructive'
                              : p.running_count > 0
                                ? 'success'
                                : 'secondary'
                          }
                          className="text-[10px]"
                        >
                          <StatusDot
                            status={tone === 'error' ? 'error' : p.running_count > 0 ? 'running' : 'stopped'}
                            pulse={p.running_count > 0}
                          />
                          {p.running_count}/{p.service_count} {t('projects.runningOf')}
                        </Badge>
                        {(p.nodes?.length ?? 0) > 0 && (
                          <span
                            className="inline-flex items-center gap-1 text-[10px] text-muted-foreground"
                            title={p.nodes!.join(', ')}
                          >
                            <Server className="h-2.5 w-2.5" />
                            <span className="max-w-[90px] truncate">{p.nodes![0]}</span>
                            {p.nodes!.length > 1 && <span>+{p.nodes!.length - 1}</span>}
                          </span>
                        )}
                        {(p.member_count ?? 0) > 0 && (
                          <span className="inline-flex items-center gap-0.5 text-[10px] text-muted-foreground">
                            <Users className="h-2.5 w-2.5" />
                            {p.member_count}
                          </span>
                        )}
                      </div>
                      <span className="inline-flex items-center gap-1 text-[11px] text-muted-foreground transition-colors group-hover:text-foreground">
                        {formatRelativeTime(p.updated_at, lang)}
                        <ArrowRight className="h-3 w-3" />
                      </span>
                    </div>

                    {latestDep && (
                      <div className="flex items-center justify-between gap-2 font-mono text-[10px] text-muted-foreground">
                        <span className="inline-flex min-w-0 items-center gap-1.5 truncate">
                          <Rocket className="h-2.5 w-2.5 shrink-0 text-sky-400" />
                          <span className="truncate">{latestDep.service_name}</span>
                          <span
                            className={cn(
                              'shrink-0',
                              latestDep.status === 'success'
                                ? 'text-emerald-500'
                                : latestDep.status === 'failed'
                                  ? 'text-rose-400'
                                  : 'text-amber-400',
                            )}
                          >
                            · {statusLabel(latestDep.status)}
                          </span>
                        </span>
                        <span className="shrink-0">{formatRelativeTime(latestDep.started_at, lang)}</span>
                      </div>
                    )}
                  </div>
                </CardContent>
              </Card>
            )
          })}
        </div>
      ) : (
        /* Compact List / Table View */
        <Card>
          <CardContent className="p-0">
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>{zh ? '项目' : 'Project'}</TableHead>
                  <TableHead>{zh ? '运行状态 / 服务' : 'Services'}</TableHead>
                  <TableHead>{zh ? '域名与节点' : 'Domains & Nodes'}</TableHead>
                  <TableHead>{zh ? '最近部署' : 'Latest Deployment'}</TableHead>
                  <TableHead>{zh ? '更新时间' : 'Updated'}</TableHead>
                  <TableHead className="text-right">{zh ? '操作' : 'Actions'}</TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {filteredProjects.map((p) => {
                  const tone = projectHealthTone(p)
                  const previews = p.services_preview ?? []
                  const primaryDomain = p.primary_domains?.[0]
                  const latestDep = p.latest_deployment
                  return (
                    <TableRow
                      key={p.id}
                      className="cursor-pointer"
                      onClick={() => navigate(`/projects/${p.id}`)}
                    >
                      <TableCell>
                        <div className="flex items-center gap-2.5">
                          <div className="flex h-8 w-8 shrink-0 items-center justify-center rounded-lg border border-border bg-secondary">
                            <Boxes className={cn('h-3.5 w-3.5', tone === 'error' ? 'text-rose-400' : 'text-emerald-400')} />
                          </div>
                          <div className="min-w-0">
                            <div className="flex items-center gap-1.5 font-medium">
                              <span className="truncate">{p.name}</span>
                              {p.environment_names?.[0] && (
                                <Badge variant="outline" className="font-mono text-[9px]">
                                  {p.environment_names[0]}
                                </Badge>
                              )}
                            </div>
                            <div className="max-w-[240px] truncate text-[11px] text-muted-foreground">
                              {p.description || p.slug}
                            </div>
                          </div>
                        </div>
                      </TableCell>
                      <TableCell>
                        <div className="flex flex-wrap items-center gap-1.5">
                          <Badge
                            variant={tone === 'error' ? 'destructive' : p.running_count > 0 ? 'success' : 'secondary'}
                            className="font-mono text-[10px]"
                          >
                            <StatusDot
                              status={tone === 'error' ? 'error' : p.running_count > 0 ? 'running' : 'stopped'}
                              pulse={p.running_count > 0}
                            />
                            {p.running_count}/{p.service_count}
                          </Badge>
                          {previews.slice(0, 3).map((sv) => (
                            <Link
                              key={sv.id}
                              to={`/services/${sv.id}`}
                              onClick={(e) => e.stopPropagation()}
                              className="inline-flex max-w-[110px] items-center gap-1 rounded border border-border/60 bg-secondary/40 px-1.5 py-0.5 font-mono text-[10px] hover:border-foreground/30"
                            >
                              <ServiceTypeIcon svc={sv} />
                              <span className="truncate">{sv.name}</span>
                            </Link>
                          ))}
                        </div>
                      </TableCell>
                      <TableCell className="font-mono text-[11px]">
                        {primaryDomain ? (
                          <a
                            href={`${primaryDomain.https_enabled ? 'https' : 'http'}://${primaryDomain.host}`}
                            target="_blank"
                            rel="noreferrer"
                            onClick={(e) => e.stopPropagation()}
                            className="inline-flex max-w-[180px] items-center gap-1 text-sky-400 hover:underline"
                          >
                            {primaryDomain.https_enabled && <Lock className="h-2.5 w-2.5 shrink-0 text-emerald-400" />}
                            <span className="truncate">{primaryDomain.host}</span>
                          </a>
                        ) : (
                          <span className="text-muted-foreground">—</span>
                        )}
                        {(p.nodes?.length ?? 0) > 0 && (
                          <div className="mt-0.5 text-[10px] text-muted-foreground">
                            {p.nodes!.join(', ')}
                          </div>
                        )}
                      </TableCell>
                      <TableCell className="font-mono text-[11px]">
                        {latestDep ? (
                          <div>
                            <div className="flex items-center gap-1.5">
                              <span className="max-w-[120px] truncate">{latestDep.service_name}</span>
                              <Badge
                                variant={
                                  latestDep.status === 'success'
                                    ? 'success'
                                    : latestDep.status === 'failed'
                                      ? 'destructive'
                                      : 'warning'
                                }
                                className="text-[9px]"
                              >
                                {statusLabel(latestDep.status)}
                              </Badge>
                            </div>
                            <div className="text-[10px] text-muted-foreground">
                              {formatRelativeTime(latestDep.started_at, lang)}
                            </div>
                          </div>
                        ) : (
                          <span className="text-muted-foreground">—</span>
                        )}
                      </TableCell>
                      <TableCell className="whitespace-nowrap font-mono text-[11px] text-muted-foreground">
                        {formatRelativeTime(p.updated_at, lang)}
                      </TableCell>
                      <TableCell className="text-right">
                        <div className="inline-flex items-center gap-1">
                          <Button
                            variant="ghost"
                            size="icon"
                            className="h-7 w-7 text-muted-foreground hover:text-foreground"
                            onClick={(e) => openEdit(e, p)}
                          >
                            <Pencil className="h-3.5 w-3.5" />
                          </Button>
                          <Button
                            variant="ghost"
                            size="icon"
                            className="h-7 w-7 text-muted-foreground hover:text-rose-400"
                            onClick={(e) => openDelete(e, p)}
                          >
                            <Trash2 className="h-3.5 w-3.5" />
                          </Button>
                        </div>
                      </TableCell>
                    </TableRow>
                  )
                })}
              </TableBody>
            </Table>
          </CardContent>
        </Card>
      )}

      {/* Edit Project Dialog */}
      <Dialog open={!!editTarget} onOpenChange={(o) => !savingEdit && !o && setEditTarget(null)}>
        <DialogContent className="max-w-md">
          <DialogHeader>
            <DialogTitle>{zh ? '编辑项目信息' : 'Edit Project'}</DialogTitle>
            <DialogDescription>
              {zh ? '更新项目显示名称与备注描述（不影响现有服务与域名）。' : 'Update project display name and description.'}
            </DialogDescription>
          </DialogHeader>
          <form onSubmit={handleSaveEdit} className="space-y-4">
            <div className="space-y-1.5">
              <Label>{t('projects.name')}</Label>
              <Input value={editName} onChange={(e) => setEditName(e.target.value)} required />
            </div>
            <div className="space-y-1.5">
              <Label>{t('projects.desc')}</Label>
              <Textarea value={editDescription} onChange={(e) => setEditDescription(e.target.value)} />
            </div>
            <DialogFooter>
              <Button type="button" variant="outline" onClick={() => setEditTarget(null)} disabled={savingEdit}>
                {t('common.cancel')}
              </Button>
              <Button type="submit" disabled={savingEdit}>
                {savingEdit && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
                {zh ? '保存更改' : 'Save Changes'}
              </Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>

      {/* Delete Project Confirmation Dialog */}
      <Dialog open={!!deleteTarget} onOpenChange={(o) => !deleting && !o && setDeleteTarget(null)}>
        <DialogContent className="max-w-md">
          <DialogHeader>
            <DialogTitle className="flex items-center gap-2 text-rose-500">
              <ShieldAlert className="h-4 w-4" />
              {zh ? `确认删除项目「${deleteTarget?.name}」？` : `Delete project "${deleteTarget?.name}"?`}
            </DialogTitle>
            <DialogDescription>{t('projects.confirmDelete')}</DialogDescription>
          </DialogHeader>
          {(deleteTarget?.service_count ?? 0) > 0 && (
            <div className="rounded-lg border border-rose-500/30 bg-rose-500/10 p-3 text-xs text-rose-500 dark:text-rose-300">
              {zh
                ? `该项目下包含 ${deleteTarget?.service_count} 个托管服务（其中 ${deleteTarget?.running_count} 个正在运行），删除项目将一并停止并移除这些服务及其域名绑定，操作不可撤销。`
                : `This project contains ${deleteTarget?.service_count} service(s) (${deleteTarget?.running_count} running). Deleting it will remove all services and domains permanently.`}
            </div>
          )}
          <DialogFooter>
            <Button variant="outline" onClick={() => setDeleteTarget(null)} disabled={deleting}>
              {t('common.cancel')}
            </Button>
            <Button variant="destructive" onClick={handleConfirmDelete} disabled={deleting}>
              {deleting && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
              {zh ? '确认删除项目' : 'Delete Project'}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </div>
  )
}
