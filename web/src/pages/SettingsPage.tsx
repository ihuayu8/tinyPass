import React, { useEffect, useState } from 'react'
import { useSearchParams } from 'react-router-dom'
import { toast } from 'sonner'
import { Cloud, Copy, Download, Globe, HardDrive, Lock, Plus, Save, ShieldCheck, Sparkles, Trash2 } from 'lucide-react'
import { api, type BackupStorage, type SystemSettings, type User } from '@/lib/api'
import { useI18n } from '@/lib/i18n'
import { Badge, Button, Card, CardContent, CardDescription, CardHeader, CardTitle, Input, Label } from '@/components/ui/primitives'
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

  const load = async () => {
    try {
      const [s, stList] = await Promise.all([
        api.getSystemSettings().catch(() => null),
        api.listBackupStorages().catch(() => []),
      ])
      if (s) {
        setSys(s)
        setAcmeEmail(s.acme_email || '')
        setDnsProvider(s.dns01_provider || 'none')
        setRetentionDays(String(s.metrics_retention_days || 7))
        setAuditRetentionDays(String(s.audit_retention_days ?? 90))
      }
      setStorages(stList)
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
            <HardDrive className="h-3.5 w-3.5" /> {lang === 'zh' ? '平台自备份迁移' : 'Platform Backup'}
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

        <TabsContent value="snapshot">
          <Card className="max-w-xl">
            <CardHeader>
              <CardTitle>{lang === 'zh' ? '平台完整配置与状态一键导出' : 'Platform Self-Backup & Migration Snapshot'}</CardTitle>
              <CardDescription>
                {lang === 'zh'
                  ? '打包 SQLite 一致性在线热快照（VACUUM INTO）、加密主密钥及所有 Compose 编排文件为 .tar.gz，换机解压即可分钟级恢复控制平面。'
                  : 'Downloads a consistent hot SQLite snapshot, master secret key, and all Compose stacks as a single .tar.gz archive.'}
              </CardDescription>
            </CardHeader>
            <CardContent className="space-y-4">
              <div className="rounded-lg border border-amber-500/30 bg-amber-500/5 p-3 text-xs text-amber-400">
                {lang === 'zh'
                  ? '安全提示：该快照包含主加密密钥与数据库配置，请妥善保存在离线或加密存储中（仅超级管理员 Owner 可下载）。'
                  : 'Security note: Archive contains master encryption key and database state. Owner permission required.'}
              </div>
              <Button asChild size="sm">
                <a href="/api/v1/system/backup/download" download>
                  <Download className="h-3.5 w-3.5" /> {lang === 'zh' ? '下载控制平面完整快照 (.tar.gz)' : 'Download Platform Snapshot (.tar.gz)'}
                </a>
              </Button>
            </CardContent>
          </Card>
        </TabsContent>
      </Tabs>
    </div>
  )
}
