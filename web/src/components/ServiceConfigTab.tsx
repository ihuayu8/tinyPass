import React, { useEffect, useMemo, useState } from 'react'
import { Link } from 'react-router-dom'
import { toast } from 'sonner'
import {
  AlertTriangle,
  Box,
  CheckCircle2,
  Code2,
  Copy,
  Cpu,
  Eye,
  EyeOff,
  FileCode,
  FileKey2,
  HardDrive,
  HeartPulse,
  KeyRound,
  Plus,
  RefreshCw,
  Rocket,
  Save,
  Sliders,
  Tag,
  Trash2,
  Webhook,
} from 'lucide-react'
import {
  api,
  type ConfigMapItem,
  type FileMount,
  type NodeItem,
  type Registry,
  type Service,
  type ServiceConfigRef,
  type ServiceSwarmContext,
  type SwarmConfig,
  type VolumeMount,
} from '@/lib/api'
import { useI18n } from '@/lib/i18n'
import { Badge, Button, Card, CardContent, CardDescription, CardHeader, CardTitle, Input, Label, Switch, Textarea } from '@/components/ui/primitives'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/overlays'
import { NodeSelect } from '@/components/NodeSelect'
import { SwarmSchedulingPanel } from '@/components/SwarmSchedulingPanel'

interface EnvRow {
  key: string
  value: string
}

function parseEnvToRows(raw: string): EnvRow[] {
  const rows: EnvRow[] = []
  for (const line of raw.split('\n')) {
    const trimmed = line.trim()
    if (!trimmed || trimmed.startsWith('#')) continue
    const idx = trimmed.indexOf('=')
    if (idx > 0) {
      rows.push({ key: trimmed.slice(0, idx).trim(), value: trimmed.slice(idx + 1) })
    }
  }
  return rows
}

function rowsToEnvText(rows: EnvRow[]): string {
  return rows
    .filter((r) => r.key.trim() !== '')
    .map((r) => `${r.key.trim()}=${r.value}`)
    .join('\n')
}

interface ServiceConfigTabProps {
  svc: Service
  registries: Registry[]
  nodes: NodeItem[]
  initialSection?: SectionKey
  initialSectionNonce?: number
  onReload: () => Promise<void>
  onDeploy: () => Promise<void>
}

export type SectionKey = 'general' | 'env' | 'configmaps' | 'mounts' | 'swarm' | 'health' | 'advanced'

