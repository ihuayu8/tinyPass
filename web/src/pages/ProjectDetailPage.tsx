import React, { useEffect, useState } from 'react'
import { Link, useParams } from 'react-router-dom'
import { toast } from 'sonner'
import { ArrowLeft, Box, Database, GitBranch, Globe, Layers, Plus, Rocket, Server, Trash2, UserPlus, Users } from 'lucide-react'
import { api, type NodeItem, type Project, type ProjectMember, type Registry, type Service, type User } from '@/lib/api'
import { useI18n } from '@/lib/i18n'
import { Badge, Button, Card, CardContent, CardDescription, CardHeader, CardTitle, Input, Label, StatusDot, Textarea } from '@/components/ui/primitives'
import { NodeSelect, pickLowestLoadNode } from '@/components/NodeSelect'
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
  Tabs,
  TabsContent,
  TabsList,
  TabsTrigger,
} from '@/components/ui/overlays'

const defaultComposeSample = `services:
  web:
    image: nginx:alpine
    restart: unless-stopped
`

export function ProjectDetailPage() {
  const { id = '' } = useParams()
  const { lang, t, statusLabel } = useI18n()
  const [project, setProject] = useState<Project | null>(null)
  const [services, setServices] = useState<Service[]>([])
  const [members, setMembers] = useState<ProjectMember[]>([])
  const [nodes, setNodes] = useState<NodeItem[]>([])
  const [registries, setRegistries] = useState<Registry[]>([])
  const [allUsers, setAllUsers] = useState<User[]>([])

  const [createOpen, setCreateOpen] = useState(false)
  const [svcName, setSvcName] = useState('')
  const [svcType, setSvcType] = useState<'app' | 'compose'>('app')
  const [sourceType, setSourceType] = useState<'image' | 'git' | 'raw_compose'>('image')
  const [nodeId, setNodeId] = useState('')
  const [image, setImage] = useState('nginx:alpine')
  const [registryId, setRegistryId] = useState('auto')
  const [gitUrl, setGitUrl] = useState('')
  const [gitBranch, setGitBranch] = useState('main')
  const [dockerfilePath, setDockerfilePath] = useState('Dockerfile')
  const [composeYaml, setComposeYaml] = useState(defaultComposeSample)
  const [envVars, setEnvVars] = useState('')
  const [memLimitMB, setMemLimitMB] = useState('512')
  const [submitting, setSubmitting] = useState(false)

  // Create Managed Database form
  const [dbOpen, setDbOpen] = useState(false)
  const [dbNameInput, setDbNameInput] = useState('')
  const [dbEngine, setDbEngine] = useState<'postgres' | 'mysql' | 'mariadb' | 'redis' | 'mongo'>('postgres')
  const [dbDatabase, setDbDatabase] = useState('appdb')
  const [dbUser, setDbUser] = useState('tinypass')
  const [dbExposePort, setDbExposePort] = useState('0')
  const [dbSubmitting, setDbSubmitting] = useState(false)

  const [memberUserId, setMemberUserId] = useState('')
  const [memberRole, setMemberRole] = useState<'developer' | 'viewer'>('developer')

  const load = async () => {
    try {
      const [res, nodeList, regList] = await Promise.all([
        api.getProject(id),
        api.listNodes(),
        api.listRegistries().catch(() => [] as Registry[]),
      ])
      setProject(res.project)
      setServices(res.services ?? [])
      setMembers(res.members ?? [])
      setNodes(nodeList)
      setRegistries(regList)
      if (!nodeId && nodeList.length > 0) {
        const preferred = pickLowestLoadNode(nodeList)
        if (preferred) setNodeId(preferred.id)
      }
      api.listUsers().then(setAllUsers).catch(() => {})
    } catch (err: any) {
      toast.error(err?.message || 'Load failed')
    }
  }

  useEffect(() => {
    load()
  }, [id])

  useEffect(() => {
    if (!createOpen && !dbOpen) return
    api.listNodes().then((nodeList) => {
      setNodes(nodeList)
      setNodeId((prev) => (prev && nodeList.some((n) => n.id === prev) ? prev : pickLowestLoadNode(nodeList)?.id ?? ''))
    }).catch(() => {})
  }, [createOpen, dbOpen])

  const handleCreateService = async (e: React.FormEvent) => {
    e.preventDefault()
    setSubmitting(true)
    try {
      const created = await api.createService(id, {
        name: svcName,
        type: svcType,
        source_type: svcType === 'compose' ? 'raw_compose' : sourceType,
        node_id: nodeId,
        registry_id: svcType === 'app' && sourceType === 'image' && registryId !== 'auto' ? registryId : '',
        image: sourceType === 'image' ? image : '',
        git_url: sourceType === 'git' ? gitUrl : '',
        git_branch: gitBranch,
        dockerfile_path: dockerfilePath,
        compose_yaml: svcType === 'compose' ? composeYaml : '',
        env_vars: envVars,
        mem_limit_mb: Number(memLimitMB) || 0,
      })
      toast.success(lang === 'zh' ? `服务「${created.name}」已创建` : `Service "${created.name}" created`)
      setCreateOpen(false)
      setSvcName('')
      setRegistryId('auto')
      await load()
    } catch (err: any) {
      toast.error(err?.message || 'Failed')
    } finally {
      setSubmitting(false)
    }
  }

  const handleCreateDB = async (e: React.FormEvent) => {
    e.preventDefault()
    setDbSubmitting(true)
    try {
      await api.createDatabase(id, {
        name: dbNameInput,
        node_id: nodeId,
        db_engine: dbEngine,
        db_name: dbDatabase,
        db_user: dbUser,
        expose_port: Number(dbExposePort) || 0,
        mem_limit_mb: 512,
        auto_deploy: true,
      })
      toast.success(lang === 'zh' ? `托管数据库「${dbNameInput}」已创建并自动启动部署` : `Managed database "${dbNameInput}" created & deploying`)
      setDbOpen(false)
      setDbNameInput('')
      await load()
    } catch (err: any) {
      toast.error(err?.message || 'Failed to create database')
    } finally {
      setDbSubmitting(false)
    }
  }

  const handleDeploy = async (e: React.MouseEvent, sv: Service) => {
    e.preventDefault()
    e.stopPropagation()
    try {
      await api.deployService(sv.id)
      toast.success(lang === 'zh' ? `已为「${sv.name}」提交部署任务` : `Deployment queued for "${sv.name}"`)
      await load()
    } catch (err: any) {
      toast.error(err?.message || 'Deploy failed')
    }
  }

  const handleAddMember = async (e: React.FormEvent) => {
    e.preventDefault()
    if (!memberUserId) return
    try {
      await api.upsertProjectMember(id, { user_id: memberUserId, role: memberRole })
      toast.success(lang === 'zh' ? '项目成员权限已更新' : 'Project access updated')
      setMemberUserId('')
      await load()
    } catch (err: any) {
      toast.error(err?.message || 'Failed')
    }
  }

  const handleRemoveMember = async (userId: string) => {
    try {
      await api.removeProjectMember(id, userId)
      toast.success(lang === 'zh' ? '成员已移除' : 'Member removed')
      await load()
    } catch (err: any) {
      toast.error(err?.message || 'Failed')
    }
  }

  if (!project) {
    return <div className="py-12 text-center text-xs text-muted-foreground font-mono">{t('common.loading')}</div>
  }

  return (
    <div className="space-y-6">
      <div className="flex flex-wrap items-center justify-between gap-4">
        <div className="space-y-1">
          <Link to="/projects" className="inline-flex items-center gap-1.5 text-xs text-muted-foreground hover:text-foreground">
            <ArrowLeft className="h-3.5 w-3.5" /> {t('projects.back')}
          </Link>
          <div className="flex items-center gap-2.5">
            <h1 className="text-xl font-semibold tracking-tight">{project.name}</h1>
            <Badge variant="outline" className="font-mono text-[10px]">production</Badge>
          </div>
          {project.description && <p className="text-xs text-muted-foreground">{project.description}</p>}
        </div>

        <div className="flex w-full flex-wrap items-center gap-2 sm:w-auto">
        <Dialog open={dbOpen} onOpenChange={setDbOpen}>
          <DialogTrigger asChild>
            <Button size="sm" variant="outline" className="flex-1 sm:flex-none">
              <Database className="h-3.5 w-3.5 text-emerald-400" /> {lang === 'zh' ? '一键数据库' : 'New Database'}
            </Button>
          </DialogTrigger>
          <DialogContent className="max-w-lg">
            <DialogHeader>
              <DialogTitle>{lang === 'zh' ? '一键创建托管数据库' : 'Provision Managed Database'}</DialogTitle>
              <DialogDescription>
                {lang === 'zh'
                  ? '自动配置官方轻量镜像、强随机密码、持久化数据卷与定时 S3 备份能力。'
                  : 'Automatically configures official images, strong passwords, persistent volumes, and backup support.'}
              </DialogDescription>
            </DialogHeader>
            <form onSubmit={handleCreateDB} className="space-y-3.5">
              <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                <div className="space-y-1.5">
                  <Label>{lang === 'zh' ? '实例名称' : 'Instance Name'}</Label>
                  <Input placeholder="main-postgres" value={dbNameInput} onChange={(e) => setDbNameInput(e.target.value)} required />
                </div>
                <div className="space-y-1.5">
                  <Label>{t('project.targetServer')}</Label>
                  <NodeSelect
                    nodes={nodes}
                    value={nodeId}
                    onValueChange={setNodeId}
                    placeholder={t('project.selectServer')}
                  />
                </div>
              </div>
              <div className="grid grid-cols-3 gap-1.5 sm:grid-cols-5">
                {(['postgres', 'mysql', 'mariadb', 'redis', 'mongo'] as const).map((eng) => (
                  <button
                    type="button"
                    key={eng}
                    onClick={() => setDbEngine(eng)}
                    className={`rounded-lg border py-2 text-[11px] font-mono font-medium uppercase cursor-pointer transition-colors ${
                      dbEngine === eng ? 'border-emerald-400 bg-emerald-500/15 text-emerald-400' : 'border-border text-muted-foreground hover:text-foreground'
                    }`}
                  >
                    {eng}
                  </button>
                ))}
              </div>
              {dbEngine !== 'redis' && (
                <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                  <div className="space-y-1.5">
                    <Label>{lang === 'zh' ? '默认数据库名' : 'Database Name'}</Label>
                    <Input className="font-mono" value={dbDatabase} onChange={(e) => setDbDatabase(e.target.value)} />
                  </div>
                  <div className="space-y-1.5">
                    <Label>{lang === 'zh' ? '用户名' : 'Username'}</Label>
                    <Input className="font-mono" value={dbUser} onChange={(e) => setDbUser(e.target.value)} />
                  </div>
                </div>
              )}
              <div className="space-y-1.5">
                <Label>{lang === 'zh' ? '可选公网暴露端口（默认 0 仅内网访问更安全）' : 'External Port (0 = internal network only)'}</Label>
                <Input type="number" className="font-mono" value={dbExposePort} onChange={(e) => setDbExposePort(e.target.value)} />
              </div>
              <DialogFooter>
                <Button type="submit" disabled={dbSubmitting}>
                  {dbSubmitting ? t('common.pleaseWait') : lang === 'zh' ? '创建并立即启动' : 'Create & Start'}
                </Button>
              </DialogFooter>
            </form>
          </DialogContent>
        </Dialog>

        <Dialog open={createOpen} onOpenChange={setCreateOpen}>
          <DialogTrigger asChild>
            <Button size="sm" className="flex-1 sm:flex-none">
              <Plus className="h-3.5 w-3.5" /> {t('project.newService')}
            </Button>
          </DialogTrigger>
          <DialogContent className="max-w-xl">
            <DialogHeader>
              <DialogTitle>{t('project.deployTitle')}</DialogTitle>
              <DialogDescription>{t('project.deployDesc')}</DialogDescription>
            </DialogHeader>
            <form onSubmit={handleCreateService} className="space-y-4">
              <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                <div className="space-y-1.5">
                  <Label>{t('project.svcName')}</Label>
                  <Input placeholder="api-gateway" value={svcName} onChange={(e) => setSvcName(e.target.value)} required />
                </div>
                <div className="space-y-1.5">
                  <Label>{t('project.targetServer')}</Label>
                  <NodeSelect
                    nodes={nodes}
                    value={nodeId}
                    onValueChange={setNodeId}
                    placeholder={t('project.selectServer')}
                  />
                </div>
              </div>

              <div className="grid grid-cols-3 gap-2">
                {[
                  { label: t('project.typeImage'), t: 'app' as const, s: 'image' as const, icon: Box },
                  { label: t('project.typeGit'), t: 'app' as const, s: 'git' as const, icon: GitBranch },
                  { label: t('project.typeCompose'), t: 'compose' as const, s: 'raw_compose' as const, icon: Layers },
                ].map((opt) => {
                  const active = svcType === opt.t && (opt.t === 'compose' || sourceType === opt.s)
                  return (
                    <button
                      type="button"
                      key={opt.label}
                      onClick={() => {
                        setSvcType(opt.t)
                        setSourceType(opt.s)
                      }}
                      className={`flex flex-col items-center gap-1.5 rounded-lg border p-3 text-xs font-medium transition-all cursor-pointer ${
                        active ? 'border-foreground bg-accent text-foreground' : 'border-border text-muted-foreground hover:border-foreground/30'
                      }`}
                    >
                      <opt.icon className="h-4 w-4" />
                      {opt.label}
                    </button>
                  )
                })}
              </div>

              {svcType === 'app' && sourceType === 'image' && (
                <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                  <div className="space-y-1.5">
                    <Label>{t('project.imageRef')}</Label>
                    <Input className="font-mono" placeholder="nginx:alpine 或 docker.cnb.cool/org/app:latest" value={image} onChange={(e) => setImage(e.target.value)} required />
                  </div>
                  <div className="space-y-1.5">
                    <Label>{lang === 'zh' ? '私有镜像仓库凭证' : 'Private Registry Auth'}</Label>
                    <Select value={registryId} onValueChange={setRegistryId}>
                      <SelectTrigger><SelectValue /></SelectTrigger>
                      <SelectContent>
                        <SelectItem value="auto">
                          {lang === 'zh' ? '自动按镜像域名匹配（公开镜像无需鉴权）' : 'Auto-match by image host'}
                        </SelectItem>
                        {registries.map((r) => (
                          <SelectItem key={r.id} value={r.id}>{r.name} ({r.server_url})</SelectItem>
                        ))}
                      </SelectContent>
                    </Select>
                  </div>
                </div>
              )}

              {svcType === 'app' && sourceType === 'git' && (
                <div className="space-y-3">
                  <div className="space-y-1.5">
                    <Label>{t('project.gitUrl')}</Label>
                    <Input className="font-mono" placeholder="https://github.com/org/repo.git" value={gitUrl} onChange={(e) => setGitUrl(e.target.value)} required />
                  </div>
                  <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                    <div className="space-y-1.5">
                      <Label>{t('project.gitBranch')}</Label>
                      <Input className="font-mono" value={gitBranch} onChange={(e) => setGitBranch(e.target.value)} />
                    </div>
                    <div className="space-y-1.5">
                      <Label>{t('project.dockerfilePath')}</Label>
                      <Input className="font-mono" value={dockerfilePath} onChange={(e) => setDockerfilePath(e.target.value)} />
                    </div>
                  </div>
                </div>
              )}

              {svcType === 'compose' && (
                <div className="space-y-1.5">
                  <Label>{t('project.composeYaml')}</Label>
                  <Textarea className="font-mono text-xs min-h-[150px]" value={composeYaml} onChange={(e) => setComposeYaml(e.target.value)} required />
                </div>
              )}

              <div className="grid grid-cols-1 gap-3 sm:grid-cols-3">
                <div className="space-y-1.5 sm:col-span-2">
                  <Label>{t('project.envVars')}</Label>
                  <Textarea className="font-mono text-xs min-h-[72px]" placeholder={"NODE_ENV=production\nPORT=3000"} value={envVars} onChange={(e) => setEnvVars(e.target.value)} />
                </div>
                <div className="space-y-1.5">
                  <Label>{t('project.memLimit')}</Label>
                  <Input type="number" className="font-mono" value={memLimitMB} onChange={(e) => setMemLimitMB(e.target.value)} />
                </div>
              </div>

              <DialogFooter>
                <Button type="submit" disabled={submitting}>
                  {submitting ? t('projects.creating') : t('project.createSvc')}
                </Button>
              </DialogFooter>
            </form>
          </DialogContent>
        </Dialog>
        </div>
      </div>

      <Tabs defaultValue="services">
        <TabsList className="w-full sm:w-auto">
          <TabsTrigger value="services">
            <Box className="h-3.5 w-3.5" /> {t('project.tabServices')} ({services.length})
          </TabsTrigger>
          <TabsTrigger value="members">
            <Users className="h-3.5 w-3.5" /> {t('project.tabMembers')} ({members.length})
          </TabsTrigger>
        </TabsList>

        <TabsContent value="services">
          {services.length === 0 ? (
            <Card className="border-dashed">
              <CardContent className="flex flex-col items-center justify-center py-14 text-center">
                <Box className="h-7 w-7 text-muted-foreground/50 mb-2" />
                <div className="text-sm font-medium">{t('project.emptySvcTitle')}</div>
                <p className="text-xs text-muted-foreground mt-1">{t('project.emptySvcDesc')}</p>
                <Button size="sm" className="mt-4" onClick={() => setCreateOpen(true)}>
                  <Plus className="h-3.5 w-3.5" /> {t('project.addSvc')}
                </Button>
              </CardContent>
            </Card>
          ) : (
            <div className="grid grid-cols-1 gap-4 md:grid-cols-2 xl:grid-cols-3">
              {services.map((sv) => (
                <Link key={sv.id} to={`/services/${sv.id}`} className="group block">
                  <Card className="h-full transition-all hover:border-foreground/25">
                    <CardHeader className="pb-3">
                      <div className="flex items-start justify-between gap-2">
                        <div className="min-w-0">
                          <div className="flex items-center gap-2">
                            <StatusDot status={sv.status} />
                            <CardTitle className="truncate">{sv.name}</CardTitle>
                          </div>
                          <div className="flex items-center gap-2 mt-1.5 text-[11px] font-mono text-muted-foreground">
                            <Badge variant="outline" className="text-[10px]">{sv.type}</Badge>
                            <span className="inline-flex items-center gap-1 truncate">
                              <Server className="h-3 w-3" /> {sv.node_name || sv.node_id.slice(0, 8)}
                            </span>
                          </div>
                        </div>
                        <Button size="sm" variant="secondary" className="h-7 px-2.5 text-[11px]" onClick={(e) => handleDeploy(e, sv)}>
                          <Rocket className="h-3 w-3" /> {t('project.deploy')}
                        </Button>
                      </div>
                    </CardHeader>
                    <CardContent className="space-y-3">
                      <div className="truncate rounded-md bg-secondary/60 px-2.5 py-1.5 font-mono text-[11px] text-muted-foreground">
                        {sv.type === 'compose' ? 'docker-compose.yml' : sv.source_type === 'git' ? sv.git_url : sv.image}
                      </div>
                      {sv.domains && sv.domains.length > 0 ? (
                        <div className="flex flex-wrap gap-1.5">
                          {sv.domains.map((d) => (
                            <Badge key={d.id} variant="info" className="font-mono text-[10px]">
                              <Globe className="h-2.5 w-2.5" /> {d.host}
                            </Badge>
                          ))}
                        </div>
                      ) : (
                        <div className="text-[11px] text-muted-foreground">{t('project.noDomain')}</div>
                      )}
                    </CardContent>
                  </Card>
                </Link>
              ))}
            </div>
          )}
        </TabsContent>

        <TabsContent value="members">
          <div className="grid grid-cols-1 gap-4 lg:grid-cols-3">
            <Card className="lg:col-span-2">
              <CardHeader>
                <CardTitle>{t('project.membersTitle')}</CardTitle>
                <CardDescription>{t('project.membersDesc')}</CardDescription>
              </CardHeader>
              <CardContent>
                {members.length === 0 ? (
                  <div className="py-6 text-center text-xs text-muted-foreground">{t('project.noMembers')}</div>
                ) : (
                  <div className="divide-y divide-border/60">
                    {members.map((m) => (
                      <div key={m.id} className="flex items-center justify-between py-2.5 text-xs">
                        <div>
                          <div className="font-medium">{m.user_name}</div>
                          <div className="text-[11px] font-mono text-muted-foreground">{m.user_email}</div>
                        </div>
                        <div className="flex items-center gap-2">
                          <Badge variant={m.role === 'developer' ? 'info' : 'secondary'}>
                            {m.role === 'developer' ? t('role.developer') : t('role.viewer')}
                          </Badge>
                          <Button variant="ghost" size="icon" className="h-7 w-7 text-rose-400" onClick={() => handleRemoveMember(m.user_id)}>
                            <Trash2 className="h-3.5 w-3.5" />
                          </Button>
                        </div>
                      </div>
                    ))}
                  </div>
                )}
              </CardContent>
            </Card>

            <Card>
              <CardHeader>
                <CardTitle className="flex items-center gap-2">
                  <UserPlus className="h-4 w-4" /> {t('project.grantTitle')}
                </CardTitle>
                <CardDescription>{t('project.grantDesc')}</CardDescription>
              </CardHeader>
              <CardContent>
                <form onSubmit={handleAddMember} className="space-y-3">
                  <div className="space-y-1.5">
                    <Label>{t('project.selectUser')}</Label>
                    <Select value={memberUserId} onValueChange={setMemberUserId}>
                      <SelectTrigger><SelectValue placeholder={t('project.selectUser')} /></SelectTrigger>
                      <SelectContent>
                        {allUsers.map((u) => (
                          <SelectItem key={u.id} value={u.id}>{u.name} ({u.email})</SelectItem>
                        ))}
                      </SelectContent>
                    </Select>
                  </div>
                  <div className="space-y-1.5">
                    <Label>{t('project.projectRole')}</Label>
                    <Select value={memberRole} onValueChange={(v) => setMemberRole(v as 'developer' | 'viewer')}>
                      <SelectTrigger><SelectValue /></SelectTrigger>
                      <SelectContent>
                        <SelectItem value="developer">{t('role.developer')}</SelectItem>
                        <SelectItem value="viewer">{t('role.viewer')}</SelectItem>
                      </SelectContent>
                    </Select>
                  </div>
                  <Button type="submit" size="sm" className="w-full" disabled={!memberUserId}>
                    {t('project.saveRole')}
                  </Button>
                </form>
              </CardContent>
            </Card>
          </div>
        </TabsContent>
      </Tabs>
    </div>
  )
}
