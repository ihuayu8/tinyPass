import React, { useEffect, useMemo, useState } from 'react'
import { Link, useParams } from 'react-router-dom'
import { toast } from 'sonner'
import {
  ArrowLeft,
  Box,
  Clock,
  Copy,
  Database,
  Edit3,
  FileKey2,
  GitBranch,
  Globe,
  KeyRound,
  Layers,
  Plus,
  Rocket,
  Save,
  Server,
  Trash2,
  UserPlus,
  Users,
} from 'lucide-react'
import {
  api,
  type Environment,
  type NodeItem,
  type Project,
  type ProjectMember,
  type Registry,
  type Service,
  type User,
} from '@/lib/api'
import { useI18n } from '@/lib/i18n'
import { Badge, Button, Card, CardContent, CardDescription, CardHeader, CardTitle, Input, Label, StatusDot, Switch, Textarea } from '@/components/ui/primitives'
import { NodeSelect, pickLowestLoadNode } from '@/components/NodeSelect'
import { ConfigMapsPanel } from '@/components/ConfigMapsPanel'
import { ServiceCronJobsPanel } from '@/components/ServiceCronJobsPanel'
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
  const { lang, t } = useI18n()
  const [project, setProject] = useState<Project | null>(null)
  const [environments, setEnvironments] = useState<Environment[]>([])
  const [activeEnvId, setActiveEnvId] = useState<string>('__all__')
  const [services, setServices] = useState<Service[]>([])
  const [members, setMembers] = useState<ProjectMember[]>([])
  const [nodes, setNodes] = useState<NodeItem[]>([])
  const [registries, setRegistries] = useState<Registry[]>([])
  const [allUsers, setAllUsers] = useState<User[]>([])

  // Environment Create / Edit
  const [envModalOpen, setEnvModalOpen] = useState(false)
  const [editingEnv, setEditingEnv] = useState<Environment | null>(null)
  const [envNameInput, setEnvNameInput] = useState('')
  const [cloneFromEnvId, setCloneFromEnvId] = useState('__none__')
  const [cloneServicesFlag, setCloneServicesFlag] = useState(false)
  const [confirmHostBinds, setConfirmHostBinds] = useState(false)
  const [confirmSharedConfig, setConfirmSharedConfig] = useState(false)
  const [shareServiceIds, setShareServiceIds] = useState<string[]>([])
  const [sharedEnvDraft, setSharedEnvDraft] = useState('')
  const [savingEnv, setSavingEnv] = useState(false)

  // Create Service form
  const [createOpen, setCreateOpen] = useState(false)
  const [svcName, setSvcName] = useState('')
  const [svcType, setSvcType] = useState<'app' | 'compose'>('app')
  const [sourceType, setSourceType] = useState<'image' | 'git' | 'raw_compose' | 'git_compose'>('image')
  const [nodeId, setNodeId] = useState('')
  const [image, setImage] = useState('nginx:alpine')
  const [registryId, setRegistryId] = useState('auto')
  const [gitUrl, setGitUrl] = useState('')
  const [gitBranch, setGitBranch] = useState('main')
  const [gitToken, setGitToken] = useState('')
  const [gitSSHKey, setGitSSHKey] = useState('')
  const [buildPack, setBuildPack] = useState<'auto' | 'dockerfile' | 'nixpacks'>('auto')
  const [dockerfilePath, setDockerfilePath] = useState('Dockerfile')
  const [composePath, setComposePath] = useState('docker-compose.yml')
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
      const envList = res.environments ?? []
      setEnvironments(envList)
      setActiveEnvId((prev) => {
        if (prev === '__all__') return envList[0]?.id ?? '__all__'
        if (envList.some((e) => e.id === prev)) return prev
        return envList[0]?.id ?? '__all__'
      })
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
    setActiveEnvId('__all__')
    load()
  }, [id])

  const currentEnv = useMemo(() => {
    if (activeEnvId === '__all__') return environments[0] ?? null
    return environments.find((e) => e.id === activeEnvId) ?? environments[0] ?? null
  }, [environments, activeEnvId])

  useEffect(() => {
    setSharedEnvDraft(currentEnv?.shared_env ?? '')
  }, [currentEnv?.id, currentEnv?.shared_env])

  useEffect(() => {
    if (!createOpen && !dbOpen) return
    api.listNodes().then((nodeList) => {
      setNodes(nodeList)
      setNodeId((prev) => (prev && nodeList.some((n) => n.id === prev) ? prev : pickLowestLoadNode(nodeList)?.id ?? ''))
    }).catch(() => {})
  }, [createOpen, dbOpen])

  const visibleServices = useMemo(() => {
    if (activeEnvId === '__all__' || environments.length <= 1) return services
    return services.filter((sv) => sv.environment_id === activeEnvId)
  }, [services, activeEnvId, environments.length])

  const envNameById = useMemo(() => {
    const m = new Map<string, string>()
    environments.forEach((e) => m.set(e.id, e.name))
    return m
  }, [environments])

  const targetEnvIdForNew = activeEnvId === '__all__' ? (environments[0]?.id ?? '') : activeEnvId

  const openCreateEnv = () => {
    setEditingEnv(null)
    setEnvNameInput('')
    setCloneFromEnvId(currentEnv?.id ?? '__none__')
    setCloneServicesFlag(false)
    setConfirmHostBinds(false)
    setConfirmSharedConfig(false)
    setShareServiceIds([])
    setEnvModalOpen(true)
  }

  const openEditEnv = (env: Environment) => {
    setEditingEnv(env)
    setEnvNameInput(env.name)
    setShareServiceIds(env.shared_service_ids ?? [])
    setEnvModalOpen(true)
  }

  const handleSaveEnvModal = async (e: React.FormEvent) => {
    e.preventDefault()
    if (!envNameInput.trim()) return
    setSavingEnv(true)
    try {
      if (editingEnv) {
        const changed = JSON.stringify([...shareServiceIds].sort()) !== JSON.stringify([...(editingEnv.shared_service_ids ?? [])].sort())
        if (changed && shareServiceIds.length && !window.confirm(lang === 'zh' ? '确认开启所选跨环境服务共享？这会允许读取对应连接配置。' : 'Enable selected cross-environment service configuration references?')) return
        await api.updateEnvironment(id, editingEnv.id, { name: envNameInput.trim(), ...(changed ? {shared_service_ids: shareServiceIds, confirm_service_sharing: true} : {}) })
        toast.success(lang === 'zh' ? '环境名称已更新' : 'Environment renamed')
      } else {
        const res = await api.createEnvironment(id, {
          name: envNameInput.trim(),
          clone_from_env_id: cloneFromEnvId === '__none__' ? '' : cloneFromEnvId,
          clone_services: cloneServicesFlag,
          confirm_host_binds: confirmHostBinds,
          confirm_shared_config: confirmSharedConfig,
        })
        toast.success(
          res.cloned_services > 0
            ? lang === 'zh'
              ? `环境「${res.environment.name}」已创建，并克隆了 ${res.cloned_services} 个服务`
              : `Environment "${res.environment.name}" created with ${res.cloned_services} cloned services`
            : lang === 'zh'
              ? `环境「${res.environment.name}」已创建`
              : `Environment "${res.environment.name}" created`,
        )
        setActiveEnvId(res.environment.id)
      }
      setEnvModalOpen(false)
      await load()
    } catch (err: any) {
      toast.error(err?.message || 'Failed')
    } finally {
      setSavingEnv(false)
    }
  }

  const handleDeleteEnv = async (env: Environment) => {
    if (!window.confirm(lang === 'zh' ? `确认删除环境「${env.name}」？` : `Delete environment "${env.name}"?`)) return
    try {
      await api.deleteEnvironment(id, env.id)
      toast.success(lang === 'zh' ? '环境已删除' : 'Environment deleted')
      setActiveEnvId('__all__')
      await load()
    } catch (err: any) {
      toast.error(err?.message || 'Delete failed')
    }
  }

  const handleSaveSharedEnv = async () => {
    if (!currentEnv) return
    setSavingEnv(true)
    try {
      await api.updateEnvironment(id, currentEnv.id, { shared_env: sharedEnvDraft })
      toast.success(lang === 'zh' ? `环境「${currentEnv.name}」共享变量已保存（重新部署服务生效）` : 'Shared .env saved')
      await load()
    } catch (err: any) {
      toast.error(err?.message || 'Save failed')
    } finally {
      setSavingEnv(false)
    }
  }

  const handleCreateService = async (e: React.FormEvent) => {
    e.preventDefault()
    setSubmitting(true)
    try {
      const created = await api.createService(id, {
        name: svcName,
        environment_id: targetEnvIdForNew || undefined,
        type: svcType,
        source_type: sourceType,
        node_id: nodeId,
        registry_id: svcType === 'app' && sourceType === 'image' && registryId !== 'auto' ? registryId : '',
        image: sourceType === 'image' ? image : '',
        git_url: sourceType === 'git' || sourceType === 'git_compose' ? gitUrl : '',
        git_branch: gitBranch,
        git_token: gitToken || undefined,
        git_ssh_key: gitSSHKey || undefined,
        build_pack: sourceType === 'git' ? buildPack : undefined,
        dockerfile_path: sourceType === 'git' ? dockerfilePath : undefined,
        compose_yaml: sourceType === 'raw_compose' ? composeYaml : '',
        compose_path: sourceType === 'git_compose' ? composePath : '',
        env_vars: envVars,
        mem_limit_mb: Number(memLimitMB) || 0,
      })
      toast.success(lang === 'zh' ? `服务「${created.name}」已创建` : `Service "${created.name}" created`)
      setCreateOpen(false)
      setSvcName('')
      setGitToken('')
      setGitSSHKey('')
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
        environment_id: targetEnvIdForNew || undefined,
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

  const copyRef = (ref: string) => {
    navigator.clipboard.writeText(ref)
    toast.success(lang === 'zh' ? `已复制 ${ref}` : `Copied ${ref}`)
  }

  if (!project) {
    return <div className="py-12 text-center text-xs text-muted-foreground font-mono">{t('common.loading')}</div>
  }

  return (
    <div className="space-y-5">
      <div className="flex flex-wrap items-center justify-between gap-4">
        <div className="space-y-1">
          <Link to="/projects" className="inline-flex items-center gap-1.5 text-xs text-muted-foreground hover:text-foreground">
            <ArrowLeft className="h-3.5 w-3.5" /> {t('projects.back')}
          </Link>
          <div className="flex items-center gap-2.5">
            <h1 className="text-xl font-semibold tracking-tight">{project.name}</h1>
            {currentEnv && <Badge variant="outline" className="font-mono text-[10px]">{currentEnv.name}</Badge>}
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
                    ? `将在环境「${currentEnv?.name ?? 'production'}」下自动配置官方镜像、强密码、持久卷与定时 S3 备份。`
                    : `Provisions a managed database inside "${currentEnv?.name ?? 'production'}".`}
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
                    <NodeSelect nodes={nodes} value={nodeId} onValueChange={setNodeId} placeholder={t('project.selectServer')} />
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
            <DialogContent className="max-w-xl max-h-[88vh] overflow-y-auto">
              <DialogHeader>
                <DialogTitle>{t('project.deployTitle')}</DialogTitle>
                <DialogDescription>
                  {lang === 'zh'
                    ? `目标环境：${currentEnv?.name ?? 'production'}。支持 Docker 镜像、Git 源码（含零 Dockerfile 自动构建）、Compose YAML 或 Git Compose 仓库。`
                    : `Target environment: ${currentEnv?.name ?? 'production'}.`}
                </DialogDescription>
              </DialogHeader>
              <form onSubmit={handleCreateService} className="space-y-4">
                <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                  <div className="space-y-1.5">
                    <Label>{t('project.svcName')}</Label>
                    <Input placeholder="api-gateway" value={svcName} onChange={(e) => setSvcName(e.target.value)} required />
                  </div>
                  <div className="space-y-1.5">
                    <Label>{t('project.targetServer')}</Label>
                    <NodeSelect nodes={nodes} value={nodeId} onValueChange={setNodeId} placeholder={t('project.selectServer')} />
                  </div>
                </div>

                <div className="grid grid-cols-2 gap-2 sm:grid-cols-4">
                  {[
                    { label: t('project.typeImage'), t: 'app' as const, s: 'image' as const, icon: Box },
                    { label: lang === 'zh' ? 'Git 应用构建' : 'Git App', t: 'app' as const, s: 'git' as const, icon: GitBranch },
                    { label: lang === 'zh' ? 'Compose YAML' : 'Compose YAML', t: 'compose' as const, s: 'raw_compose' as const, icon: Layers },
                    { label: lang === 'zh' ? 'Git Compose' : 'Git Compose', t: 'compose' as const, s: 'git_compose' as const, icon: GitBranch },
                  ].map((opt) => {
                    const active = svcType === opt.t && sourceType === opt.s
                    return (
                      <button
                        type="button"
                        key={opt.s}
                        onClick={() => {
                          setSvcType(opt.t)
                          setSourceType(opt.s)
                        }}
                        className={`flex flex-col items-center gap-1.5 rounded-lg border p-2.5 text-xs font-medium transition-all cursor-pointer ${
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

                {(sourceType === 'git' || sourceType === 'git_compose') && (
                  <div className="space-y-3 rounded-lg border border-border/70 bg-secondary/20 p-3">
                    <div className="grid grid-cols-1 gap-3 sm:grid-cols-3">
                      <div className="space-y-1.5 sm:col-span-2">
                        <Label>{t('project.gitUrl')}</Label>
                        <Input className="font-mono" placeholder="https://github.com/org/repo.git 或 git@github.com:org/repo.git" value={gitUrl} onChange={(e) => setGitUrl(e.target.value)} required />
                      </div>
                      <div className="space-y-1.5">
                        <Label>{t('project.gitBranch')}</Label>
                        <Input className="font-mono" value={gitBranch} onChange={(e) => setGitBranch(e.target.value)} />
                      </div>
                    </div>
                    {sourceType === 'git' ? (
                      <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                        <div className="space-y-1.5">
                          <Label>{lang === 'zh' ? '构建方式' : 'Build Pack'}</Label>
                          <Select value={buildPack} onValueChange={(v) => setBuildPack(v as any)}>
                            <SelectTrigger><SelectValue /></SelectTrigger>
                            <SelectContent>
                              <SelectItem value="auto">{lang === 'zh' ? '自动（优先 Dockerfile，缺失时自动识别框架）' : 'Auto (Dockerfile or Auto-Detect)'}</SelectItem>
                              <SelectItem value="dockerfile">Dockerfile</SelectItem>
                              <SelectItem value="nixpacks">{lang === 'zh' ? '零配置 Buildpack / Nixpacks' : 'Nixpacks / Zero-Config'}</SelectItem>
                            </SelectContent>
                          </Select>
                        </div>
                        <div className="space-y-1.5">
                          <Label>{t('project.dockerfilePath')}</Label>
                          <Input className="font-mono" value={dockerfilePath} onChange={(e) => setDockerfilePath(e.target.value)} />
                        </div>
                      </div>
                    ) : (
                      <div className="space-y-1.5">
                        <Label>{lang === 'zh' ? '仓库内 Compose 文件路径' : 'Compose File Path in Repo'}</Label>
                        <Input className="font-mono" placeholder="docker-compose.yml 或 deploy/docker-compose.prod.yml" value={composePath} onChange={(e) => setComposePath(e.target.value)} />
                      </div>
                    )}
                    <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                      <div className="space-y-1.5">
                        <Label>{lang === 'zh' ? 'HTTPS Access Token（私有库可选）' : 'HTTPS Token (optional)'}</Label>
                        <Input type="password" className="font-mono" placeholder="ghp_..." value={gitToken} onChange={(e) => setGitToken(e.target.value)} />
                      </div>
                      <div className="space-y-1.5">
                        <Label>{lang === 'zh' ? 'SSH Deploy Key 私钥（可选）' : 'SSH Deploy Key (optional)'}</Label>
                        <Textarea className="font-mono text-[11px] min-h-[38px]" placeholder="-----BEGIN OPENSSH PRIVATE KEY-----" value={gitSSHKey} onChange={(e) => setGitSSHKey(e.target.value)} />
                      </div>
                    </div>
                  </div>
                )}

                {sourceType === 'raw_compose' && (
                  <div className="space-y-1.5">
                    <Label>{t('project.composeYaml')}</Label>
                    <Textarea className="font-mono text-xs min-h-[150px]" value={composeYaml} onChange={(e) => setComposeYaml(e.target.value)} required />
                  </div>
                )}

                <div className="grid grid-cols-1 gap-3 sm:grid-cols-3">
                  <div className="space-y-1.5 sm:col-span-2">
                    <Label>{t('project.envVars')}</Label>
                    <Textarea className="font-mono text-xs min-h-[72px]" placeholder={"NODE_ENV=production\nDATABASE_URL=${{postgres.DATABASE_URL}}"} value={envVars} onChange={(e) => setEnvVars(e.target.value)} />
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

      {/* Multi-Environment Switcher Bar */}
      <div className="flex flex-wrap items-center justify-between gap-2 rounded-xl border border-border bg-card/70 px-3 py-2">
        <div className="flex flex-wrap items-center gap-1.5">
          <span className="text-[11px] font-medium text-muted-foreground mr-1">{lang === 'zh' ? '环境:' : 'Env:'}</span>
          {environments.length > 1 && (
            <button
              type="button"
              onClick={() => setActiveEnvId('__all__')}
              className={`rounded-md px-2.5 py-1 text-xs font-medium transition cursor-pointer ${
                activeEnvId === '__all__' ? 'bg-primary text-primary-foreground' : 'text-muted-foreground hover:bg-muted'
              }`}
            >
              {lang === 'zh' ? `全部 (${services.length})` : `All (${services.length})`}
            </button>
          )}
          {environments.map((env) => {
            const count = services.filter((s) => s.environment_id === env.id).length
            const active = activeEnvId === env.id
            return (
              <div key={env.id} className="inline-flex items-center">
                <button
                  type="button"
                  onClick={() => setActiveEnvId(env.id)}
                  className={`rounded-md px-2.5 py-1 text-xs font-mono font-medium transition cursor-pointer ${
                    active ? 'bg-primary text-primary-foreground' : 'text-muted-foreground hover:bg-muted'
                  }`}
                >
                  {env.name} <span className="opacity-70">({count})</span>
                </button>
              </div>
            )
          })}
        </div>
        <div className="flex items-center gap-1.5">
          {currentEnv && (
            <>
              <Button variant="ghost" size="sm" className="h-7 px-2 text-xs" onClick={() => openEditEnv(currentEnv)}>
                <Edit3 className="h-3 w-3" /> {lang === 'zh' ? '重命名' : 'Rename'}
              </Button>
              {environments.length > 1 && (
                <Button variant="ghost" size="sm" className="h-7 px-2 text-xs text-rose-400" onClick={() => handleDeleteEnv(currentEnv)}>
                  <Trash2 className="h-3 w-3" />
                </Button>
              )}
            </>
          )}
          <Button variant="outline" size="sm" className="h-7 px-2.5 text-xs" onClick={openCreateEnv}>
            <Plus className="h-3 w-3" /> {lang === 'zh' ? '新建 / 克隆环境' : 'New / Clone Env'}
          </Button>
        </div>
      </div>

      <Tabs defaultValue="services">
        <TabsList className="w-full flex-wrap sm:w-auto">
          <TabsTrigger value="services">
            <Box className="h-3.5 w-3.5" /> {t('project.tabServices')} ({visibleServices.length})
          </TabsTrigger>
          <TabsTrigger value="shared-env">
            <KeyRound className="h-3.5 w-3.5 text-amber-400" /> {lang === 'zh' ? '共享变量与引用' : 'Shared .env & Refs'}
          </TabsTrigger>
          <TabsTrigger value="configmaps">
            <FileKey2 className="h-3.5 w-3.5 text-sky-400" /> {lang === 'zh' ? '配置中心' : 'ConfigMaps'}
          </TabsTrigger>
          <TabsTrigger value="cron">
            <Clock className="h-3.5 w-3.5 text-sky-400" /> {lang === 'zh' ? '定时任务' : 'Cron Jobs'}
          </TabsTrigger>
          <TabsTrigger value="members">
            <Users className="h-3.5 w-3.5" /> {t('project.tabMembers')} ({members.length})
          </TabsTrigger>
        </TabsList>

        <TabsContent value="services">
          {visibleServices.length === 0 ? (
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
              {visibleServices.map((sv) => (
                <Link key={sv.id} to={`/services/${sv.id}`} className="group block">
                  <Card className="h-full transition-all hover:border-foreground/25">
                    <CardHeader className="pb-3">
                      <div className="flex items-start justify-between gap-2">
                        <div className="min-w-0">
                          <div className="flex items-center gap-2">
                            <StatusDot status={sv.status} />
                            <CardTitle className="truncate">{sv.name}</CardTitle>
                          </div>
                          <div className="flex flex-wrap items-center gap-1.5 mt-1.5 text-[11px] font-mono text-muted-foreground">
                            <Badge variant="outline" className="text-[10px]">{sv.type}</Badge>
                            {environments.length > 1 && envNameById.get(sv.environment_id) && (
                              <Badge variant="secondary" className="text-[10px]">{envNameById.get(sv.environment_id)}</Badge>
                            )}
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
                        {sv.source_type === 'git_compose'
                          ? `${sv.git_url} (${sv.compose_path || 'docker-compose.yml'})`
                          : sv.type === 'compose'
                            ? 'docker-compose.yml'
                            : sv.source_type === 'git'
                              ? sv.git_url
                              : sv.image}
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

        <TabsContent value="shared-env">
          <div className="grid grid-cols-1 gap-4 lg:grid-cols-3">
            <Card className="lg:col-span-2">
              <CardHeader className="flex flex-row items-center justify-between gap-2">
                <div>
                  <CardTitle>
                    {lang === 'zh'
                      ? `环境「${currentEnv?.name ?? 'production'}」共享环境变量 (.env)`
                      : `Shared .env for "${currentEnv?.name ?? 'production'}"`}
                  </CardTitle>
                  <CardDescription>
                    {lang === 'zh'
                      ? '部署该环境下的任意服务时自动合并注入（服务自身同名变量优先覆盖），支持 ${{服务名.KEY}} 语法。'
                      : 'Automatically merged into every service in this environment at deploy time (service variables override shared ones).'}
                  </CardDescription>
                </div>
                <Button size="sm" disabled={savingEnv || !currentEnv} onClick={handleSaveSharedEnv}>
                  <Save className="h-3.5 w-3.5" /> {lang === 'zh' ? '保存共享变量' : 'Save Shared .env'}
                </Button>
              </CardHeader>
              <CardContent>
                <Textarea
                  className="font-mono text-xs min-h-[240px]"
                  placeholder={"APP_ENV=production\nLOG_LEVEL=info\nREDIS_URL=${{redis.DATABASE_URL}}"}
                  value={sharedEnvDraft}
                  onChange={(e) => setSharedEnvDraft(e.target.value)}
                />
              </CardContent>
            </Card>

            <Card>
              <CardHeader>
                <CardTitle>{lang === 'zh' ? '跨服务变量引用速查' : 'Cross-Service References'}</CardTitle>
                <CardDescription>
                  {lang === 'zh'
                    ? '点击即可复制引用占位符，在部署时自动解析为同环境服务的连接地址或变量值。'
                    : 'Click to copy variable references resolved automatically during deployment.'}
                </CardDescription>
              </CardHeader>
              <CardContent className="space-y-2.5 max-h-[300px] overflow-y-auto">
                {visibleServices.length === 0 ? (
                  <div className="py-6 text-center text-xs text-muted-foreground">
                    {lang === 'zh' ? '当前环境暂无可引用的服务' : 'No services in this environment yet'}
                  </div>
                ) : (
                  visibleServices.map((sv) => {
                    const refs =
                      sv.type === 'database'
                        ? [
                            `\${{${sv.name}.DATABASE_URL}}`,
                            `\${{${sv.name}.HOST}}`,
                            `\${{${sv.name}.PORT}}`,
                            `\${{${sv.name}.DB_PASSWORD}}`,
                          ]
                        : [`\${{${sv.name}.HOST}}`, `\${{${sv.name}.PORT}}`]
                    return (
                      <div key={sv.id} className="rounded-lg border border-border/70 p-2.5 space-y-1.5">
                        <div className="flex items-center justify-between text-xs font-medium">
                          <span>{sv.name}</span>
                          <Badge variant="outline" className="text-[10px]">{sv.db_engine || sv.type}</Badge>
                        </div>
                        <div className="flex flex-wrap gap-1.5">
                          {refs.map((ref) => (
                            <button
                              key={ref}
                              type="button"
                              onClick={() => copyRef(ref)}
                              className="inline-flex items-center gap-1 rounded bg-secondary px-1.5 py-0.5 font-mono text-[10px] text-sky-400 hover:bg-secondary/80 cursor-pointer"
                            >
                              <Copy className="h-2.5 w-2.5" /> {ref}
                            </button>
                          ))}
                        </div>
                      </div>
                    )
                  })
                )}
              </CardContent>
            </Card>
          </div>
        </TabsContent>

        <TabsContent value="configmaps">
          <ConfigMapsPanel
            projectId={project.id}
            projectName={project.name}
            environments={environments}
            activeEnvId={activeEnvId}
          />
        </TabsContent>

        <TabsContent value="cron">
          <ServiceCronJobsPanel projectId={project.id} services={services} />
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

      {/* Environment Create / Clone / Rename Dialog */}
      <Dialog open={envModalOpen} onOpenChange={setEnvModalOpen}>
        <DialogContent className="max-w-md">
          <DialogHeader>
            <DialogTitle>
              {editingEnv
                ? lang === 'zh' ? '重命名环境' : 'Rename Environment'
                : lang === 'zh' ? '新建 / 克隆环境' : 'New / Clone Environment'}
            </DialogTitle>
            <DialogDescription>
              {lang === 'zh'
                ? '使用 dev / staging / prod 等多环境隔离服务配置与共享变量。'
                : 'Isolate service definitions and shared .env across dev, staging, and prod.'}
            </DialogDescription>
          </DialogHeader>
          <form onSubmit={handleSaveEnvModal} className="space-y-3.5">
            <div className="space-y-1.5">
              <Label>{lang === 'zh' ? '环境名称' : 'Environment Name'}</Label>
              <Input className="font-mono" placeholder="staging / dev / preview" value={envNameInput} onChange={(e) => setEnvNameInput(e.target.value)} required />
            </div>
            {editingEnv && <div className="space-y-2">
              <Label>{lang === 'zh' ? '显式跨环境服务共享' : 'Explicit cross-environment service sharing'}</Label>
              <p className="text-xs text-muted-foreground">{lang === 'zh' ? '默认禁用；仅同项目、同节点的选定服务可被引用。' : 'Off by default; only selected same-project, same-node services can be referenced.'}</p>
              <div className="max-h-40 overflow-auto space-y-2">
              {services.filter(s => s.environment_id !== editingEnv.id).map(s => <label className="flex gap-2 text-xs items-start" key={s.id}>
                <input type="checkbox" checked={shareServiceIds.includes(s.id)} onChange={e => setShareServiceIds(prev => e.target.checked ? [...prev,s.id] : prev.filter(id=>id!==s.id))} />
                <span>{envNameById.get(s.environment_id)}/{s.name}<br/><code>{'${{cross.' + s.id + '.HOST}}'}</code></span>
              </label>)}
              </div>
            </div>}
            {!editingEnv && environments.length > 0 && (
              <>
                <div className="space-y-1.5">
                  <Label>{lang === 'zh' ? '从已有环境复制配置（可选）' : 'Clone From Environment (optional)'}</Label>
                  <Select value={cloneFromEnvId} onValueChange={setCloneFromEnvId}>
                    <SelectTrigger><SelectValue /></SelectTrigger>
                    <SelectContent>
                      <SelectItem value="__none__">{lang === 'zh' ? '空白环境' : 'Empty Environment'}</SelectItem>
                      {environments.map((env) => (
                        <SelectItem key={env.id} value={env.id}>{env.name}</SelectItem>
                      ))}
                    </SelectContent>
                  </Select>
                </div>
                {cloneFromEnvId !== '__none__' && (
                  <div className="flex items-center justify-between rounded-md border border-border px-3 py-2">
                    <div className="text-xs">
                      <div className="font-medium">{lang === 'zh' ? '同时克隆源环境下的所有服务定义' : 'Clone all service definitions'}</div>
                      <div className="text-[11px] text-muted-foreground">{lang === 'zh' ? '克隆后服务处于待部署状态，不会影响源环境运行' : 'Cloned services use fresh volumes/DB passwords; fill values before deploying'}</div>
                    </div>
                    <Switch checked={cloneServicesFlag} onCheckedChange={setCloneServicesFlag} />
                    {cloneServicesFlag && <label className="flex gap-2 text-xs"><input type="checkbox" checked={confirmHostBinds} onChange={e=>setConfirmHostBinds(e.target.checked)} />{lang === 'zh' ? '明确允许复用宿主机绑定路径' : 'Explicitly allow reuse of host bind paths'}</label>}
                    {cloneServicesFlag && <label className="flex gap-2 text-xs"><input type="checkbox" checked={confirmSharedConfig} onChange={e=>setConfirmSharedConfig(e.target.checked)} />{lang === 'zh' ? '显式复用项目/全局配置引用' : 'Explicitly retain shared project/global config references'}</label>}
                  </div>
                )}
              </>
            )}
            <DialogFooter>
              <Button type="submit" disabled={savingEnv}>{lang === 'zh' ? '确定' : 'Save'}</Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>
    </div>
  )
}
