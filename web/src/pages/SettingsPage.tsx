import React, { useEffect, useRef, useState } from 'react'
import { useSearchParams } from 'react-router-dom'
import { toast } from 'sonner'
import { Clock, Cloud, Copy, Database, Download, Globe, HardDrive, Loader2, Lock, Plus, RefreshCw, RotateCcw, Save, ShieldCheck, Sparkles, Trash2, Upload } from 'lucide-react'
import { api, type BackupStorage, type PlatformBackupOverview, type PlatformBackupRecord, type PlatformManifest, type PlatformRestoreResult, type SystemSettings, type User } from '@/lib/api'
import { formatBytes, formatDateTime } from '@/lib/utils'
import { useI18n } from '@/lib/i18n'
import { Badge, Button, Card, CardContent, CardDescription, CardHeader, CardTitle, Input, Label, Switch } from '@/components/ui/primitives'
import { MCPAISettingsTab } from '@/components/MCPAISettingsTab'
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
  Tabs,
  TabsContent,
  TabsList,
  TabsTrigger,
} from '@/components/ui/overlays'

export function SettingsPage({ user, onUserUpdate }: { user: User; onUserUpdate: () => void }) {
  const { lang } = useI18n()
  const [searchParams, setSearchParams] = useSearchParams()
  const activeTab = searchParams.get('tab') || 'gateway'
  const [sys, setSys] = useState<SystemSettings | null>(null)
  const [storages, setStorages] = useState<BackupStorage[]>([])

  // ACME / DNS-01 & Monitoring / Audit Retention state
  const [acmeEmail, setAcmeEmail] = useState('')
  const [dnsProvider, setDnsProvider] = useState('none')
  const [cfToken, setCfToken] = useState('')
  const [aliKeyID, setAliKeyID] = useState('')
  const [aliKeySecret, setAliKeySecret] = useState('')
  const [txSecretID, setTxSecretID] = useState('')
  const [txSecretKey, setTxSecretKey] = useState('')
  const [retentionDays, setRetentionDays] = useState('7')
  const [auditRetentionDays, setAuditRetentionDays] = useState('90')

  // S3 storage dialog
  const [s3Open, setS3Open] = useState(false)
  const [s3Name, setS3Name] = useState('')
  const [s3Endpoint, setS3Endpoint] = useState('')
  const [s3Region, setS3Region] = useState('auto')
  const [s3Bucket, setS3Bucket] = useState('')
  const [s3Prefix, setS3Prefix] = useState('tinypass/')
  const [s3AK, setS3AK] = useState('')
  const [s3SK, setS3SK] = useState('')
  const [testingS3, setTestingS3] = useState(false)
  const [testingStorageId, setTestingStorageId] = useState('')

  // 2FA TOTP state
  const [totpSecret, setTotpSecret] = useState('')
  const [totpURI, setTotpURI] = useState('')
  const [totpCode, setTotpCode] = useState('')

  // Control-plane data backup state
  const [cpBackup, setCpBackup] = useState<PlatformBackupOverview | null>(null)
  const [cpRunStorageId, setCpRunStorageId] = useState('__local__')
  const [cpRunIncludeCerts, setCpRunIncludeCerts] = useState(true)
  const [cpRunNote, setCpRunNote] = useState('')
  const [cpRunning, setCpRunning] = useState(false)
  const [cpPolEnabled, setCpPolEnabled] = useState(false)
  const [cpPolStorageId, setCpPolStorageId] = useState('__local__')
  const [cpPolInterval, setCpPolInterval] = useState('24')
  const [cpPolRetention, setCpPolRetention] = useState('7')
  const [cpPolIncludeCerts, setCpPolIncludeCerts] = useState(true)
  const [cpSavingPolicy, setCpSavingPolicy] = useState(false)
  const [cpRestoringId, setCpRestoringId] = useState('')
  const [cpUploadingRestore, setCpUploadingRestore] = useState(false)
  const [cpRestoreResult, setCpRestoreResult] = useState<PlatformRestoreResult | null>(null)
  const restoreUploadRef = useRef<HTMLInputElement>(null)

  const load = async () => {
    try {
      const [s, stList, cpData] = await Promise.all([
        api.getSystemSettings().catch(() => null),
        api.listBackupStorages().catch(() => []),
        api.getPlatformBackups().catch(() => null),
      ])
      if (s) {
        setSys(s)
        setAcmeEmail(s.acme_email || '')
        setDnsProvider(s.dns01_provider || 'none')
        setRetentionDays(String(s.metrics_retention_days || 7))
        setAuditRetentionDays(String(s.audit_retention_days ?? 90))
      }
      setStorages(stList)
      if (cpData) {
        setCpBackup(cpData)
        setCpPolEnabled(cpData.policy.enabled)
        setCpPolStorageId(cpData.policy.storage_id || '__local__')
        setCpPolInterval(String(cpData.policy.interval_hours || 24))
        setCpPolRetention(String(cpData.policy.retention_count || 7))
        setCpPolIncludeCerts(cpData.policy.include_certs ?? true)
        setCpRunStorageId((prev) => (prev === '__local__' && cpData.policy.storage_id ? cpData.policy.storage_id : prev))
      }
    } catch {}
  }

  useEffect(() => {
    load()
  }, [])

  const handleSaveGateway = async (e: React.FormEvent) => {
    e.preventDefault()
    try {
      const parsedAuditDays = Number(auditRetentionDays)
      const normalizedAuditDays =
        parsedAuditDays === 0 ? 0 : Math.max(7, Math.min(3650, parsedAuditDays || 90))
      await api.updateSystemSettings({
        acme_email: acmeEmail,
        dns01_provider: dnsProvider,
        cf_api_token: cfToken,
        aliyun_access_key_id: aliKeyID,
        aliyun_access_key_secret: aliKeySecret,
        tencent_secret_id: txSecretID,
        tencent_secret_key: txSecretKey,
        metrics_retention_days: Math.max(1, Math.min(90, Number(retentionDays) || 7)),
        audit_retention_days: normalizedAuditDays,
      })
      toast.success(lang === 'zh' ? '系统与数据保留配置已保存生效' : 'Settings saved & applied')
      setCfToken('')
      setAliKeyID('')
      setAliKeySecret('')
      setTxSecretID('')
      setTxSecretKey('')
      await load()
    } catch (err: any) {
      toast.error(err?.message || 'Save failed')
    }
  }

  const handleCreateS3 = async (e: React.FormEvent) => {
    e.preventDefault()
    try {
      await api.createBackupStorage({
        name: s3Name,
        endpoint: s3Endpoint,
        region: s3Region,
        bucket: s3Bucket,
        prefix: s3Prefix,
        access_key: s3AK,
        secret_key: s3SK,
      })
      toast.success(lang === 'zh' ? 'S3 备份存储已加密保存' : 'S3 storage saved')
      setS3Open(false)
      setS3Name('')
      setS3Endpoint('')
      setS3Bucket('')
      setS3AK('')
      setS3SK('')
      await load()
    } catch (err: any) {
      toast.error(err?.message || 'Failed')
    }
  }

  const handleDeleteS3 = async (id: string) => {
    try {
      await api.deleteBackupStorage(id)
      toast.success(lang === 'zh' ? '存储配置已删除' : 'Storage deleted')
      await load()
    } catch (err: any) {
      toast.error(err?.message || 'Delete failed')
    }
  }

  const handleTestS3Draft = async () => {
    if (!s3Endpoint || !s3Bucket || !s3AK || !s3SK) {
      toast.error(lang === 'zh' ? '请先完整填写 Endpoint、Bucket、Access Key 与 Secret Key' : 'Fill Endpoint, Bucket, Access Key and Secret Key first')
      return
    }
    setTestingS3(true)
    try {
      await api.testBackupStorage({
        endpoint: s3Endpoint,
        region: s3Region,
        bucket: s3Bucket,
        access_key: s3AK,
        secret_key: s3SK,
      })
      toast.success(lang === 'zh' ? 'S3 存储连通性验证通过！' : 'S3 connection verified!')
    } catch (err: any) {
      toast.error(err?.message || (lang === 'zh' ? 'S3 连通性测试失败' : 'S3 test failed'))
    } finally {
      setTestingS3(false)
    }
  }

  const handleTestSavedS3 = async (id: string) => {
    setTestingStorageId(id)
    try {
      await api.testBackupStorage({ storage_id: id })
      toast.success(lang === 'zh' ? 'S3 存储连通正常' : 'S3 storage reachable')
    } catch (err: any) {
      toast.error(err?.message || 'S3 test failed')
    } finally {
      setTestingStorageId('')
    }
  }

  const handleInit2FA = async () => {
    try {
      const res = await api.setup2FA()
      setTotpSecret(res.secret)
      setTotpURI(res.uri)
    } catch (err: any) {
      toast.error(err?.message || 'Failed to initialize 2FA')
    }
  }

  const handleEnable2FA = async (e: React.FormEvent) => {
    e.preventDefault()
    try {
      await api.enable2FA(totpCode)
      toast.success(lang === 'zh' ? '双因素认证 (2FA) 已开启' : '2FA enabled successfully')
      setTotpSecret('')
      setTotpURI('')
      setTotpCode('')
      onUserUpdate()
    } catch (err: any) {
      toast.error(err?.message || 'Invalid code')
    }
  }

  const handleDisable2FA = async (e: React.FormEvent) => {
    e.preventDefault()
    try {
      await api.disable2FA(totpCode)
      toast.success(lang === 'zh' ? '已关闭双因素认证' : '2FA disabled')
      setTotpCode('')
      onUserUpdate()
    } catch (err: any) {
      toast.error(err?.message || 'Invalid code')
    }
  }

  const handleRunPlatformBackup = async (e: React.FormEvent) => {
    e.preventDefault()
    setCpRunning(true)
    try {
      const rec = await api.runPlatformBackupNow({
        storage_id: cpRunStorageId === '__local__' ? '' : cpRunStorageId,
        include_certs: cpRunIncludeCerts,
        note: cpRunNote.trim(),
      })
      toast.success(
        rec.remote_key
          ? lang === 'zh'
            ? `控制面数据备份完成并已上传至 S3 (${formatBytes(rec.size_bytes)})`
            : `Control-plane backup uploaded to S3 (${formatBytes(rec.size_bytes)})`
          : lang === 'zh'
            ? `控制面数据备份完成 (${formatBytes(rec.size_bytes)})`
            : `Control-plane backup created (${formatBytes(rec.size_bytes)})`,
      )
      setCpRunNote('')
      await load()
    } catch (err: any) {
      toast.error(err?.message || (lang === 'zh' ? '控制面备份失败' : 'Control-plane backup failed'))
      await load()
    } finally {
      setCpRunning(false)
    }
  }

  const handleSavePlatformPolicy = async (e: React.FormEvent) => {
    e.preventDefault()
    setCpSavingPolicy(true)
    try {
      await api.updatePlatformBackupPolicy({
        enabled: cpPolEnabled,
        storage_id: cpPolStorageId === '__local__' ? '' : cpPolStorageId,
        interval_hours: Math.max(1, Number(cpPolInterval) || 24),
        retention_count: Math.max(1, Number(cpPolRetention) || 7),
        include_certs: cpPolIncludeCerts,
      })
      toast.success(lang === 'zh' ? '控制面定时备份策略已保存' : 'Control-plane backup policy saved')
      await load()
    } catch (err: any) {
      toast.error(err?.message || 'Save failed')
    } finally {
      setCpSavingPolicy(false)
    }
  }

  const handleDeletePlatformBackup = async (rec: PlatformBackupRecord) => {
    if (!window.confirm(lang === 'zh' ? `确认删除控制面备份快照「${rec.filename}」？（将同步删除本地及 S3 副本）` : `Delete snapshot "${rec.filename}"?`)) return
    try {
      await api.deletePlatformBackup(rec.id)
      toast.success(lang === 'zh' ? '备份快照已删除' : 'Backup deleted')
      await load()
    } catch (err: any) {
      toast.error(err?.message || 'Delete failed')
    }
  }

  const allowPlatformRestore = (m: PlatformManifest) => {
    const files = Object.entries(m.files || {}).map(([name,size]) => name + ' (' + formatBytes(size) + ')')
    const summary = m.mode + ' / ' + m.db_dialect + '\n' + files.slice(0,100).join('\n') + (files.length > 100 ? '\n...' : '')
    if (m.mode !== 'full' || !m.has_database || !m.has_secret_key || m.db_dialect !== 'sqlite') {
      window.alert(summary + '\n' + (m.db_dialect === 'postgres' ? 'PostgreSQL: use offline restore-platform to a new empty database.' : 'This is not a full SQLite backup.'))
      return false
    }
    return window.confirm(summary + '\n' + (lang === 'zh' ? '\u786e\u8ba4\u6062\u590d\uff1f\u7cfb\u7edf\u5c06\u5148\u521b\u5efa\u5b89\u5168\u5907\u4efd\u3002' : 'Confirm restore? A safety backup must succeed before changes are staged.'))
  }

  const handleRestorePlatformBackup = async (rec: PlatformBackupRecord) => {
    setCpRestoringId(rec.id)
    try {
      const m = await api.inspectPlatformBackup(rec.id)
      if (!allowPlatformRestore(m)) return
      const res = await api.restorePlatformBackup(rec.id)
      setCpRestoreResult(res)
      toast.success(res.message)
      await load()
    } catch (err: any) {
      toast.error(err?.message || 'Restore failed')
    } finally {
      setCpRestoringId('')
    }
  }

  const handleUploadRestore = async (e: React.ChangeEvent<HTMLInputElement>) => {
    const file = e.target.files?.[0]
    e.target.value = ''
    if (!file) return
    setCpUploadingRestore(true)
    try {
      const m = await api.inspectPlatformBackupUpload(file)
      if (!allowPlatformRestore(m)) return
      const res = await api.restorePlatformBackupUpload(file)
      setCpRestoreResult(res)
      toast.success(res.message)
      await load()
    } catch (err: any) {
      toast.error(err?.message || 'Upload restore failed')
    } finally {
      setCpUploadingRestore(false)
    }
  }

  return (
    <div className="space-y-6">
      <div>
        <h1 className="text-xl font-semibold tracking-tight">{lang === 'zh' ? '系统设置与安全' : 'System Settings & Security'}</h1>
        <p className="text-xs text-muted-foreground mt-1">
          {lang === 'zh'
            ? '配置 DNS-01 泛域名证书、S3 对象存储目标、个人 TOTP 双因素认证 (2FA) 以及平台配置快照导出。'
            : 'Configure DNS-01 wildcard TLS, S3 backup destinations, TOTP 2FA security, and platform snapshots.'}
        </p>
      </div>

      <Tabs value={activeTab} onValueChange={(v) => setSearchParams({ tab: v })}>
        <TabsList className="h-9 flex-nowrap sm:h-auto sm:flex-wrap">
          <TabsTrigger value="gateway">
            <Globe className="h-3.5 w-3.5" /> {lang === 'zh' ? '反代与泛域名证书' : 'Proxy & DNS-01'}
          </TabsTrigger>
          <TabsTrigger value="mcp-ai">
            <Sparkles className="h-3.5 w-3.5 text-blue-400" /> {lang === 'zh' ? 'MCP 与 AI 助手' : 'MCP & AI'}
          </TabsTrigger>
          <TabsTrigger value="s3">
            <Cloud className="h-3.5 w-3.5" /> {lang === 'zh' ? 'S3 备份存储' : 'S3 Backups'} ({storages.length})
          </TabsTrigger>
          <TabsTrigger value="security">
            <ShieldCheck className="h-3.5 w-3.5" /> {lang === 'zh' ? '2FA 安全认证' : '2FA Security'}
          </TabsTrigger>
          <TabsTrigger value="snapshot">
            <HardDrive className="h-3.5 w-3.5" /> {lang === 'zh' ? '控制面数据备份' : 'Control Plane Backups'}
          </TabsTrigger>
        </TabsList>

        <TabsContent value="mcp-ai">
          <MCPAISettingsTab user={user} />
        </TabsContent>

        <TabsContent value="gateway" className="space-y-4">
          {sys && (
            <div className="grid grid-cols-2 sm:grid-cols-4 gap-3">
              <Card>
                <CardContent className="pt-4 font-mono">
                  <div className="text-[10px] text-muted-foreground uppercase">Control Plane</div>
                  <div className="mt-1 break-all text-sm font-semibold">v{sys.version} · {sys.db_dialect}</div>
                </CardContent>
              </Card>
              <Card>
                <CardContent className="pt-4 font-mono">
                  <div className="text-[10px] text-muted-foreground uppercase">Go Heap / Sys</div>
                  <div className="text-sm font-semibold mt-1 text-emerald-400">{sys.heap_alloc_mb} MB / {sys.sys_mem_mb} MB</div>
                </CardContent>
              </Card>
              <Card>
                <CardContent className="pt-4 font-mono">
                  <div className="text-[10px] text-muted-foreground uppercase">Goroutines</div>
                  <div className="text-sm font-semibold mt-1">{sys.goroutines}</div>
                </CardContent>
              </Card>
              <Card>
                <CardContent className="pt-4 font-mono">
                  <div className="text-[10px] text-muted-foreground uppercase">Proxy Listeners</div>
                  <div className="mt-1 break-all text-sm font-semibold">{sys.http_addr} / {sys.https_addr}</div>
                </CardContent>
              </Card>
            </div>
          )}

          <Card>
            <CardHeader>
              <CardTitle>{lang === 'zh' ? 'Let\'s Encrypt 与 DNS-01 泛域名证书设置' : 'ACME & DNS-01 Wildcard Certificate Settings'}</CardTitle>
              <CardDescription>
                {lang === 'zh'
                  ? '配置 Cloudflare API Token 后，可为 *.example.com 泛域名或内网节点自动签发并续期 HTTPS 证书。'
                  : 'Enable Cloudflare DNS-01 solver for automatic wildcard (*.example.com) TLS issuance.'}
              </CardDescription>
            </CardHeader>
            <CardContent>
              <form onSubmit={handleSaveGateway} className="space-y-4 max-w-lg">
                <div className="space-y-1.5">
                  <Label>{lang === 'zh' ? 'ACME 通知邮箱' : 'ACME Contact Email'}</Label>
                  <Input type="email" placeholder="ops@example.com" value={acmeEmail} onChange={(e) => setAcmeEmail(e.target.value)} />
                </div>
                <div className="space-y-1.5">
                  <Label>{lang === 'zh' ? 'DNS-01 验证服务商' : 'DNS-01 Challenge Provider'}</Label>
                  <Select value={dnsProvider} onValueChange={setDnsProvider}>
                    <SelectTrigger><SelectValue /></SelectTrigger>
                    <SelectContent>
                      <SelectItem value="none">{lang === 'zh' ? '默认 HTTP-01 / TLS-ALPN-01（无需 DNS Token）' : 'Default HTTP-01 / TLS-ALPN-01'}</SelectItem>
                      <SelectItem value="cloudflare">Cloudflare DNS-01 (支持 *.泛域名)</SelectItem>
                      <SelectItem value="aliyun">{lang === 'zh' ? '阿里云 DNS / Alidns DNS-01 (支持 *.泛域名)' : 'Aliyun DNS-01 (Wildcard)'}</SelectItem>
                      <SelectItem value="tencent">{lang === 'zh' ? '腾讯云 DNSPod DNS-01 (支持 *.泛域名)' : 'Tencent Cloud DNSPod DNS-01 (Wildcard)'}</SelectItem>
                    </SelectContent>
                  </Select>
                </div>
                {dnsProvider === 'cloudflare' && (
                  <div className="space-y-1.5">
                    <Label>
                      Cloudflare API Token (Zone:DNS:Edit)
                      {sys?.cf_token_set && <Badge variant="success" className="ml-2 text-[10px]">{lang === 'zh' ? '已配置' : 'Configured'}</Badge>}
                    </Label>
                    <Input
                      type="password"
                      className="font-mono"
                      placeholder={sys?.cf_token_set ? '留空保持原有密钥不变' : 'cf_api_token...'}
                      value={cfToken}
                      onChange={(e) => setCfToken(e.target.value)}
                    />
                  </div>
                )}
                {dnsProvider === 'aliyun' && (
                  <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                    <div className="space-y-1.5">
                      <Label>
                        Aliyun AccessKey ID
                        {sys?.aliyun_ak_set && <Badge variant="success" className="ml-2 text-[10px]">{lang === 'zh' ? '已配置' : 'Set'}</Badge>}
                      </Label>
                      <Input
                        className="font-mono"
                        placeholder={sys?.aliyun_ak_set ? '留空保持不变' : 'LTAI5t...'}
                        value={aliKeyID}
                        onChange={(e) => setAliKeyID(e.target.value)}
                      />
                    </div>
                    <div className="space-y-1.5">
                      <Label>Aliyun AccessKey Secret</Label>
                      <Input
                        type="password"
                        className="font-mono"
                        placeholder={sys?.aliyun_ak_set ? '留空保持不变' : 'AccessKey Secret'}
                        value={aliKeySecret}
                        onChange={(e) => setAliKeySecret(e.target.value)}
                      />
                    </div>
                  </div>
                )}
                {dnsProvider === 'tencent' && (
                  <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                    <div className="space-y-1.5">
                      <Label>
                        Tencent SecretId
                        {sys?.tencent_ak_set && <Badge variant="success" className="ml-2 text-[10px]">{lang === 'zh' ? '已配置' : 'Set'}</Badge>}
                      </Label>
                      <Input
                        className="font-mono"
                        placeholder={sys?.tencent_ak_set ? '留空保持不变' : 'AKID...'}
                        value={txSecretID}
                        onChange={(e) => setTxSecretID(e.target.value)}
                      />
                    </div>
                    <div className="space-y-1.5">
                      <Label>Tencent SecretKey</Label>
                      <Input
                        type="password"
                        className="font-mono"
                        placeholder={sys?.tencent_ak_set ? '留空保持不变' : 'SecretKey'}
                        value={txSecretKey}
                        onChange={(e) => setTxSecretKey(e.target.value)}
                      />
                    </div>
                  </div>
                )}

                <div className="pt-3 border-t border-border/60 space-y-2.5">
                  <Label>{lang === 'zh' ? '监控数据保留天数（默认 7 天，范围 1–90 天）' : 'Monitoring Data Retention (days, default 7)'}</Label>
                  <div className="flex flex-wrap items-center gap-2">
                    <Input
                      type="number"
                      min={1}
                      max={90}
                      className="w-24 font-mono"
                      value={retentionDays}
                      onChange={(e) => setRetentionDays(e.target.value)}
                    />
                    {[3, 7, 14, 30, 90].map((d) => (
                      <button
                        type="button"
                        key={d}
                        onClick={() => setRetentionDays(String(d))}
                        className={`rounded-md border px-2.5 py-1 text-xs font-mono cursor-pointer transition-colors ${
                          retentionDays === String(d)
                            ? 'border-foreground bg-accent text-foreground'
                            : 'border-border text-muted-foreground hover:text-foreground'
                        }`}
                      >
                        {d}{lang === 'zh' ? '天' : 'd'}
                      </button>
                    ))}
                  </div>
                  <p className="text-[11px] text-muted-foreground">
                    {lang === 'zh'
                      ? '超出保留天数的服务器、容器与应用历史指标将由后台每小时自动清理，保持 SQLite/PG 体积极轻量。'
                      : 'Host, container, and application metrics older than this threshold are automatically pruned hourly.'}
                  </p>
                </div>

                <div className="pt-3 border-t border-border/60 space-y-2.5">
                  <Label>{lang === 'zh' ? '审计日志保留天数（默认 90 天，填 0 表示永久保留）' : 'Audit Log Retention (days, default 90, 0 = forever)'}</Label>
                  <div className="flex flex-wrap items-center gap-2">
                    <Input
                      type="number"
                      min={0}
                      max={3650}
                      className="w-24 font-mono"
                      value={auditRetentionDays}
                      onChange={(e) => setAuditRetentionDays(e.target.value)}
                    />
                    {[30, 90, 180, 365, 0].map((d) => (
                      <button
                        type="button"
                        key={d}
                        onClick={() => setAuditRetentionDays(String(d))}
                        className={`rounded-md border px-2.5 py-1 text-xs font-mono cursor-pointer transition-colors ${
                          auditRetentionDays === String(d)
                            ? 'border-foreground bg-accent text-foreground'
                            : 'border-border text-muted-foreground hover:text-foreground'
                        }`}
                      >
                        {d === 0 ? (lang === 'zh' ? '永久' : 'Forever') : `${d}${lang === 'zh' ? '天' : 'd'}`}
                      </button>
                    ))}
                  </div>
                  <p className="text-[11px] text-muted-foreground">
                    {lang === 'zh'
                      ? '超出保留天数的历史审计记录将自动定期清理（设为 0 则永久留存，超级管理员也可在审计日志页手动清理）。'
                      : 'Audit entries older than this threshold are automatically pruned hourly (set 0 to retain indefinitely).'}
                  </p>
                </div>

                <Button type="submit" size="sm">
                  <Save className="h-3.5 w-3.5" /> {lang === 'zh' ? '保存并实时生效' : 'Save & Apply'}
                </Button>
              </form>
            </CardContent>
          </Card>
        </TabsContent>

        <TabsContent value="s3">
          <Card>
            <CardHeader className="flex flex-row flex-wrap items-center justify-between gap-3">
              <div className="min-w-0">
                <CardTitle>{lang === 'zh' ? 'S3 兼容对象存储目标' : 'S3-Compatible Backup Destinations'}</CardTitle>
                <CardDescription>
                  {lang === 'zh' ? '支持 Cloudflare R2、AWS S3、MinIO 与阿里云 OSS，供托管数据库定时备份上传。' : 'Supports Cloudflare R2, AWS S3, MinIO, and Aliyun OSS.'}
                </CardDescription>
              </div>
              <Dialog open={s3Open} onOpenChange={setS3Open}>
                <DialogTrigger asChild>
                  <Button size="sm"><Plus className="h-3.5 w-3.5" /> {lang === 'zh' ? '添加 S3 存储' : 'Add S3 Storage'}</Button>
                </DialogTrigger>
                <DialogContent>
                  <DialogHeader>
                    <DialogTitle>{lang === 'zh' ? '配置 S3 备份存储' : 'Add S3 Storage'}</DialogTitle>
                    <DialogDescription>{lang === 'zh' ? 'Secret Key 将使用 AES-256-GCM 加密落盘。' : 'Secret Key is encrypted at rest.'}</DialogDescription>
                  </DialogHeader>
                  <form onSubmit={handleCreateS3} className="space-y-3">
                    <div className="space-y-1">
                      <Label>{lang === 'zh' ? '名称' : 'Name'}</Label>
                      <Input placeholder="Cloudflare R2 Backups" value={s3Name} onChange={(e) => setS3Name(e.target.value)} required />
                    </div>
                    <div className="space-y-1">
                      <Label>Endpoint URL</Label>
                      <Input className="font-mono" placeholder="https://<account>.r2.cloudflarestorage.com" value={s3Endpoint} onChange={(e) => setS3Endpoint(e.target.value)} required />
                      <p className="text-[10px] text-muted-foreground">
                        {lang === 'zh'
                          ? '支持 Cloudflare R2、MinIO、RustFS、AWS S3、阿里云 OSS（oss-cn-xxx.aliyuncs.com）、腾讯云 COS（cos.ap-xxx.myqcloud.com）；点击测试连通性将同时验证读取与 PUT 写入。'
                          : 'Supports Cloudflare R2, MinIO, AWS S3, Aliyun OSS, Tencent COS. Test checks both read and PUT write.'}
                      </p>
                    </div>
                    <div className="grid grid-cols-1 gap-2 sm:grid-cols-3">
                      <div className="space-y-1">
                        <Label>Bucket</Label>
                        <Input className="font-mono" value={s3Bucket} onChange={(e) => setS3Bucket(e.target.value)} required />
                      </div>
                      <div className="space-y-1">
                        <Label>Region</Label>
                        <Input className="font-mono" value={s3Region} onChange={(e) => setS3Region(e.target.value)} />
                      </div>
                      <div className="space-y-1">
                        <Label>Prefix</Label>
                        <Input className="font-mono" value={s3Prefix} onChange={(e) => setS3Prefix(e.target.value)} />
                      </div>
                    </div>
                    <div className="grid grid-cols-1 gap-2 sm:grid-cols-2">
                      <div className="space-y-1">
                        <Label>Access Key</Label>
                        <Input className="font-mono" value={s3AK} onChange={(e) => setS3AK(e.target.value)} required />
                      </div>
                      <div className="space-y-1">
                        <Label>Secret Key</Label>
                        <Input type="password" value={s3SK} onChange={(e) => setS3SK(e.target.value)} required />
                      </div>
                    </div>
                    <DialogFooter className="gap-2">
                      <Button type="button" variant="outline" disabled={testingS3} onClick={handleTestS3Draft}>
                        {testingS3 ? (lang === 'zh' ? '测试中...' : 'Testing...') : lang === 'zh' ? '测试连通性' : 'Test Connection'}
                      </Button>
                      <Button type="submit">{lang === 'zh' ? '保存存储' : 'Save'}</Button>
                    </DialogFooter>
                  </form>
                </DialogContent>
              </Dialog>
            </CardHeader>
            <CardContent>
              {storages.length === 0 ? (
                <div className="py-10 text-center text-xs text-muted-foreground">
                  {lang === 'zh' ? '尚未配置外部 S3 存储（未配置时数据库备份默认保存在本地磁盘）。' : 'No external S3 storages configured (backups default to local disk).'}
                </div>
              ) : (
                <Table>
                  <TableHeader>
                    <TableRow>
                      <TableHead>{lang === 'zh' ? '名称' : 'Name'}</TableHead>
                      <TableHead>Endpoint</TableHead>
                      <TableHead>Bucket / Prefix</TableHead>
                      <TableHead className="text-right">{lang === 'zh' ? '操作' : 'Action'}</TableHead>
                    </TableRow>
                  </TableHeader>
                  <TableBody>
                    {storages.map((st) => (
                      <TableRow key={st.id}>
                        <TableCell className="font-medium">{st.name}</TableCell>
                        <TableCell className="font-mono text-muted-foreground">{st.endpoint}</TableCell>
                        <TableCell className="font-mono text-sky-400">{st.bucket}/{st.prefix}</TableCell>
                        <TableCell className="text-right">
                          <div className="inline-flex items-center gap-1">
                            <Button
                              variant="outline"
                              size="sm"
                              className="h-7 px-2 text-[11px]"
                              disabled={testingStorageId === st.id}
                              onClick={() => handleTestSavedS3(st.id)}
                            >
                              {testingStorageId === st.id ? '...' : lang === 'zh' ? '测试' : 'Test'}
                            </Button>
                            <Button variant="ghost" size="icon" className="h-7 w-7 text-rose-400" onClick={() => handleDeleteS3(st.id)}>
                              <Trash2 className="h-3.5 w-3.5" />
                            </Button>
                          </div>
                        </TableCell>
                      </TableRow>
                    ))}
                  </TableBody>
                </Table>
              )}
            </CardContent>
          </Card>
        </TabsContent>

        <TabsContent value="security">
          <Card className="max-w-lg">
            <CardHeader>
              <CardTitle className="flex flex-wrap items-center gap-2">
                <Lock className="h-4 w-4 text-emerald-400" />
                {lang === 'zh' ? '双因素认证 (TOTP 2FA)' : 'Two-Factor Authentication (TOTP)'}
                <Badge variant={user.totp_enabled ? 'success' : 'secondary'}>
                  {user.totp_enabled ? (lang === 'zh' ? '已开启' : 'Enabled') : lang === 'zh' ? '未开启' : 'Disabled'}
                </Badge>
              </CardTitle>
              <CardDescription>
                {lang === 'zh'
                  ? '支持 Google Authenticator、1Password、Bitwarden、Apple 密码等所有 RFC 6238 动态口令应用。'
                  : 'Compatible with Google Authenticator, 1Password, Bitwarden, and any RFC 6238 TOTP app.'}
              </CardDescription>
            </CardHeader>
            <CardContent className="space-y-4">
              {user.totp_enabled ? (
                <form onSubmit={handleDisable2FA} className="space-y-3">
                  <div className="space-y-1.5">
                    <Label>{lang === 'zh' ? '输入当前 6 位动态验证码以关闭 2FA' : 'Enter 6-digit code to disable 2FA'}</Label>
                    <Input className="font-mono tracking-widest max-w-[200px]" maxLength={6} placeholder="123456" value={totpCode} onChange={(e) => setTotpCode(e.target.value)} required />
                  </div>
                  <Button type="submit" size="sm" variant="destructive">
                    {lang === 'zh' ? '关闭双因素认证' : 'Disable 2FA'}
                  </Button>
                </form>
              ) : !totpSecret ? (
                <Button size="sm" onClick={handleInit2FA}>
                  <ShieldCheck className="h-3.5 w-3.5" /> {lang === 'zh' ? '生成 2FA 绑定密钥' : 'Setup 2FA Secret'}
                </Button>
              ) : (
                <form onSubmit={handleEnable2FA} className="space-y-3.5">
                  <div className="space-y-1.5 rounded-lg border border-border bg-secondary/40 p-3 font-mono text-xs">
                    <div className="text-[10px] text-muted-foreground uppercase">Secret Key (Base32)</div>
                    <div className="flex flex-wrap items-center justify-between gap-2">
                      <span className="break-all font-semibold tracking-wider text-emerald-400">{totpSecret}</span>
                      <Button
                        type="button"
                        size="sm"
                        variant="ghost"
                        onClick={() => {
                          navigator.clipboard.writeText(totpSecret)
                          toast.success(lang === 'zh' ? '密钥已复制' : 'Secret copied')
                        }}
                      >
                        <Copy className="h-3.5 w-3.5" />
                      </Button>
                    </div>
                    <div className="text-[10px] text-muted-foreground pt-1 break-all">{totpURI}</div>
                  </div>
                  <div className="space-y-1.5">
                    <Label>{lang === 'zh' ? '在认证器添加后，输入 6 位验证码确认激活' : 'Enter 6-digit code to activate'}</Label>
                    <Input className="font-mono tracking-widest max-w-[200px]" maxLength={6} placeholder="000000" value={totpCode} onChange={(e) => setTotpCode(e.target.value)} required />
                  </div>
                  <Button type="submit" size="sm">{lang === 'zh' ? '验证并启用 2FA' : 'Verify & Enable 2FA'}</Button>
                </form>
              )}
            </CardContent>
          </Card>
        </TabsContent>

        <TabsContent value="snapshot" className="space-y-4">
          {/* Overview KPI Cards */}
          <div className="grid grid-cols-2 gap-3 sm:grid-cols-4">
            <Card>
              <CardContent className="pt-4 font-mono">
                <div className="text-[10px] text-muted-foreground uppercase">{lang === 'zh' ? '控制面数据库' : 'Control Plane DB'}</div>
                <div className="mt-1 text-sm font-semibold">
                  {cpBackup?.db_dialect || sys?.db_dialect || 'sqlite'}
                  {cpBackup?.db_size_bytes ? ` · ${formatBytes(cpBackup.db_size_bytes)}` : ''}
                </div>
              </CardContent>
            </Card>
            <Card>
              <CardContent className="pt-4 font-mono">
                <div className="text-[10px] text-muted-foreground uppercase">{lang === 'zh' ? '定时自动备份' : 'Scheduled Backup'}</div>
                <div className="mt-1 flex items-center gap-1.5 text-sm font-semibold">
                  <Badge variant={cpBackup?.policy.enabled ? 'success' : 'secondary'} className="text-[10px]">
                    {cpBackup?.policy.enabled ? (lang === 'zh' ? '已启用' : 'Enabled') : (lang === 'zh' ? '未开启' : 'Off')}
                  </Badge>
                  {cpBackup?.policy.enabled && (
                    <span className="text-xs text-muted-foreground">每 {cpBackup.policy.interval_hours}h</span>
                  )}
                </div>
              </CardContent>
            </Card>
            <Card>
              <CardContent className="pt-4 font-mono">
                <div className="text-[10px] text-muted-foreground uppercase">{lang === 'zh' ? '最近一次备份' : 'Last Backup'}</div>
                <div className="mt-1 text-xs font-semibold truncate">
                  {cpBackup?.policy.last_run_at ? formatDateTime(cpBackup.policy.last_run_at, lang) : (lang === 'zh' ? '暂无记录' : 'Never')}
                </div>
              </CardContent>
            </Card>
            <Card>
              <CardContent className="pt-4 font-mono">
                <div className="text-[10px] text-muted-foreground uppercase">{lang === 'zh' ? '历史快照数' : 'Snapshots'}</div>
                <div className="mt-1 text-sm font-semibold text-sky-400">
                  {cpBackup?.records.length ?? 0}
                  {cpBackup?.records.some((r) => !!r.remote_key) && (
                    <span className="ml-1.5 text-[11px] text-emerald-400">
                      ({cpBackup.records.filter((r) => !!r.remote_key).length} S3)
                    </span>
                  )}
                </div>
              </CardContent>
            </Card>
          </div>

          {cpRestoreResult && (
            <div className="rounded-lg border border-emerald-500/40 bg-emerald-500/10 p-3.5 text-xs space-y-1.5">
              <div className="font-semibold text-emerald-400">{cpRestoreResult.message}</div>
              <div className="font-mono text-[11px] text-muted-foreground flex flex-wrap gap-3">
                {cpRestoreResult.restored_db && <span>DB: 已暂存待切换</span>}
                {cpRestoreResult.restored_secret_key && <span>密钥: 已暂存待切换</span>}
                <span>Stacks: {cpRestoreResult.restored_stacks} 个文件</span>
                <span>Certs: {cpRestoreResult.restored_certs} 个文件</span>
                {cpRestoreResult.pre_backup_filename && <span>应急快照: {cpRestoreResult.pre_backup_filename}</span>}
              </div>
              {cpRestoreResult.requires_restart && (
                <div className="text-[11px] text-amber-400">
                  {lang === 'zh'
                    ? '请在宿主机执行 docker restart tinypass 重启控制面容器，启动时将自动完成数据库与加密主密钥的原子切换。'
                    : 'Run `docker restart tinypass` on the control plane host to atomically apply the restored database and secret key.'}
                </div>
              )}
            </div>
          )}

          {user.global_role !== 'owner' && (
            <div className="rounded-lg border border-amber-500/30 bg-amber-500/5 p-3 text-xs text-amber-400">
              {lang === 'zh'
                ? '安全提示：控制面快照包含主加密密钥与全量数据库配置，仅超级管理员 (Owner) 可执行备份、下载、修改策略及恢复操作。'
                : 'Owner permission is required to run, download, configure, or restore control-plane backups.'}
            </div>
          )}

          {/* Manual Backup + Scheduled Policy */}
          <div className="grid grid-cols-1 gap-4 lg:grid-cols-2">
            <Card>
              <CardHeader>
                <CardTitle className="flex items-center gap-2">
                  <Database className="h-4 w-4 text-sky-400" />
                  {lang === 'zh' ? '立即备份控制面数据' : 'Run Control-Plane Backup Now'}
                </CardTitle>
                <CardDescription>
                  {lang === 'zh'
                    ? '打包控制面 SQLite/PG 数据库热快照、AES 加密主密钥 (.secret_key)、Compose 编排目录与可选 HTTPS 证书。'
                    : 'Archives hot database snapshot, master secret key, Compose stacks, and optional ACME certificates.'}
                </CardDescription>
              </CardHeader>
              <CardContent>
                <form onSubmit={handleRunPlatformBackup} className="space-y-3.5">
                  <div className="space-y-1.5">
                    <Label>{lang === 'zh' ? '存储目标' : 'Destination'}</Label>
                    <Select value={cpRunStorageId} onValueChange={setCpRunStorageId}>
                      <SelectTrigger><SelectValue /></SelectTrigger>
                      <SelectContent>
                        <SelectItem value="__local__">{lang === 'zh' ? '仅保存至控制面本地磁盘' : 'Local Control-Plane Disk Only'}</SelectItem>
                        {storages.map((st) => (
                          <SelectItem key={st.id} value={st.id}>
                            S3 · {st.name} ({st.bucket})
                          </SelectItem>
                        ))}
                      </SelectContent>
                    </Select>
                  </div>
                  <div className="space-y-1.5">
                    <Label>{lang === 'zh' ? '快照备注（可选）' : 'Note (optional)'}</Label>
                    <Input
                      placeholder={lang === 'zh' ? '例如：升级前备份 / 迁移前全量快照' : 'e.g. Pre-upgrade snapshot'}
                      value={cpRunNote}
                      onChange={(e) => setCpRunNote(e.target.value)}
                    />
                  </div>
                  <div className="flex items-center justify-between rounded-md border border-border px-3 py-2">
                    <div className="text-xs">
                      <div className="font-medium">{lang === 'zh' ? '包含 HTTPS / ACME 证书目录 (certs/)' : 'Include TLS Certificates (certs/)'}</div>
                      <div className="text-[11px] text-muted-foreground">{lang === 'zh' ? '换机恢复时可避免重复触发 Let\'s Encrypt 频控' : 'Avoids Let\'s Encrypt rate limits on migration'}</div>
                    </div>
                    <Switch checked={cpRunIncludeCerts} onCheckedChange={setCpRunIncludeCerts} />
                  </div>
                  <div className="flex flex-wrap items-center gap-2 pt-1">
                    <Button type="submit" size="sm" disabled={cpRunning || user.global_role !== 'owner'}>
                      {cpRunning ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <HardDrive className="h-3.5 w-3.5" />}
                      {cpRunning ? (lang === 'zh' ? '正在备份...' : 'Backing up...') : (lang === 'zh' ? '立即备份并归档' : 'Create Backup Now')}
                    </Button>
                    <Button asChild size="sm" variant="outline">
                      <a href="/api/v1/system/backup/download" download>
                        <Download className="h-3.5 w-3.5" /> {lang === 'zh' ? '直接导出下载 (.tar.gz)' : 'Direct Export (.tar.gz)'}
                      </a>
                    </Button>
                    <Button asChild size="sm" variant="outline">
                      <a href="/api/v1/system/backup/download?mode=files_only" download>
                        <Download className="h-3.5 w-3.5" /> {lang === 'zh' ? '\u4ec5\u6587\u4ef6\u5bfc\u51fa\uff08\u65e0\u6570\u636e\u5e93\uff09' : 'Files only (no database)'}
                      </a>
                    </Button>

                  </div>
                </form>
              </CardContent>
            </Card>

            <Card>
              <CardHeader>
                <CardTitle className="flex items-center gap-2">
                  <Clock className="h-4 w-4 text-emerald-400" />
                  {lang === 'zh' ? '定时自动备份策略' : 'Scheduled Auto-Backup Policy'}
                </CardTitle>
                <CardDescription>
                  {lang === 'zh'
                    ? '按周期自动备份控制面数据并自动轮转清理旧快照，推荐绑定外部 S3 存储实现异地容灾。'
                    : 'Automatically backs up control-plane data on schedule with retention pruning and optional off-site S3 sync.'}
                </CardDescription>
              </CardHeader>
              <CardContent>
                <form onSubmit={handleSavePlatformPolicy} className="space-y-3.5">
                  <div className="flex items-center justify-between rounded-md border border-border px-3 py-2">
                    <Label className="text-xs font-medium cursor-pointer">{lang === 'zh' ? '启用控制面定时自动备份' : 'Enable Scheduled Control-Plane Backups'}</Label>
                    <Switch checked={cpPolEnabled} onCheckedChange={setCpPolEnabled} />
                  </div>
                  <div className="space-y-1.5">
                    <Label>{lang === 'zh' ? '自动备份存储目标' : 'Target Storage'}</Label>
                    <Select value={cpPolStorageId} onValueChange={setCpPolStorageId}>
                      <SelectTrigger><SelectValue /></SelectTrigger>
                      <SelectContent>
                        <SelectItem value="__local__">{lang === 'zh' ? '仅本地磁盘' : 'Local Disk Only'}</SelectItem>
                        {storages.map((st) => (
                          <SelectItem key={st.id} value={st.id}>
                            S3 · {st.name} ({st.bucket})
                          </SelectItem>
                        ))}
                      </SelectContent>
                    </Select>
                  </div>
                  <div className="grid grid-cols-2 gap-3">
                    <div className="space-y-1.5">
                      <Label>{lang === 'zh' ? '备份周期' : 'Interval'}</Label>
                      <Select value={cpPolInterval} onValueChange={setCpPolInterval}>
                        <SelectTrigger><SelectValue /></SelectTrigger>
                        <SelectContent>
                          <SelectItem value="6">{lang === 'zh' ? '每 6 小时' : 'Every 6h'}</SelectItem>
                          <SelectItem value="12">{lang === 'zh' ? '每 12 小时' : 'Every 12h'}</SelectItem>
                          <SelectItem value="24">{lang === 'zh' ? '每天 (24h)' : 'Daily (24h)'}</SelectItem>
                          <SelectItem value="72">{lang === 'zh' ? '每 3 天' : 'Every 3d'}</SelectItem>
                          <SelectItem value="168">{lang === 'zh' ? '每周 (168h)' : 'Weekly (168h)'}</SelectItem>
                        </SelectContent>
                      </Select>
                    </div>
                    <div className="space-y-1.5">
                      <Label>{lang === 'zh' ? '保留份数' : 'Retention'}</Label>
                      <Input type="number" min={1} max={100} className="font-mono" value={cpPolRetention} onChange={(e) => setCpPolRetention(e.target.value)} />
                    </div>
                  </div>
                  <div className="flex items-center justify-between">
                    <Label className="text-xs">{lang === 'zh' ? '自动备份包含 TLS 证书 (certs/)' : 'Include TLS certs'}</Label>
                    <Switch checked={cpPolIncludeCerts} onCheckedChange={setCpPolIncludeCerts} />
                  </div>
                  <div className="flex items-center justify-between gap-2 pt-1">
                    <Button type="submit" size="sm" disabled={cpSavingPolicy || user.global_role !== 'owner'}>
                      <Save className="h-3.5 w-3.5" /> {lang === 'zh' ? '保存定时策略' : 'Save Policy'}
                    </Button>
                    {cpBackup?.next_run_at ? (
                      <span className="font-mono text-[11px] text-muted-foreground">
                        {lang === 'zh' ? '下次执行: ' : 'Next: '}{formatDateTime(cpBackup.next_run_at, lang)}
                      </span>
                    ) : null}
                  </div>
                </form>
              </CardContent>
            </Card>
          </div>

          {/* Snapshot History & Restore */}
          <Card>
            <CardHeader className="flex flex-row flex-wrap items-center justify-between gap-3">
              <div>
                <CardTitle>{lang === 'zh' ? '控制面历史备份快照' : 'Control-Plane Backup History'}</CardTitle>
                <CardDescription>
                  {lang === 'zh'
                    ? '支持下载（本地不存在时自动从 S3 代理拉取）、一键恢复以及上传离线快照包恢复。'
                    : 'Download from local disk or S3, restore from any snapshot, or upload an external .tar.gz snapshot.'}
                </CardDescription>
              </div>
              <div className="flex items-center gap-2">
                <input ref={restoreUploadRef} type="file" accept=".tar.gz,.tgz,application/gzip" className="hidden" onChange={handleUploadRestore} />
                <Button
                  size="sm"
                  variant="outline"
                  disabled={cpUploadingRestore || user.global_role !== 'owner'}
                  onClick={() => restoreUploadRef.current?.click()}
                >
                  {cpUploadingRestore ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Upload className="h-3.5 w-3.5" />}
                  {lang === 'zh' ? '上传快照包恢复' : 'Restore from File'}
                </Button>
                <Button size="sm" variant="ghost" onClick={load}>
                  <RefreshCw className="h-3.5 w-3.5" />
                </Button>
              </div>
            </CardHeader>
            <CardContent>
              {!cpBackup?.records?.length ? (
                <div className="py-10 text-center text-xs text-muted-foreground">
                  <HardDrive className="mx-auto h-6 w-6 mb-2 opacity-40" />
                  {lang === 'zh' ? '暂无已归档的控制面备份快照，点击上方「立即备份并归档」生成第一份快照。' : 'No control-plane backup snapshots yet.'}
                </div>
              ) : (
                <Table>
                  <TableHeader>
                    <TableRow>
                      <TableHead>{lang === 'zh' ? '快照文件 / 备注' : 'Snapshot / Note'}</TableHead>
                      <TableHead>{lang === 'zh' ? '触发方式 / 存储' : 'Trigger / Storage'}</TableHead>
                      <TableHead>{lang === 'zh' ? '体积' : 'Size'}</TableHead>
                      <TableHead>{lang === 'zh' ? '状态' : 'Status'}</TableHead>
                      <TableHead>{lang === 'zh' ? '创建时间' : 'Created'}</TableHead>
                      <TableHead className="text-right">{lang === 'zh' ? '操作' : 'Action'}</TableHead>
                    </TableRow>
                  </TableHeader>
                  <TableBody>
                    {cpBackup.records.map((rec) => (
                      <TableRow key={rec.id} className="text-xs">
                        <TableCell>
                          <div className="font-mono font-medium">{rec.filename}</div>
                          {rec.note && <div className="text-[11px] text-muted-foreground mt-0.5">{rec.note}</div>}
                          {rec.error_msg && <div className="text-[11px] text-rose-400 mt-0.5 break-all">{rec.error_msg}</div>}
                        </TableCell>
                        <TableCell>
                          <div className="flex flex-wrap items-center gap-1">
                            <Badge variant="outline" className="text-[10px]">
                              {rec.trigger_type === 'scheduled'
                                ? lang === 'zh' ? '定时' : 'Scheduled'
                                : rec.trigger_type === 'pre_restore'
                                  ? lang === 'zh' ? '恢复前应急' : 'Pre-Restore'
                                  : lang === 'zh' ? '手动' : 'Manual'}
                            </Badge>
                            {rec.remote_key ? (
                              <Badge variant="info" className="text-[10px]">
                                S3{rec.storage_name ? ` · ${rec.storage_name}` : ''}
                              </Badge>
                            ) : (
                              <Badge variant="secondary" className="text-[10px]">{lang === 'zh' ? '本地' : 'Local'}</Badge>
                            )}
                            {rec.includes_certs && <Badge variant="outline" className="text-[10px]">+certs</Badge>}
                          </div>
                        </TableCell>
                        <TableCell className="font-mono whitespace-nowrap">
                          {rec.size_bytes > 0 ? formatBytes(rec.size_bytes) : '—'}
                        </TableCell>
                        <TableCell>
                          <Badge variant={rec.status === 'success' ? 'success' : rec.status === 'failed' ? 'destructive' : 'warning'} className="text-[10px]">
                            {rec.status === 'success' ? (lang === 'zh' ? '成功' : 'Success') : rec.status === 'failed' ? (lang === 'zh' ? '失败' : 'Failed') : (lang === 'zh' ? '进行中' : 'Running')}
                          </Badge>
                        </TableCell>
                        <TableCell className="font-mono text-muted-foreground whitespace-nowrap">
                          {formatDateTime(rec.created_at, lang)}
                        </TableCell>
                        <TableCell className="text-right whitespace-nowrap">
                          <div className="inline-flex items-center gap-1">
                            {rec.status === 'success' && (
                              <>
                                <a
                                  href={`/api/v1/system/backups/${rec.id}/download`}
                                  className="inline-flex h-7 items-center gap-1 rounded-md border border-border px-2 text-[11px] hover:bg-muted"
                                  title={lang === 'zh' ? '下载快照' : 'Download'}
                                >
                                  <Download className="h-3 w-3" /> {lang === 'zh' ? '下载' : 'Download'}
                                </a>
                                <Button
                                  variant="outline"
                                  size="sm"
                                  className="h-7 px-2 text-[11px]"
                                  disabled={cpRestoringId === rec.id || user.global_role !== 'owner'}
                                  onClick={() => handleRestorePlatformBackup(rec)}
                                >
                                  {cpRestoringId === rec.id ? <Loader2 className="h-3 w-3 animate-spin" /> : <RotateCcw className="h-3 w-3" />}
                                  {lang === 'zh' ? '恢复' : 'Restore'}
                                </Button>
                              </>
                            )}
                            <Button
                              variant="ghost"
                              size="icon"
                              className="h-7 w-7 text-rose-400"
                              disabled={user.global_role !== 'owner'}
                              onClick={() => handleDeletePlatformBackup(rec)}
                            >
                              <Trash2 className="h-3.5 w-3.5" />
                            </Button>
                          </div>
                        </TableCell>
                      </TableRow>
                    ))}
                  </TableBody>
                </Table>
              )}
            </CardContent>
          </Card>
        </TabsContent>
      </Tabs>
    </div>
  )
}