export function ServiceConfigTab({ svc, registries, nodes, initialSection, initialSectionNonce, onReload, onDeploy }: ServiceConfigTabProps) {
  const { lang, t } = useI18n()
  const [section, setSection] = useState<SectionKey>(initialSection || 'general')
  const [saving, setSaving] = useState(false)

  useEffect(() => {
    if (initialSection && (initialSectionNonce ?? 0) > 0) {
      setSection(initialSection)
    }
  }, [initialSection, initialSectionNonce])

  // General & Source
  const [name, setName] = useState(svc.name)
  const [nodeId, setNodeId] = useState(svc.node_id)
  const [sourceType, setSourceType] = useState(svc.source_type)
  const [image, setImage] = useState(svc.image)
  const [registryId, setRegistryId] = useState(svc.registry_id || 'none')
  const [gitUrl, setGitUrl] = useState(svc.git_url)
  const [gitBranch, setGitBranch] = useState(svc.git_branch || 'main')
  const [gitToken, setGitToken] = useState('')
  const [gitSSHKey, setGitSSHKey] = useState('')
  const [buildPack, setBuildPack] = useState<'auto' | 'dockerfile' | 'nixpacks'>((svc.build_pack as any) || 'auto')
  const [buildArgs, setBuildArgs] = useState(svc.build_args || '')
  const [dockerfilePath, setDockerfilePath] = useState(svc.dockerfile_path || 'Dockerfile')
  const [buildContext, setBuildContext] = useState(svc.build_context || '.')
  const [composeYaml, setComposeYaml] = useState(svc.compose_yaml)
  const [composePath, setComposePath] = useState(svc.compose_path || 'docker-compose.yml')
  const [command, setCommand] = useState(svc.command || '')
  const [workdir, setWorkdir] = useState(svc.workdir || '')

  // Env Vars (Dual KV / Raw .env mode)
  const [envMode, setEnvMode] = useState<'kv' | 'raw'>('kv')
  const [envRows, setEnvRows] = useState<EnvRow[]>(() => parseEnvToRows(svc.env_vars || ''))
  const [envRaw, setEnvRaw] = useState(svc.env_vars || '')
  const [revealEnv, setRevealEnv] = useState(false)

  // Volumes & File Mounts
  const [volumes, setVolumes] = useState<VolumeMount[]>(svc.volumes ?? [])
  const [volType, setVolType] = useState<'volume' | 'bind'>('volume')
  const [volSource, setVolSource] = useState('')
  const [volTarget, setVolTarget] = useState('')
  const [volReadOnly, setVolReadOnly] = useState(false)

  const [fileMounts, setFileMounts] = useState<FileMount[]>(svc.file_mounts ?? [])
  const [newFilePath, setNewFilePath] = useState('')
  const [newFileContent, setNewFileContent] = useState('')

  // ConfigMap / Secret Bindings
  const [availableCMs, setAvailableCMs] = useState<ConfigMapItem[]>([])
  const [configRefs, setConfigRefs] = useState<ServiceConfigRef[]>([])
  const [configRefsDirty, setConfigRefsDirty] = useState(false)
  const [cmLoading, setCmLoading] = useState(false)
  const [newRefCMId, setNewRefCMId] = useState('')
  const [newRefMountType, setNewRefMountType] = useState<'file' | 'env_from' | 'build_secret'>('file')
  const [newRefSubKey, setNewRefSubKey] = useState('__all__')
  const [newRefMountPath, setNewRefMountPath] = useState('/etc/app/config')
  const [newRefFileMode, setNewRefFileMode] = useState('0644')
  const [newRefEnvPrefix, setNewRefEnvPrefix] = useState('')
  const [newRefSubService, setNewRefSubService] = useState('')
  const [newRefPinnedVer, setNewRefPinnedVer] = useState('0')
  const [newRefAutoReload, setNewRefAutoReload] = useState(false)

  // Swarm, Scheduling, Replicas, Resources & Restart
  const [replicas, setReplicas] = useState(String(svc.replicas || 1))
  const [updateOrder, setUpdateOrder] = useState<'start-first' | 'stop-first'>(svc.update_order || 'start-first')
  const [restartPolicy, setRestartPolicy] = useState(svc.restart_policy || 'any')
  const [cpuLimit, setCpuLimit] = useState(String(svc.cpu_limit || 0))
  const [cpuRes, setCpuRes] = useState(String(svc.cpu_reservation || 0))
  const [memLimit, setMemLimit] = useState(String(svc.mem_limit_mb || 0))
  const [memRes, setMemRes] = useState(String(svc.mem_reservation_mb || 0))
  const [swarmConfig, setSwarmConfig] = useState<SwarmConfig>(() => ({ ...(svc.swarm_config ?? {}) }))
  const [swarmCtx, setSwarmCtx] = useState<ServiceSwarmContext | null>(null)
  const [swarmLoading, setSwarmLoading] = useState(false)

  // Healthcheck & Zero-Downtime
  const [zeroDowntime, setZeroDowntime] = useState(svc.zero_downtime)
  const [healthPath, setHealthPath] = useState(svc.healthcheck_path || '')
  const [healthPort, setHealthPort] = useState(String(svc.healthcheck_port || 0))
  const [healthInterval, setHealthInterval] = useState(String(svc.healthcheck_interval || 30))

  // Advanced: Webhook + Custom Docker Labels
  const [autoDeploy, setAutoDeploy] = useState(svc.auto_deploy)
  const [webhookSecret, setWebhookSecret] = useState(svc.webhook_secret || '')
  const [labelRows, setLabelRows] = useState<{ key: string; value: string }[]>(() =>
    Object.entries(svc.custom_labels ?? {}).map(([k, v]) => ({ key: k, value: v })),
  )

  useEffect(() => {
    setName(svc.name)
    setNodeId(svc.node_id)
    setSourceType(svc.source_type)
    setImage(svc.image)
    setRegistryId(svc.registry_id || 'none')
    setGitUrl(svc.git_url)
    setGitBranch(svc.git_branch || 'main')
    setBuildPack((svc.build_pack as any) || 'auto')
    setBuildArgs(svc.build_args || '')
    setDockerfilePath(svc.dockerfile_path || 'Dockerfile')
    setBuildContext(svc.build_context || '.')
    setComposeYaml(svc.compose_yaml)
    setComposePath(svc.compose_path || 'docker-compose.yml')
    setCommand(svc.command || '')
    setWorkdir(svc.workdir || '')
    setEnvRaw(svc.env_vars || '')
    setEnvRows(parseEnvToRows(svc.env_vars || ''))
    setVolumes(svc.volumes ?? [])
    setFileMounts(svc.file_mounts ?? [])
    setReplicas(String(svc.replicas || 1))
    setUpdateOrder(svc.update_order || 'start-first')
    setRestartPolicy(svc.restart_policy || 'any')
    setCpuLimit(String(svc.cpu_limit || 0))
    setCpuRes(String(svc.cpu_reservation || 0))
    setMemLimit(String(svc.mem_limit_mb || 0))
    setMemRes(String(svc.mem_reservation_mb || 0))
    setSwarmConfig({ ...(svc.swarm_config ?? {}) })
    setZeroDowntime(svc.zero_downtime)
    setHealthPath(svc.healthcheck_path || '')
    setHealthPort(String(svc.healthcheck_port || 0))
    setHealthInterval(String(svc.healthcheck_interval || 30))
    setAutoDeploy(svc.auto_deploy)
    setWebhookSecret(svc.webhook_secret || '')
    setLabelRows(Object.entries(svc.custom_labels ?? {}).map(([k, v]) => ({ key: k, value: v })))
  }, [svc.id, svc.updated_at])

  const loadConfigMaps = async () => {
    setCmLoading(true)
    try {
      const [avail, bound] = await Promise.all([
        api.listConfigMaps({ service_id: svc.id }),
        api.listServiceConfigRefs(svc.id),
      ])
      setAvailableCMs(avail)
      setConfigRefs(bound)
      setConfigRefsDirty(false)
      if (!newRefCMId && avail.length > 0) {
        setNewRefCMId(avail[0].id)
      }
    } catch {
      // ignore if user has limited access
    } finally {
      setCmLoading(false)
    }
  }

  const loadSwarmContext = async (targetNodeId?: string) => {
    if (svc.type === 'compose') {
      setSwarmCtx(null)
      return
    }
    setSwarmLoading(true)
    try {
      const ctx = await api.getServiceSwarmNodes(svc.id, targetNodeId || nodeId)
      setSwarmCtx(ctx)
    } catch (err: any) {
      setSwarmCtx({
        swarm_active: false,
        control_available: false,
        node_id: targetNodeId || nodeId,
        node_name: svc.node_name || '',
        is_stateful: svc.type === 'database' || volumes.length > 0,
        deployed: !!svc.container_id,
        nodes: [],
        label_keys: [],
        label_values: {},
        error: err?.message || 'Failed to inspect Swarm nodes',
      })
    } finally {
      setSwarmLoading(false)
    }
  }

  useEffect(() => {
    loadConfigMaps()
  }, [svc.id, svc.updated_at])

  useEffect(() => {
    loadSwarmContext(nodeId)
  }, [svc.id, nodeId, svc.updated_at])

  const selectedCM = useMemo(
    () => availableCMs.find((c) => c.id === newRefCMId) ?? null,
    [availableCMs, newRefCMId],
  )

  const handleAddConfigRef = (e: React.FormEvent) => {
    e.preventDefault()
    if (!selectedCM) {
      toast.error(lang === 'zh' ? '请先选择一个配置项' : 'Select a ConfigMap or Secret')
      return
    }
    if (newRefMountType === 'file') {
      if (!newRefMountPath.trim() || !newRefMountPath.trim().startsWith('/')) {
        toast.error(lang === 'zh' ? '文件/目录挂载路径必须以 / 开头' : 'Mount path must start with /')
        return
      }
    }
    if(newRefMountType==='build_secret' && (selectedCM.kind!=='secret'||newRefSubKey==='__all__'||!/^[a-zA-Z0-9_.-]{1,64}$/.test(newRefMountPath.trim()))){toast.error('Select one Secret key and a valid BuildKit secret ID');return}
    const refItem: ServiceConfigRef = {
      config_map_id: selectedCM.id,
      config_map_name: selectedCM.name,
      config_map_kind: selectedCM.kind,
      config_map_scope: selectedCM.scope,
      current_version: selectedCM.current_version,
      mount_type: newRefMountType,
      sub_key: newRefMountType !== 'env_from' && newRefSubKey !== '__all__' ? newRefSubKey : '',
      mount_path: newRefMountType !== 'env_from' ? newRefMountPath.trim() : '',
      file_mode: newRefFileMode.trim() || (selectedCM.kind === 'secret' ? '0600' : '0644'),
      env_prefix: newRefMountType === 'env_from' ? newRefEnvPrefix.trim() : '',
      target_sub_service: svc.type === 'compose' ? newRefSubService.trim() : '',
      pinned_version: Math.max(0, Number(newRefPinnedVer) || 0),
      applied_version: 0,
      auto_reload: newRefAutoReload,
      needs_rollout: true,
    }
    setConfigRefs((prev) => [...prev, refItem])
    setConfigRefsDirty(true)
    setNewRefSubKey('__all__')
    setNewRefEnvPrefix('')
    setNewRefPinnedVer('0')
  }

  const handleSaveConfigRefsOnly = async () => {
    setSaving(true)
    try {
      const saved = await api.updateServiceConfigRefs(svc.id, configRefs)
      setConfigRefs(saved)
      setConfigRefsDirty(false)
      toast.success(lang === 'zh' ? '配置中心绑定已保存（部署后生效）' : 'ConfigMap bindings saved')
    } catch (err: any) {
      toast.error(err?.message || 'Save failed')
    } finally {
      setSaving(false)
    }
  }

  const switchEnvMode = (next: 'kv' | 'raw') => {
    if (next === envMode) return
    if (next === 'raw') {
      setEnvRaw(rowsToEnvText(envRows))
    } else {
      setEnvRows(parseEnvToRows(envRaw))
    }
    setEnvMode(next)
  }

  const handleAddVolume = (e: React.FormEvent) => {
    e.preventDefault()
    if (!volSource.trim() || !volTarget.trim()) {
      toast.error(lang === 'zh' ? '请填写源名称/宿主机路径和容器内挂载路径' : 'Fill both source and container target path')
      return
    }
    setVolumes((prev) => [
      ...prev,
      { type: volType, source: volSource.trim(), target: volTarget.trim(), read_only: volReadOnly },
    ])
    setVolSource('')
    setVolTarget('')
    setVolReadOnly(false)
  }

  const handleAddFileMount = (e: React.FormEvent) => {
    e.preventDefault()
    if (!newFilePath.trim()) {
      toast.error(lang === 'zh' ? '请输入容器内配置文件路径' : 'Enter container mount path')
      return
    }
    setFileMounts((prev) => [...prev, { mount_path: newFilePath.trim(), content: newFileContent }])
    setNewFilePath('')
    setNewFileContent('')
  }

  const handleRotateWebhook = async () => {
    try {
      await api.regenerateWebhook(svc.id)
      toast.success(lang === 'zh' ? 'Webhook 密钥已重置' : 'Webhook token rotated')
      await onReload()
    } catch (err: any) {
      toast.error(err?.message || 'Rotate failed')
    }
  }

  const handleSave = async (andDeploy: boolean) => {
    setSaving(true)
    try {
      const finalEnv = envMode === 'kv' ? rowsToEnvText(envRows) : envRaw
      const labelsMap: Record<string, string> = {}
      for (const row of labelRows) {
        if (row.key.trim()) labelsMap[row.key.trim()] = row.value
      }

      await api.updateService(svc.id, {
        name: name.trim() || svc.name,
        node_id: nodeId,
        registry_id: registryId === 'none' ? '' : registryId,
        source_type: sourceType,
        image,
        git_url: gitUrl,
        git_branch: gitBranch,
        git_token: gitToken || undefined,
        git_ssh_key: gitSSHKey || undefined,
        build_pack: buildPack,
        build_args: buildArgs,
        dockerfile_path: dockerfilePath,
        build_context: buildContext,
        compose_yaml: composeYaml,
        compose_path: composePath,
        command,
        workdir,
        env_vars: finalEnv,
        volumes,
        file_mounts: fileMounts,
        replicas: Math.max(0, Number(replicas) || 1),
        update_order: updateOrder,
        swarm_config: swarmConfig,
        restart_policy: restartPolicy,
        cpu_limit: Number(cpuLimit) || 0,
        cpu_reservation: Number(cpuRes) || 0,
        mem_limit_mb: Number(memLimit) || 0,
        mem_reservation_mb: Number(memRes) || 0,
        zero_downtime: zeroDowntime,
        healthcheck_path: healthPath,
        healthcheck_port: Number(healthPort) || 0,
        healthcheck_interval: Number(healthInterval) || 30,
        auto_deploy: autoDeploy,
        webhook_secret: webhookSecret || undefined,
        custom_labels: labelsMap,
      })

      if (configRefsDirty) {
        const savedRefs = await api.updateServiceConfigRefs(svc.id, configRefs)
        setConfigRefs(savedRefs)
        setConfigRefsDirty(false)
      }

      toast.success(
        andDeploy
          ? lang === 'zh' ? '配置已保存，正在触发 Docker Swarm 更新...' : 'Saved! Triggering Swarm rollout...'
          : lang === 'zh' ? '配置已保存（点击「部署」生效）' : 'Configuration saved',
      )
      setGitToken('')
      setGitSSHKey('')
      await onReload()
      if (andDeploy) {
        await onDeploy()
      }
    } catch (err: any) {
      toast.error(err?.message || 'Save failed')
    } finally {
      setSaving(false)
    }
  }

  const webhookURL = `${window.location.origin}/api/v1/webhooks/git/${svc.webhook_token}`

  const sections: { id: SectionKey; label: string; icon: React.ComponentType<{ className?: string }>; badge?: number }[] = [
    { id: 'general', label: lang === 'zh' ? '基础与源码构建' : 'General & Source', icon: Box },
    { id: 'env', label: lang === 'zh' ? '环境变量' : 'Environment', icon: KeyRound, badge: envMode === 'kv' ? envRows.length : parseEnvToRows(envRaw).length },
    { id: 'configmaps', label: lang === 'zh' ? '配置中心 (ConfigMap)' : 'ConfigMaps & Secrets', icon: FileKey2, badge: configRefs.length },
    { id: 'mounts', label: lang === 'zh' ? '数据卷与文件挂载' : 'Volumes & Mounts', icon: HardDrive, badge: volumes.length + fileMounts.length },
    {
      id: 'swarm',
      label: lang === 'zh' ? 'Swarm 调度与资源' : 'Swarm Scheduling & Resources',
      icon: Cpu,
      badge: (swarmConfig.constraints?.length ?? 0) + (swarmConfig.preferences?.length ?? 0),
    },
    { id: 'health', label: lang === 'zh' ? '健康检查与滚动更新' : 'Health & Rollout', icon: HeartPulse },
    { id: 'advanced', label: lang === 'zh' ? 'Webhook 与标签' : 'Webhooks & Labels', icon: Sliders, badge: labelRows.length },
  ]

  return (
    <div className="space-y-4">
      {/* Sticky Save Action Banner */}
      <div className="flex flex-wrap items-center justify-between gap-3 rounded-xl border border-border bg-card/85 px-4 py-3 backdrop-blur-sm">
        <div className="text-xs">
          <div className="font-medium">{lang === 'zh' ? '服务配置工作台' : 'Service Configuration Workbench'}</div>
          <div className="text-muted-foreground text-[11px]">
            {lang === 'zh'
              ? '所有环境变量、Git Token 与配置文件挂载内容均以 AES-256-GCM 加密存储，支持保存后直接滚动更新至 Docker Swarm。'
              : 'All secrets and file mounts are encrypted with AES-256-GCM and applied to Docker Swarm on deploy.'}
          </div>
        </div>
        <div className="flex w-full items-center gap-2 sm:w-auto">
          <Button size="sm" variant="outline" className="flex-1 sm:flex-none" disabled={saving} onClick={() => handleSave(false)}>
            <Save className="h-3.5 w-3.5" /> {lang === 'zh' ? '仅保存配置' : 'Save Only'}
          </Button>
          <Button size="sm" className="flex-1 sm:flex-none" disabled={saving} onClick={() => handleSave(true)}>
            <Rocket className="h-3.5 w-3.5" /> {lang === 'zh' ? '保存并立即部署' : 'Save & Deploy'}
          </Button>
        </div>
      </div>

      {/* Left Sub-Navigation + Main Configuration Area */}
      <div className="grid grid-cols-1 gap-5 lg:grid-cols-4">
        <div className="no-scrollbar -mx-4 flex gap-1.5 overflow-x-auto px-4 pb-1 sm:mx-0 sm:px-0 lg:block lg:space-y-1 lg:overflow-visible lg:pb-0">
          {sections.map((s) => {
            const Icon = s.icon
            const active = section === s.id
            return (
              <button
                key={s.id}
                type="button"
                onClick={() => setSection(s.id)}
                className={`flex shrink-0 items-center justify-between gap-2 whitespace-nowrap rounded-lg px-3 py-2.5 text-xs font-medium transition-all cursor-pointer lg:w-full ${
                  active
                    ? 'bg-accent text-foreground border border-border shadow-xs'
                    : 'text-muted-foreground hover:bg-accent/50 hover:text-foreground border border-transparent'
                }`}
              >
                <span className="flex items-center gap-2.5">
                  <Icon className="h-4 w-4 shrink-0 opacity-85" />
                  {s.label}
                </span>
                {typeof s.badge === 'number' && s.badge > 0 && (
                  <Badge variant="secondary" className="font-mono text-[10px] px-1.5 py-0 h-4">
                    {s.badge}
                  </Badge>
                )}
              </button>
            )
          })}
        </div>

        <div className="lg:col-span-3 space-y-4">
          {/* SECTION 1: GENERAL & SOURCE */}
          {section === 'general' && (
            <Card>
              <CardHeader>
                <CardTitle>{lang === 'zh' ? '基础信息、部署来源与启动命令' : 'General, Source & Startup Command'}</CardTitle>
                <CardDescription>
                  {lang === 'zh' ? '配置镜像来源或 Git 构建参数、调度服务器节点以及自定义启动命令。' : 'Configure source image/Git build, placement node, and custom command.'}
                </CardDescription>
              </CardHeader>
              <CardContent className="space-y-4">
                <div className="grid grid-cols-1 sm:grid-cols-2 gap-3.5">
                  <div className="space-y-1.5">
                    <Label>{lang === 'zh' ? '服务名称' : 'Service Name'}</Label>
                    <Input value={name} onChange={(e) => setName(e.target.value)} />
                  </div>
                  <div className="space-y-1.5">
                    <Label>{lang === 'zh' ? '目标服务器节点（集群控制点）' : 'Target Server / Swarm Manager'}</Label>
                    <NodeSelect
                      nodes={nodes}
                      value={nodeId}
                      onValueChange={setNodeId}
                      placeholder={lang === 'zh' ? '选择目标服务器' : 'Select target node'}
                      fallbackName={svc.node_name}
                    />
                    {svc.type !== 'compose' && swarmCtx && swarmCtx.nodes.length > 1 && (
                      <div className="flex flex-wrap items-center justify-between gap-1.5 rounded-md border border-sky-500/25 bg-sky-500/8 px-2.5 py-1.5 text-[11px] text-sky-300">
                        <span>
                          {lang === 'zh'
                            ? `当前集群共有 ${swarmCtx.nodes.length} 个 Swarm 节点，可指定调度到集群内任意节点。`
                            : `This Swarm cluster has ${swarmCtx.nodes.length} nodes; schedule onto any member node.`}
                        </span>
                        <button
                          type="button"
                          onClick={() => setSection('swarm')}
                          className="font-medium underline underline-offset-2 hover:text-sky-200 cursor-pointer shrink-0"
                        >
                          {lang === 'zh' ? '配置 Swarm 节点调度 →' : 'Configure Placement →'}
                        </button>
                      </div>
                    )}
                  </div>
                </div>

                {svc.type === 'app' && (
                  <div className="space-y-1.5">
                    <Label>{lang === 'zh' ? '部署来源类型' : 'Source Provider'}</Label>
                    <div className="grid grid-cols-2 gap-2 max-w-sm">
                      {(['image', 'git'] as const).map((st) => (
                        <button
                          type="button"
                          key={st}
                          onClick={() => setSourceType(st)}
                          className={`rounded-lg border py-2 text-xs font-medium cursor-pointer transition-colors ${
                            sourceType === st ? 'border-foreground bg-accent text-foreground' : 'border-border text-muted-foreground'
                          }`}
                        >
                          {st === 'image' ? (lang === 'zh' ? 'Docker 镜像' : 'Docker Image') : 'Git + Dockerfile'}
                        </button>
                      ))}
                    </div>
                  </div>
                )}

                {svc.type !== 'compose' && sourceType === 'image' && (
                  <div className="grid grid-cols-1 sm:grid-cols-2 gap-3.5">
                    <div className="space-y-1.5">
                      <Label>{t('project.imageRef')}</Label>
                      <Input className="font-mono" placeholder="nginx:alpine" value={image} onChange={(e) => setImage(e.target.value)} />
                    </div>
                    <div className="space-y-1.5">
                      <Label>{lang === 'zh' ? '私有镜像仓库鉴权' : 'Private Registry Auth'}</Label>
                      <Select value={registryId} onValueChange={setRegistryId}>
                        <SelectTrigger><SelectValue /></SelectTrigger>
                        <SelectContent>
                          <SelectItem value="none">
                            {lang === 'zh' ? '自动按镜像域名匹配（无匹配则匿名拉取）' : 'Auto-match by image host (public if unmatched)'}
                          </SelectItem>
                          {registries.map((r) => (
                            <SelectItem key={r.id} value={r.id}>{r.name} ({r.server_url})</SelectItem>
                          ))}
                        </SelectContent>
                      </Select>
                      <p className="text-[11px] text-muted-foreground">
                        {lang === 'zh'
                          ? '默认根据镜像域名（如 docker.cnb.cool、ghcr.io）自动匹配「镜像仓库」凭证并下发至 Swarm 全集群节点。'
                          : 'Matches configured registry credentials by image host automatically and distributes them to Swarm cluster nodes.'}
                      </p>
                    </div>
                  </div>
                )}

                {svc.type === 'app' && sourceType === 'git' && (
                  <div className="space-y-3.5 rounded-lg border border-border/70 bg-secondary/20 p-3.5">
                    <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
                      <div className="space-y-1.5">
                        <Label>{t('project.gitUrl')}</Label>
                        <Input className="font-mono" value={gitUrl} onChange={(e) => setGitUrl(e.target.value)} />
                      </div>
                      <div className="space-y-1.5">
                        <Label>{t('project.gitBranch')}</Label>
                        <Input className="font-mono" value={gitBranch} onChange={(e) => setGitBranch(e.target.value)} />
                      </div>
                    </div>
                    <div className="grid grid-cols-1 sm:grid-cols-3 gap-3">
                      <div className="space-y-1.5">
                        <Label>{lang === 'zh' ? '构建模式 (Build Pack)' : 'Build Pack'}</Label>
                        <Select value={buildPack} onValueChange={(v) => setBuildPack(v as any)}>
                          <SelectTrigger><SelectValue /></SelectTrigger>
                          <SelectContent>
                            <SelectItem value="auto">{lang === 'zh' ? '自动（优先 Dockerfile，缺失则自动识别）' : 'Auto (Dockerfile / Detect)'}</SelectItem>
                            <SelectItem value="dockerfile">Dockerfile</SelectItem>
                            <SelectItem value="nixpacks">{lang === 'zh' ? '零配置 Buildpack / Nixpacks' : 'Nixpacks / Zero-Config'}</SelectItem>
                          </SelectContent>
                        </Select>
                      </div>
                      <div className="space-y-1.5">
                        <Label>{t('project.dockerfilePath')}</Label>
                        <Input className="font-mono" value={dockerfilePath} onChange={(e) => setDockerfilePath(e.target.value)} />
                      </div>
                      <div className="space-y-1.5">
                        <Label>{lang === 'zh' ? '构建上下文目录' : 'Build Context'}</Label>
                        <Input className="font-mono" value={buildContext} onChange={(e) => setBuildContext(e.target.value)} />
                      </div>
                    </div>
                    <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
                      <div className="space-y-1.5">
                        <Label>{lang === 'zh' ? '私有 Git HTTPS Token（可选）' : 'Git Token (opt)'}</Label>
                        <Input type="password" className="font-mono" placeholder={lang === 'zh' ? '留空保持不变' : 'Leave blank to keep'} value={gitToken} onChange={(e) => setGitToken(e.target.value)} />
                      </div>
                      <div className="space-y-1.5">
                        <div className="flex items-center justify-between">
                          <Label>{lang === 'zh' ? 'SSH Deploy Key 私钥（可选）' : 'SSH Deploy Key (opt)'}</Label>
                          {svc.git_ssh_key_set && <Badge variant="success" className="text-[10px]">{lang === 'zh' ? '已配置' : 'Set'}</Badge>}
                        </div>
                        <Textarea
                          className="font-mono text-[11px] min-h-[58px]"
                          placeholder={svc.git_ssh_key_set ? (lang === 'zh' ? '留空保持已保存的 SSH 私钥不变' : 'Leave blank to keep saved key') : '-----BEGIN OPENSSH PRIVATE KEY-----'}
                          value={gitSSHKey}
                          onChange={(e) => setGitSSHKey(e.target.value)}
                        />
                      </div>
                    </div>
                    <div className="space-y-1.5">
                      <Label>{lang === 'zh' ? '构建期独立参数 Build Args（每行 KEY=VALUE，配置后不再向镜像层注入运行时环境变量）' : 'Dedicated Docker Build Args (KEY=VALUE per line)'}</Label>
                      <Textarea
                        className="font-mono text-xs min-h-[72px]"
                        placeholder={"VITE_API_BASE=https://api.example.com\nNODE_OPTIONS=--max-old-space-size=2048"}
                        value={buildArgs}
                        onChange={(e) => setBuildArgs(e.target.value)}
                      />
                    </div>
                  </div>
                )}

                {svc.type === 'compose' && (
                  <div className="space-y-3.5">
                    <div className="space-y-1.5">
                      <Label>{lang === 'zh' ? 'Compose 来源模式' : 'Compose Source'}</Label>
                      <div className="grid grid-cols-2 gap-2 max-w-sm">
                        {(['raw_compose', 'git_compose'] as const).map((st) => (
                          <button
                            type="button"
                            key={st}
                            onClick={() => setSourceType(st)}
                            className={`rounded-lg border py-2 text-xs font-medium cursor-pointer transition-colors ${
                              sourceType === st ? 'border-foreground bg-accent text-foreground' : 'border-border text-muted-foreground'
                            }`}
                          >
                            {st === 'raw_compose' ? (lang === 'zh' ? '在线 YAML 编辑' : 'Inline YAML') : (lang === 'zh' ? 'Git 仓库同步' : 'Git Repository')}
                          </button>
                        ))}
                      </div>
                    </div>
                    {sourceType === 'git_compose' ? (
                      <div className="space-y-3 rounded-lg border border-border/70 bg-secondary/20 p-3.5">
                        <div className="grid grid-cols-1 sm:grid-cols-3 gap-3">
                          <div className="space-y-1.5 sm:col-span-2">
                            <Label>{t('project.gitUrl')}</Label>
                            <Input className="font-mono" placeholder="https://github.com/org/stack.git" value={gitUrl} onChange={(e) => setGitUrl(e.target.value)} />
                          </div>
                          <div className="space-y-1.5">
                            <Label>{t('project.gitBranch')}</Label>
                            <Input className="font-mono" value={gitBranch} onChange={(e) => setGitBranch(e.target.value)} />
                          </div>
                        </div>
                        <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
                          <div className="space-y-1.5">
                            <Label>{lang === 'zh' ? '仓库内 Compose 文件路径' : 'Compose File Path'}</Label>
                            <Input className="font-mono" placeholder="docker-compose.yml" value={composePath} onChange={(e) => setComposePath(e.target.value)} />
                          </div>
                          <div className="space-y-1.5">
                            <Label>{lang === 'zh' ? '私有 Git Token（可选）' : 'Git Token (opt)'}</Label>
                            <Input type="password" className="font-mono" placeholder={lang === 'zh' ? '留空保持不变' : 'Leave blank to keep'} value={gitToken} onChange={(e) => setGitToken(e.target.value)} />
                          </div>
                        </div>
                        <div className="space-y-1.5">
                          <div className="flex items-center justify-between">
                            <Label>{lang === 'zh' ? 'SSH Deploy Key 私钥（可选）' : 'SSH Deploy Key (opt)'}</Label>
                            {svc.git_ssh_key_set && <Badge variant="success" className="text-[10px]">{lang === 'zh' ? '已配置' : 'Set'}</Badge>}
                          </div>
                          <Textarea
                            className="font-mono text-[11px] min-h-[58px]"
                            placeholder={svc.git_ssh_key_set ? (lang === 'zh' ? '留空保持已保存的 SSH 私钥不变' : 'Leave blank to keep saved key') : '-----BEGIN OPENSSH PRIVATE KEY-----'}
                            value={gitSSHKey}
                            onChange={(e) => setGitSSHKey(e.target.value)}
                          />
                        </div>
                      </div>
                    ) : (
                      <div className="space-y-1.5">
                        <Label>{t('project.composeYaml')}</Label>
                        <Textarea className="font-mono text-xs min-h-[260px]" value={composeYaml} onChange={(e) => setComposeYaml(e.target.value)} />
                      </div>
                    )}
                  </div>
                )}

                {svc.type !== 'compose' && (
                  <div className="grid grid-cols-1 sm:grid-cols-2 gap-3.5 pt-2 border-t border-border/60">
                    <div className="space-y-1.5">
                      <Label>{lang === 'zh' ? '自定义启动命令 (Command，留空使用镜像默认)' : 'Custom Command (optional)'}</Label>
                      <Input className="font-mono" placeholder="npm run start" value={command} onChange={(e) => setCommand(e.target.value)} />
                    </div>
                    <div className="space-y-1.5">
                      <Label>{lang === 'zh' ? '工作目录 (Working Dir，可选)' : 'Working Directory (optional)'}</Label>
                      <Input className="font-mono" placeholder="/app" value={workdir} onChange={(e) => setWorkdir(e.target.value)} />
                    </div>
                  </div>
                )}
              </CardContent>
            </Card>
          )}

          {/* SECTION 2: ENVIRONMENT VARIABLES (KV + BULK .env) */}
          {section === 'env' && (
            <Card>
              <CardHeader className="flex flex-wrap flex-row items-center justify-between gap-2">
                <div>
                  <CardTitle>{lang === 'zh' ? '环境变量配置' : 'Environment Variables'}</CardTitle>
                  <CardDescription>
                    {lang === 'zh' ? '支持可视化逐条编辑或直接粘贴整段 .env 批量导入，落盘全量加密。' : 'Switch seamlessly between visual KV rows and raw .env bulk editing.'}
                  </CardDescription>
                </div>
                <div className="flex flex-wrap items-center gap-2">
                  <Button size="sm" variant="ghost" onClick={() => setRevealEnv((v) => !v)}>
                    {revealEnv ? <EyeOff className="h-3.5 w-3.5" /> : <Eye className="h-3.5 w-3.5" />}
                    {revealEnv ? (lang === 'zh' ? '隐藏值' : 'Mask') : lang === 'zh' ? '显示值' : 'Reveal'}
                  </Button>
                  <div className="inline-flex rounded-lg border border-border bg-secondary/60 p-0.5 text-[11px]">
                    <button
                      type="button"
                      onClick={() => switchEnvMode('kv')}
                      className={`rounded-md px-2.5 py-1 cursor-pointer ${envMode === 'kv' ? 'bg-background text-foreground shadow-xs' : 'text-muted-foreground'}`}
                    >
                      {lang === 'zh' ? '键值对模式' : 'Key-Value'}
                    </button>
                    <button
                      type="button"
                      onClick={() => switchEnvMode('raw')}
                      className={`rounded-md px-2.5 py-1 cursor-pointer flex items-center gap-1 ${envMode === 'raw' ? 'bg-background text-foreground shadow-xs' : 'text-muted-foreground'}`}
                    >
                      <Code2 className="h-3 w-3" /> .env 文本
                    </button>
                  </div>
                </div>
              </CardHeader>
              <CardContent className="space-y-3">
                {envMode === 'kv' ? (
                  <>
                    {envRows.length === 0 ? (
                      <div className="py-8 text-center text-xs text-muted-foreground">
                        {lang === 'zh' ? '暂无环境变量，点击下方添加或切换至「.env 文本」批量粘贴。' : 'No environment variables yet.'}
                      </div>
                    ) : (
                      <div className="space-y-2">
                        {envRows.map((row, idx) => (
                          <div key={idx} className="grid grid-cols-[1fr_auto] items-center gap-2 sm:grid-cols-12">
                            <Input
                              className="order-1 min-w-0 font-mono text-xs h-9 sm:col-span-4 sm:h-8"
                              placeholder="KEY"
                              value={row.key}
                              onChange={(e) => {
                                const next = [...envRows]
                                next[idx] = { ...next[idx], key: e.target.value }
                                setEnvRows(next)
                              }}
                            />
                            <Input
                              className="order-3 col-span-2 min-w-0 font-mono text-xs h-9 sm:order-2 sm:col-span-7 sm:h-8"
                              type={revealEnv ? 'text' : 'password'}
                              placeholder="VALUE"
                              value={row.value}
                              onChange={(e) => {
                                const next = [...envRows]
                                next[idx] = { ...next[idx], value: e.target.value }
                                setEnvRows(next)
                              }}
                            />
                            <div className="order-2 flex justify-end sm:order-3 sm:col-span-1">
                              <Button
                                type="button"
                                variant="ghost"
                                size="icon"
                                className="h-9 w-9 text-rose-400 sm:h-8 sm:w-8"
                                onClick={() => setEnvRows((prev) => prev.filter((_, i) => i !== idx))}
                              >
                                <Trash2 className="h-3.5 w-3.5" />
                              </Button>
                            </div>
                          </div>
                        ))}
                      </div>
                    )}
                    <Button
                      type="button"
                      size="sm"
                      variant="outline"
                      onClick={() => setEnvRows((prev) => [...prev, { key: '', value: '' }])}
                    >
                      <Plus className="h-3.5 w-3.5" /> {lang === 'zh' ? '添加环境变量' : 'Add Variable'}
                    </Button>
                  </>
                ) : (
                  <Textarea
                    className="font-mono text-xs min-h-[240px]"
                    placeholder={"NODE_ENV=production\nPORT=3000\nDATABASE_URL=postgresql://..."}
                    value={envRaw}
                    onChange={(e) => setEnvRaw(e.target.value)}
                  />
                )}
              </CardContent>
            </Card>
          )}

          {/* SECTION 2.5: CONFIGMAPS & SECRETS */}
          {section === 'configmaps' && (
            <div className="space-y-4">
              <Card>
                <CardHeader className="flex flex-row flex-wrap items-start justify-between gap-2">
                  <div>
                    <CardTitle className="flex items-center gap-2">
                      <FileKey2 className="h-4 w-4 text-sky-400" />
                      {lang === 'zh' ? '绑定配置中心 (ConfigMap / Secret)' : 'Bound ConfigMaps & Secrets'}
                    </CardTitle>
                    <CardDescription>
                      {lang === 'zh'
                        ? '支持挂载为容器只读文件/目录（通过 Docker Swarm 原生 Config/Secret 安全分发）或整包注入环境变量 (envFrom)。'
                        : 'Mount reusable ConfigMaps/Secrets as read-only files/directories via native Docker Swarm Config/Secret, or inject as envFrom.'}
                    </CardDescription>
                  </div>
                  <div className="flex items-center gap-2">
                    <Link to="/configmaps">
                      <Button type="button" size="sm" variant="outline" className="h-7 text-xs">
                        {lang === 'zh' ? '管理配置中心' : 'Manage ConfigMaps'}
                      </Button>
                    </Link>
                    {configRefsDirty && (
                      <Button type="button" size="sm" className="h-7 text-xs" disabled={saving} onClick={handleSaveConfigRefsOnly}>
                        <Save className="h-3.5 w-3.5" /> {lang === 'zh' ? '保存绑定' : 'Save Bindings'}
                      </Button>
                    )}
                  </div>
                </CardHeader>

                <CardContent className="space-y-4">
                  {cmLoading ? (
                    <div className="py-6 text-center text-xs font-mono text-muted-foreground">
                      {lang === 'zh' ? '加载配置绑定中...' : 'Loading bindings...'}
                    </div>
                  ) : configRefs.length === 0 ? (
                    <div className="rounded-lg border border-dashed border-border py-6 text-center text-xs text-muted-foreground">
                      {lang === 'zh'
                        ? '暂未绑定任何 ConfigMap 或 Secret，可在下方选择可用配置项进行挂载或注入。'
                        : 'No ConfigMaps or Secrets bound to this service yet.'}
                    </div>
                  ) : (
                    <div className="space-y-2">
                      {configRefs.map((ref, idx) => (
                        <div
                          key={ref.id || `${ref.config_map_id}-${idx}`}
                          className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-border/70 bg-secondary/25 px-3 py-2.5 text-xs"
                        >
                          <div className="space-y-1 min-w-0">
                            <div className="flex flex-wrap items-center gap-1.5">
                              <Badge
                                variant={ref.config_map_kind === 'secret' ? 'warning' : 'info'}
                                className="text-[10px] font-mono uppercase"
                              >
                                {ref.config_map_kind === 'secret' ? 'Secret' : 'ConfigMap'}
                              </Badge>
                              <span className="font-mono font-semibold text-foreground">
                                {ref.config_map_name || ref.config_map_id}
                              </span>
                              <Badge variant="outline" className="text-[10px] font-mono">
                                {ref.mount_type === 'env_from'
                                  ? `envFrom${ref.env_prefix ? ` (${ref.env_prefix}*)` : ''}`
                                  : ref.sub_key
                                    ? `${ref.sub_key} → ${ref.mount_path}`
                                    : `dir → ${ref.mount_path}`}
                              </Badge>
                              {ref.mount_type === 'file' && (
                                <Badge variant="secondary" className="text-[10px] font-mono">
                                  mode {ref.file_mode || '0644'}
                                </Badge>
                              )}
                              {ref.target_sub_service && (
                                <Badge variant="secondary" className="text-[10px] font-mono">
                                  sub: {ref.target_sub_service}
                                </Badge>
                              )}
                              {ref.auto_reload && (
                                <Badge variant="info" className="text-[10px]">
                                  {lang === 'zh' ? '自动重载' : 'Auto-Reload'}
                                </Badge>
                              )}
                            </div>
                            <div className="flex flex-wrap items-center gap-2 text-[11px] font-mono text-muted-foreground">
                              {ref.pinned_version > 0 ? (
                                <span>
                                  {lang === 'zh'
                                    ? `锁定版本 v${ref.pinned_version}（已生效 v${ref.applied_version || 0}）`
                                    : `Pinned v${ref.pinned_version} (applied v${ref.applied_version || 0})`}
                                </span>
                              ) : (
                                <span>
                                  {lang === 'zh'
                                    ? `已生效 v${ref.applied_version || 0} / 最新 v${ref.current_version || 1}`
                                    : `Applied v${ref.applied_version || 0} / Latest v${ref.current_version || 1}`}
                                </span>
                              )}
                              {ref.needs_rollout ? (
                                <span className="inline-flex items-center gap-1 text-amber-400">
                                  <AlertTriangle className="h-3 w-3" />
                                  {lang === 'zh' ? '待部署生效' : 'Pending deploy'}
                                </span>
                              ) : (
                                <span className="inline-flex items-center gap-1 text-emerald-400">
                                  <CheckCircle2 className="h-3 w-3" />
                                  {lang === 'zh' ? '已生效' : 'Active'}
                                </span>
                              )}
                            </div>
                          </div>

                          <Button
                            type="button"
                            variant="ghost"
                            size="icon"
                            className="h-7 w-7 text-rose-400"
                            onClick={() => {
                              setConfigRefs((prev) => prev.filter((_, i) => i !== idx))
                              setConfigRefsDirty(true)
                            }}
                          >
                            <Trash2 className="h-3.5 w-3.5" />
                          </Button>
                        </div>
                      ))}
                    </div>
                  )}

                  {/* Add Binding Form */}
                  <form onSubmit={handleAddConfigRef} className="rounded-lg border border-border/70 bg-background/40 p-3.5 space-y-3">
                    <div className="text-xs font-medium">
                      {lang === 'zh' ? '新增配置中心绑定' : 'Attach ConfigMap / Secret'}
                    </div>

                    {availableCMs.length === 0 ? (
                      <div className="text-xs text-muted-foreground">
                        {lang === 'zh'
                          ? '当前项目及全局作用域下暂无可用配置项，请先前往「配置中心」创建。'
                          : 'No ConfigMaps available for this service yet. Create one in Configuration Center first.'}
                      </div>
                    ) : (
                      <>
                        <div className="grid grid-cols-1 gap-2.5 sm:grid-cols-2">
                          <div className="space-y-1">
                            <Label>{lang === 'zh' ? '选择配置项' : 'ConfigMap / Secret'}</Label>
                            <Select
                              value={newRefCMId}
                              onValueChange={(id) => {
                                setNewRefCMId(id)
                                setNewRefSubKey('__all__')
                                const found = availableCMs.find((c) => c.id === id)
                                if (found) {
                                  setNewRefFileMode(found.kind === 'secret' ? '0600' : '0644')
                                }
                              }}
                            >
                              <SelectTrigger className="h-8 text-xs"><SelectValue /></SelectTrigger>
                              <SelectContent>
                                {availableCMs.map((cm) => (
                                  <SelectItem key={cm.id} value={cm.id}>
                                    [{cm.kind === 'secret' ? 'Secret' : 'CM'} · {cm.scope}] {cm.name} (v{cm.current_version}, {(cm.keys || []).length} keys)
                                  </SelectItem>
                                ))}
                              </SelectContent>
                            </Select>
                          </div>

                          <div className="space-y-1">
                            <Label>{lang === 'zh' ? '消费模式' : 'Consumption Mode'}</Label>
                            <Select value={newRefMountType} onValueChange={(v) => setNewRefMountType(v as 'file' | 'env_from' | 'build_secret')}>
                              <SelectTrigger className="h-8 text-xs"><SelectValue /></SelectTrigger>
                              <SelectContent>
                                <SelectItem value="file">{lang === 'zh' ? '文件 / 目录只读挂载 (Swarm Config/Secret)' : 'File / Directory Mount'}</SelectItem>
                                <SelectItem value="env_from">{lang === 'zh' ? '整包注入环境变量 (envFrom)' : 'Inject as Environment Variables (envFrom)'}</SelectItem>{selectedCM?.kind==='secret' && svc.source_type==='git' && svc.type!=='compose' && <SelectItem value="build_secret">BuildKit Secret (build only)</SelectItem>}
                              </SelectContent>
                            </Select>
                          </div>
                        </div>

                        {newRefMountType === 'build_secret' ? <div className="grid grid-cols-2 gap-2"><div><Label>Secret key</Label><Select value={newRefSubKey} onValueChange={setNewRefSubKey}><SelectTrigger><SelectValue /></SelectTrigger><SelectContent>{(selectedCM?.keys||[]).map(k=><SelectItem key={k} value={k}>{k}</SelectItem>)}</SelectContent></Select></div><div><Label>BuildKit secret ID</Label><Input value={newRefMountPath} onChange={e=>setNewRefMountPath(e.target.value)} placeholder="npm_token" /><p className="text-xs text-muted-foreground">RUN --mount=type=secret,id=npm_token</p></div></div> : newRefMountType === 'file' ? (
                          <div className="grid grid-cols-1 gap-2.5 sm:grid-cols-12">
                            <div className="sm:col-span-4 space-y-1">
                              <Label>{lang === 'zh' ? '挂载范围 (Key)' : 'Key Selection'}</Label>
                              <Select
                                value={newRefSubKey}
                                onValueChange={(val) => {
                                  setNewRefSubKey(val)
                                  if (val !== '__all__' && (newRefMountPath === '/etc/app/config' || !newRefMountPath.includes('.'))) {
                                    setNewRefMountPath(`/etc/app/${val}`)
                                  }
                                }}
                              >
                                <SelectTrigger className="h-8 text-xs"><SelectValue /></SelectTrigger>
                                <SelectContent>
                                  <SelectItem value="__all__">{lang === 'zh' ? '整包作为目录挂载全部 Key' : 'Mount entire bundle to directory'}</SelectItem>
                                  {(selectedCM?.keys || []).map((k) => (
                                    <SelectItem key={k} value={k}>{lang === 'zh' ? `单文件: ${k}` : `Single key: ${k}`}</SelectItem>
                                  ))}
                                </SelectContent>
                              </Select>
                            </div>
                            <div className="sm:col-span-5 space-y-1">
                              <Label>
                                {newRefSubKey === '__all__'
                                  ? lang === 'zh' ? '容器内目标目录路径' : 'Target Container Directory'
                                  : lang === 'zh' ? '容器内目标文件路径' : 'Target Container File Path'}
                              </Label>
                              <Input
                                className="h-8 font-mono text-xs"
                                placeholder={newRefSubKey === '__all__' ? '/etc/app/config' : '/etc/nginx/nginx.conf'}
                                value={newRefMountPath}
                                onChange={(e) => setNewRefMountPath(e.target.value)}
                              />
                            </div>
                            <div className="sm:col-span-3 space-y-1">
                              <Label>{lang === 'zh' ? '文件权限 (Mode)' : 'File Mode'}</Label>
                              <Input
                                className="h-8 font-mono text-xs"
                                placeholder="0644"
                                value={newRefFileMode}
                                onChange={(e) => setNewRefFileMode(e.target.value)}
                              />
                            </div>
                          </div>
                        ) : (
                          <div className="grid grid-cols-1 gap-2.5 sm:grid-cols-2">
                            <div className="space-y-1">
                              <Label>{lang === 'zh' ? '环境变量前缀（可选）' : 'Env Var Prefix (optional)'}</Label>
                              <Input
                                className="h-8 font-mono text-xs"
                                placeholder="例如 APP_ 或 REDIS_"
                                value={newRefEnvPrefix}
                                onChange={(e) => setNewRefEnvPrefix(e.target.value)}
                              />
                            </div>
                            <div className="flex items-end text-[11px] text-muted-foreground pb-1.5">
                              {lang === 'zh'
                                ? '合并优先级：服务自身环境变量 > envFrom > 环境共享 .env'
                                : 'Precedence: Service env > envFrom > Shared .env'}
                            </div>
                          </div>
                        )}

                        <div className="grid grid-cols-1 gap-2.5 sm:grid-cols-3 items-end">
                          <div className="space-y-1">
                            <Label>{lang === 'zh' ? '版本锁定（0 = 跟随最新）' : 'Pinned Version (0 = latest)'}</Label>
                            <Input
                              type="number"
                              min={0}
                              className="h-8 font-mono text-xs"
                              value={newRefPinnedVer}
                              onChange={(e) => setNewRefPinnedVer(e.target.value)}
                            />
                          </div>
                          {svc.type === 'compose' && (
                            <div className="space-y-1">
                              <Label>{lang === 'zh' ? '目标 Compose 子服务（留空全部）' : 'Compose Sub-Service (optional)'}</Label>
                              <Input
                                className="h-8 font-mono text-xs"
                                placeholder="web"
                                value={newRefSubService}
                                onChange={(e) => setNewRefSubService(e.target.value)}
                              />
                            </div>
                          )}
                          <div className="flex items-center gap-2 pb-1">
                            <Switch checked={newRefAutoReload} onCheckedChange={setNewRefAutoReload} />
                            <Label className="text-[11px] text-muted-foreground">
                              {lang === 'zh' ? '配置更新时自动滚动更新' : 'Auto-reload on change'}
                            </Label>
                          </div>
                        </div>

                        <Button type="submit" size="sm" variant="secondary">
                          <Plus className="h-3.5 w-3.5" /> {lang === 'zh' ? '添加到绑定列表' : 'Add Binding'}
                        </Button>
                      </>
                    )}
                  </form>
                </CardContent>
              </Card>

              {/* Expression Reference Cheatsheet */}
              {availableCMs.length > 0 && (
                <Card>
                  <CardHeader>
                    <CardTitle className="text-sm">
                      {lang === 'zh' ? '环境变量动态表达式引用速查' : 'Dynamic Expression Reference'}
                    </CardTitle>
                    <CardDescription>
                      {lang === 'zh'
                        ? '无需整包挂载，也可以直接在「环境变量」的值中使用 ${{cm.<名称>.<Key>}} 或 ${{secret.<名称>.<Key>}} 引用单个配置值（点击复制）。'
                        : 'Click to copy expressions usable directly inside Environment Variables.'}
                    </CardDescription>
                  </CardHeader>
                  <CardContent className="space-y-2 max-h-[240px] overflow-y-auto">
                    {availableCMs.map((cm) => {
                      const prefix = cm.kind === 'secret' ? 'secret' : 'cm'
                      const keys = cm.keys ?? []
                      if (keys.length === 0) return null
                      return (
                        <div key={cm.id} className="rounded-lg border border-border/70 p-2.5 space-y-1.5">
                          <div className="flex items-center justify-between text-xs">
                            <span className="font-mono font-medium">{cm.name}</span>
                            <Badge variant="outline" className="text-[10px]">{cm.scope}</Badge>
                          </div>
                          <div className="flex flex-wrap gap-1.5">
                            {keys.map((k) => {
                              const expr = `\${{${prefix}.${cm.name}.${k}}}`
                              return (
                                <button
                                  key={k}
                                  type="button"
                                  onClick={() => {
                                    navigator.clipboard.writeText(expr)
                                    toast.success(lang === 'zh' ? `已复制 ${expr}` : `Copied ${expr}`)
                                  }}
                                  className="inline-flex items-center gap-1 rounded bg-secondary px-1.5 py-0.5 font-mono text-[10px] text-sky-400 hover:bg-secondary/80 cursor-pointer"
                                >
                                  <Copy className="h-2.5 w-2.5" /> {expr}
                                </button>
                              )
                            })}
                          </div>
                        </div>
                      )
                    })}
                  </CardContent>
                </Card>
              )}
            </div>
          )}

          {/* SECTION 3: VOLUMES, BIND MOUNTS & FILE MOUNTS */}
          {section === 'mounts' && (
            <div className="space-y-4">
              <Card>
                <CardHeader>
                  <CardTitle className="flex items-center gap-2">
                    <HardDrive className="h-4 w-4 text-amber-400" />
                    {lang === 'zh' ? '数据卷与宿主机目录挂载 (Volumes & Bind Mounts)' : 'Volumes & Host Bind Mounts'}
                  </CardTitle>
                  <CardDescription>
                    {lang === 'zh'
                      ? '支持 Docker 托管命名数据卷（Named Volume）与宿主机目录绑定（Bind Mount），重启与滚动更新数据永不丢失。'
                      : 'Attach persistent Docker named volumes or host bind directories to your Swarm tasks.'}
                  </CardDescription>
                </CardHeader>
                <CardContent className="space-y-4">
                  {volumes.length === 0 ? (
                    <div className="rounded-lg border border-dashed border-border py-6 text-center text-xs text-muted-foreground">
                      {lang === 'zh' ? '暂未挂载任何持久化数据卷。' : 'No volumes mounted yet.'}
                    </div>
                  ) : (
                    <div className="space-y-2">
                      {volumes.map((v, idx) => (
                        <div key={idx} className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-border/70 bg-secondary/30 px-3 py-2.5 text-xs font-mono">
                          <div className="flex items-center gap-2 min-w-0">
                            <Badge variant={v.type === 'bind' ? 'warning' : 'info'} className="text-[10px]">
                              {v.type === 'bind' ? (lang === 'zh' ? '目录绑定' : 'bind') : lang === 'zh' ? '命名卷' : 'volume'}
                            </Badge>
                            <span className="text-foreground truncate">{v.source}</span>
                            <span className="text-muted-foreground">→</span>
                            <span className="text-emerald-400 truncate">{v.target}</span>
                            {v.read_only && <Badge variant="outline" className="text-[9px]">RO</Badge>}
                          </div>
                          <Button
                            type="button"
                            variant="ghost"
                            size="icon"
                            className="h-7 w-7 text-rose-400"
                            onClick={() => setVolumes((prev) => prev.filter((_, i) => i !== idx))}
                          >
                            <Trash2 className="h-3.5 w-3.5" />
                          </Button>
                        </div>
                      ))}
                    </div>
                  )}

                  <form onSubmit={handleAddVolume} className="rounded-lg border border-border/70 bg-background/40 p-3.5 space-y-3">
                    <div className="text-xs font-medium">{lang === 'zh' ? '添加新挂载卷' : 'Add Volume / Bind Mount'}</div>
                    <div className="grid grid-cols-1 sm:grid-cols-12 gap-2.5 items-end">
                      <div className="sm:col-span-3 space-y-1">
                        <Label>{lang === 'zh' ? '挂载类型' : 'Type'}</Label>
                        <Select value={volType} onValueChange={(v) => setVolType(v as 'volume' | 'bind')}>
                          <SelectTrigger className="h-8 text-xs"><SelectValue /></SelectTrigger>
                          <SelectContent>
                            <SelectItem value="volume">{lang === 'zh' ? '命名卷 (Volume)' : 'Named Volume'}</SelectItem>
                            <SelectItem value="bind">{lang === 'zh' ? '宿主机路径 (Bind)' : 'Host Bind Path'}</SelectItem>
                          </SelectContent>
                        </Select>
                      </div>
                      <div className="sm:col-span-4 space-y-1">
                        <Label>{volType === 'bind' ? (lang === 'zh' ? '宿主机路径' : 'Host Path') : lang === 'zh' ? '数据卷名称' : 'Volume Name'}</Label>
                        <Input
                          className="h-8 font-mono text-xs"
                          placeholder={volType === 'bind' ? '/opt/data/app' : 'app-storage'}
                          value={volSource}
                          onChange={(e) => setVolSource(e.target.value)}
                        />
                      </div>
                      <div className="sm:col-span-4 space-y-1">
                        <Label>{lang === 'zh' ? '容器挂载路径' : 'Container Path'}</Label>
                        <Input
                          className="h-8 font-mono text-xs"
                          placeholder="/app/data"
                          value={volTarget}
                          onChange={(e) => setVolTarget(e.target.value)}
                        />
                      </div>
                      <div className="sm:col-span-1 flex items-center justify-end">
                        <Button type="submit" size="sm" variant="secondary" className="h-8 px-2.5">
                          <Plus className="h-3.5 w-3.5" />
                        </Button>
                      </div>
                    </div>
                    <div className="flex items-center gap-2 pt-0.5">
                      <Switch checked={volReadOnly} onCheckedChange={setVolReadOnly} />
                      <Label className="text-[11px] text-muted-foreground">{lang === 'zh' ? '只读挂载 (Read-Only)' : 'Read-Only Mount'}</Label>
                    </div>
                  </form>
                </CardContent>
              </Card>

              {/* Inline File Mounts (Dokploy killer feature!) */}
              <Card>
                <CardHeader>
                  <CardTitle className="flex items-center gap-2">
                    <FileCode className="h-4 w-4 text-sky-400" />
                    {lang === 'zh' ? '配置文件挂载 (File Mounts)' : 'Inline Config File Mounts'}
                  </CardTitle>
                  <CardDescription>
                    {lang === 'zh'
                      ? '无需登录宿主机手工创建配置文件：直接在此编写配置内容并指定容器内目标路径（如 /etc/nginx/nginx.conf），部署时自动注入。'
                      : 'Define config files directly in the UI and mount them read-only into the container on deploy.'}
                  </CardDescription>
                </CardHeader>
                <CardContent className="space-y-4">
                  {fileMounts.map((fm, idx) => (
                    <div key={idx} className="rounded-lg border border-border/70 bg-secondary/20 p-3 space-y-2">
                      <div className="flex items-center justify-between">
                        <span className="font-mono text-xs text-sky-400 font-medium">{fm.mount_path}</span>
                        <Button
                          type="button"
                          variant="ghost"
                          size="icon"
                          className="h-7 w-7 text-rose-400"
                          onClick={() => setFileMounts((prev) => prev.filter((_, i) => i !== idx))}
                        >
                          <Trash2 className="h-3.5 w-3.5" />
                        </Button>
                      </div>
                      <Textarea
                        className="font-mono text-[11px] min-h-[90px]"
                        value={fm.content}
                        onChange={(e) => {
                          const next = [...fileMounts]
                          next[idx] = { ...next[idx], content: e.target.value }
                          setFileMounts(next)
                        }}
                      />
                    </div>
                  ))}

                  <form onSubmit={handleAddFileMount} className="rounded-lg border border-border/70 bg-background/40 p-3.5 space-y-3">
                    <div className="text-xs font-medium">{lang === 'zh' ? '新增配置文件挂载' : 'Add File Mount'}</div>
                    <div className="space-y-1.5">
                      <Label>{lang === 'zh' ? '容器内目标文件路径' : 'Container File Path'}</Label>
                      <Input
                        className="font-mono text-xs"
                        placeholder="/etc/nginx/conf.d/default.conf"
                        value={newFilePath}
                        onChange={(e) => setNewFilePath(e.target.value)}
                      />
                    </div>
                    <div className="space-y-1.5">
                      <Label>{lang === 'zh' ? '文件内容' : 'File Content'}</Label>
                      <Textarea
                        className="font-mono text-xs min-h-[100px]"
                        placeholder="server { listen 80; ... }"
                        value={newFileContent}
                        onChange={(e) => setNewFileContent(e.target.value)}
                      />
                    </div>
                    <Button type="submit" size="sm" variant="secondary">
                      <Plus className="h-3.5 w-3.5" /> {lang === 'zh' ? '添加配置文件' : 'Add File Mount'}
                    </Button>
                  </form>
                </CardContent>
              </Card>
            </div>
          )}

          {/* SECTION 4: SWARM SCHEDULING, ORCHESTRATION & RESOURCES */}
          {section === 'swarm' && (
            <SwarmSchedulingPanel
              svc={svc}
              sourceType={sourceType}
              hasVolumes={volumes.length > 0}
              hasPorts={(svc.ports?.length ?? 0) > 0}
              swarmCtx={swarmCtx}
              swarmLoading={swarmLoading}
              onRefreshSwarm={() => loadSwarmContext(nodeId)}
              onStoragePinned={async (updatedConstraints) => {
                if (updatedConstraints) {
                  setSwarmConfig((prev) => ({ ...prev, constraints: updatedConstraints }))
                }
                await Promise.all([onReload(), loadSwarmContext(nodeId)])
              }}
              onJumpGeneral={() => setSection('general')}
              replicas={replicas}
              setReplicas={setReplicas}
              updateOrder={updateOrder}
              setUpdateOrder={(v) => {
                setUpdateOrder(v)
                setZeroDowntime(v === 'start-first')
              }}
              restartPolicy={restartPolicy}
              setRestartPolicy={setRestartPolicy}
              cpuLimit={cpuLimit}
              setCpuLimit={setCpuLimit}
              cpuRes={cpuRes}
              setCpuRes={setCpuRes}
              memLimit={memLimit}
              setMemLimit={setMemLimit}
              memRes={memRes}
              setMemRes={setMemRes}
              swarmConfig={swarmConfig}
              setSwarmConfig={setSwarmConfig}
            />
          )}

          {/* SECTION 5: HEALTHCHECK & ROLLOUT */}
          {section === 'health' && (
            <Card>
              <CardHeader>
                <CardTitle>{lang === 'zh' ? '健康检查与零停机发布探活' : 'Healthcheck & Readiness Probing'}</CardTitle>
                <CardDescription>
                  {lang === 'zh'
                    ? 'Swarm 新副本启动后将自动探测健康检查端点，失败时触发自动回滚保障业务在线。'
                    : 'Swarm verifies task readiness before cutting over traffic, rolling back automatically on failure.'}
                </CardDescription>
              </CardHeader>
              <CardContent className="space-y-4">
                <div className="flex items-center justify-between gap-3 rounded-lg border border-border/70 bg-secondary/30 p-3.5">
                  <div className="min-w-0">
                    <div className="text-xs font-medium">{lang === 'zh' ? '开启零停机滚动更新 (start-first)' : 'Enable Zero-Downtime Rolling Updates'}</div>
                    <div className="text-[11px] text-muted-foreground">
                      {lang === 'zh' ? '关闭后将使用 stop-first（适合有独占数据卷或极小内存 VPS）' : 'Disable for stop-first mode on tight RAM VPS or stateful volumes'}
                    </div>
                  </div>
                  <Switch
                    checked={zeroDowntime}
                    onCheckedChange={(checked) => {
                      setZeroDowntime(checked)
                      setUpdateOrder(checked ? 'start-first' : 'stop-first')
                    }}
                  />
                </div>

                <div className="grid grid-cols-1 sm:grid-cols-3 gap-3.5">
                  <div className="space-y-1.5">
                    <Label>{lang === 'zh' ? 'HTTP 探活路径（如 /health）' : 'HTTP Health Path'}</Label>
                    <Input className="font-mono" placeholder="/health" value={healthPath} onChange={(e) => setHealthPath(e.target.value)} />
                  </div>
                  <div className="space-y-1.5">
                    <Label>{lang === 'zh' ? '探活端口（0=自动取域名端口）' : 'Probe Port (0=auto)'}</Label>
                    <Input type="number" className="font-mono" value={healthPort} onChange={(e) => setHealthPort(e.target.value)} />
                  </div>
                  <div className="space-y-1.5">
                    <Label>{lang === 'zh' ? '检查间隔（秒）' : 'Interval (sec)'}</Label>
                    <Input type="number" className="font-mono" value={healthInterval} onChange={(e) => setHealthInterval(e.target.value)} />
                  </div>
                </div>
              </CardContent>
            </Card>
          )}

          {/* SECTION 6: WEBHOOKS & CUSTOM DOCKER LABELS */}
          {section === 'advanced' && (
            <div className="space-y-4">
              <Card>
                <CardHeader>
                  <CardTitle className="flex items-center gap-2">
                    <Webhook className="h-4 w-4 text-sky-400" />
                    {lang === 'zh' ? 'Git Webhook 自动部署' : 'Git Webhook Auto-Deploy'}
                  </CardTitle>
                  <CardDescription>
                    {lang === 'zh' ? '配置到 GitHub / GitLab / Gitea 或外部 CI，推送代码自动触发 Swarm 滚动更新。' : 'Connect to GitHub, GitLab, Gitea or CI pipelines for push-to-deploy.'}
                  </CardDescription>
                </CardHeader>
                <CardContent className="space-y-3.5">
                  <div className="flex items-center justify-between">
                    <Label>{lang === 'zh' ? '启用自动触发部署' : 'Enable Auto-Deploy'}</Label>
                    <Switch checked={autoDeploy} onCheckedChange={setAutoDeploy} />
                  </div>
                  <div className="rounded-md border border-border bg-black/50 p-2.5 font-mono text-[11px] break-all text-zinc-300">
                    {webhookURL}
                  </div>
                  <div className="space-y-1.5">
                    <Label>{lang === 'zh' ? 'Webhook 签名密钥 Secret（可选，用于校验 GitHub X-Hub-Signature-256 / GitLab X-Gitlab-Token）' : 'Webhook HMAC Secret (optional)'}</Label>
                    <Input
                      type="password"
                      className="font-mono"
                      placeholder={lang === 'zh' ? '留空表示仅验证 URL Token' : 'Optional shared secret for HMAC verification'}
                      value={webhookSecret}
                      onChange={(e) => setWebhookSecret(e.target.value)}
                    />
                  </div>
                  <div className="flex items-center gap-2">
                    <Button
                      type="button"
                      size="sm"
                      variant="secondary"
                      onClick={() => {
                        navigator.clipboard.writeText(webhookURL)
                        toast.success(t('common.copied'))
                      }}
                    >
                      <Copy className="h-3.5 w-3.5" /> {t('common.copy')}
                    </Button>
                    <Button type="button" size="sm" variant="outline" onClick={handleRotateWebhook}>
                      <RefreshCw className="h-3.5 w-3.5" /> {lang === 'zh' ? '重置密钥' : 'Rotate Token'}
                    </Button>
                  </div>
                </CardContent>
              </Card>

              <Card>
                <CardHeader>
                  <CardTitle className="flex items-center gap-2">
                    <Tag className="h-4 w-4 text-emerald-400" />
                    {lang === 'zh' ? '自定义 Docker Swarm Labels' : 'Custom Docker Swarm Labels'}
                  </CardTitle>
                  <CardDescription>
                    {lang === 'zh' ? '附加到 Swarm Service 及所有副本容器的自定义元数据标签。' : 'Additional metadata labels attached to the Swarm service and its tasks.'}
                  </CardDescription>
                </CardHeader>
                <CardContent className="space-y-3">
                  {labelRows.map((row, idx) => (
                    <div key={idx} className="grid grid-cols-[1fr_auto] items-center gap-2 sm:grid-cols-12">
                      <Input
                        className="order-1 min-w-0 font-mono text-xs h-9 sm:col-span-5 sm:h-8"
                        placeholder="app.tier"
                        value={row.key}
                        onChange={(e) => {
                          const next = [...labelRows]
                          next[idx] = { ...next[idx], key: e.target.value }
                          setLabelRows(next)
                        }}
                      />
                      <Input
                        className="order-3 col-span-2 min-w-0 font-mono text-xs h-9 sm:order-2 sm:col-span-6 sm:h-8"
                        placeholder="backend"
                        value={row.value}
                        onChange={(e) => {
                          const next = [...labelRows]
                          next[idx] = { ...next[idx], value: e.target.value }
                          setLabelRows(next)
                        }}
                      />
                      <div className="order-2 flex justify-end sm:order-3 sm:col-span-1">
                        <Button
                          type="button"
                          variant="ghost"
                          size="icon"
                          className="h-9 w-9 text-rose-400 sm:h-8 sm:w-8"
                          onClick={() => setLabelRows((prev) => prev.filter((_, i) => i !== idx))}
                        >
                          <Trash2 className="h-3.5 w-3.5" />
                        </Button>
                      </div>
                    </div>
                  ))}
                  <Button
                    type="button"
                    size="sm"
                    variant="outline"
                    onClick={() => setLabelRows((prev) => [...prev, { key: '', value: '' }])}
                  >
                    <Plus className="h-3.5 w-3.5" /> {lang === 'zh' ? '添加 Label' : 'Add Label'}
                  </Button>
                </CardContent>
              </Card>
            </div>
          )}
        </div>
      </div>
    </div>
  )
}
