import React, { useEffect, useState } from 'react'
import { Link } from 'react-router-dom'
import { toast } from 'sonner'
import { ArrowUpRight, Copy, Key, Plus, ScrollText, ShieldCheck, Trash2, UserPlus } from 'lucide-react'
import { api, type APIToken, type User, type Service } from '@/lib/api'
import { formatDateTime, formatRelativeTime } from '@/lib/utils'
import { useI18n } from '@/lib/i18n'
import { Badge, Button, Card, CardContent, CardDescription, CardHeader, CardTitle, Input, Label } from '@/components/ui/primitives'
import { AuditLogsPanel } from '@/components/AuditLogsPanel'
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

export function UsersPage() {
  const { lang, t } = useI18n()
  const [users, setUsers] = useState<User[]>([])
  const [tokens, setTokens] = useState<APIToken[]>([])
  const [auditTotal, setAuditTotal] = useState<number>(0)

  const [userOpen, setUserOpen] = useState(false)
  const [uName, setUName] = useState('')
  const [uEmail, setUEmail] = useState('')
  const [uPass, setUPass] = useState('')
  const [uRole, setURole] = useState<'admin' | 'member'>('member')

  const [tokenName, setTokenName] = useState('')
  const [tokenService, setTokenService] = useState('all')
  const [tokenMode, setTokenMode] = useState<'scoped' | 'full'>('scoped')
  const [tokenPermissions, setTokenPermissions] = useState<string[]>(['inspect'])
  const [tokenConfirm, setTokenConfirm] = useState(true)
  const [tokenServices, setTokenServices] = useState<Service[]>([])
  const [newTokenPlain, setNewTokenPlain] = useState('')

  const load = async () => {
    try {
      const [u, tList, a] = await Promise.all([
        api.listUsers(),
        api.listTokens(),
        api.listAuditLogs({ page: 1, page_size: 1 }),
      ])
      setUsers(u)
      setTokens(tList)
      setAuditTotal(a.total)
    } catch {}
  }

  useEffect(() => {
    load()
    api.listServices().then(setTokenServices).catch(() => {})
  }, [])

  const handleCreateUser = async (e: React.FormEvent) => {
    e.preventDefault()
    try {
      await api.createUser({ email: uEmail, name: uName, password: uPass, global_role: uRole })
      toast.success(lang === 'zh' ? `用户 ${uEmail} 创建成功` : `User ${uEmail} created`)
      setUserOpen(false)
      setUName('')
      setUEmail('')
      setUPass('')
      await load()
    } catch (err: any) {
      toast.error(err?.message || 'Failed')
    }
  }

  const handleRoleChange = async (u: User, nextRole: string) => {
    try {
      await api.updateUser(u.id, { global_role: nextRole, disabled: u.disabled })
      toast.success(lang === 'zh' ? '角色已更新' : 'Role updated')
      await load()
    } catch (err: any) {
      toast.error(err?.message || 'Update failed')
    }
  }

  const handleDeleteUser = async (u: User) => {
    if (!confirm(`${t('users.confirmDelete')} (${u.email})`)) return
    try {
      await api.deleteUser(u.id)
      toast.success(lang === 'zh' ? '用户已删除' : 'User deleted')
      await load()
    } catch (err: any) {
      toast.error(err?.message || 'Delete failed')
    }
  }

  const handleCreateToken = async (e: React.FormEvent) => {
    e.preventDefault()
    try {
      if (tokenMode === 'full' && !confirm(lang === 'zh' ? '确认创建完整用户权限令牌?' : 'Create a token with all of your account permissions?')) return
      const target = tokenService === 'all' ? undefined : tokenService
      const res = await api.createToken({ name: tokenName || 'CI/CD Token', expires_in_days: 90, scope: tokenMode, ...(tokenMode === 'scoped' ? { service_id: target, permissions: target ? tokenPermissions : ['inspect'], require_confirmation: !!target && tokenConfirm } : {}) })
      setNewTokenPlain(res.plaintext)
      setTokenName('')
      toast.success(lang === 'zh' ? 'API 令牌已生成，请立即复制保存（此后不再展示明文）' : 'API token created — copy it now.')
      await load()
    } catch (err: any) {
      toast.error(err?.message || 'Failed')
    }
  }

  const handleDeleteToken = async (id: string) => {
    try {
      await api.deleteToken(id)
      toast.success(lang === 'zh' ? '令牌已吊销' : 'Token revoked')
      await load()
    } catch (err: any) {
      toast.error(err?.message || 'Revoke failed')
    }
  }

  return (
    <div className="space-y-6">
      <div className="flex flex-wrap items-center justify-between gap-4">
        <div>
          <h1 className="text-xl font-semibold tracking-tight">{t('users.title')}</h1>
          <p className="text-xs text-muted-foreground mt-1">{t('users.subtitle')}</p>
        </div>

        <Dialog open={userOpen} onOpenChange={setUserOpen}>
          <DialogTrigger asChild>
            <Button size="sm">
              <UserPlus className="h-3.5 w-3.5" /> {t('users.addUser')}
            </Button>
          </DialogTrigger>
          <DialogContent>
            <DialogHeader>
              <DialogTitle>{t('users.createTitle')}</DialogTitle>
              <DialogDescription>{t('users.createDesc')}</DialogDescription>
            </DialogHeader>
            <form onSubmit={handleCreateUser} className="space-y-3.5">
              <div className="space-y-1.5">
                <Label>{t('users.name')}</Label>
                <Input placeholder={lang === 'zh' ? '李明' : 'Jane Doe'} value={uName} onChange={(e) => setUName(e.target.value)} required />
              </div>
              <div className="space-y-1.5">
                <Label>{t('users.email')}</Label>
                <Input type="email" placeholder="member@company.com" value={uEmail} onChange={(e) => setUEmail(e.target.value)} required />
              </div>
              <div className="space-y-1.5">
                <Label>{t('users.initPass')}</Label>
                <Input type="password" minLength={8} value={uPass} onChange={(e) => setUPass(e.target.value)} required />
              </div>
              <div className="space-y-1.5">
                <Label>{t('users.globalRole')}</Label>
                <Select value={uRole} onValueChange={(v) => setURole(v as 'admin' | 'member')}>
                  <SelectTrigger><SelectValue /></SelectTrigger>
                  <SelectContent>
                    <SelectItem value="admin">{t('role.admin')}</SelectItem>
                    <SelectItem value="member">{t('role.member')}</SelectItem>
                  </SelectContent>
                </Select>
              </div>
              <DialogFooter>
                <Button type="submit">{t('users.createBtn')}</Button>
              </DialogFooter>
            </form>
          </DialogContent>
        </Dialog>
      </div>

      <Tabs defaultValue="users">
        <TabsList>
          <TabsTrigger value="users">
            <ShieldCheck className="h-3.5 w-3.5" /> {t('users.tabUsers')} ({users.length})
          </TabsTrigger>
          <TabsTrigger value="tokens">
            <Key className="h-3.5 w-3.5" /> {t('users.tabTokens')} ({tokens.length})
          </TabsTrigger>
          <TabsTrigger value="audit">
            <ScrollText className="h-3.5 w-3.5" /> {t('users.tabAudit')} ({auditTotal})
          </TabsTrigger>
        </TabsList>

        <TabsContent value="users">
          <Card>
            <CardContent className="pt-5">
              <Table>
                <TableHeader>
                  <TableRow>
                    <TableHead>{t('users.colUser')}</TableHead>
                    <TableHead>{t('users.colRole')}</TableHead>
                    <TableHead>{t('common.status')}</TableHead>
                    <TableHead>{t('users.colJoined')}</TableHead>
                    <TableHead className="text-right">{t('common.action')}</TableHead>
                  </TableRow>
                </TableHeader>
                <TableBody>
                  {users.map((u) => (
                    <TableRow key={u.id}>
                      <TableCell>
                        <div className="font-medium">{u.name}</div>
                        <div className="text-[11px] font-mono text-muted-foreground">{u.email}</div>
                      </TableCell>
                      <TableCell>
                        {u.global_role === 'owner' ? (
                          <Badge variant="info">{t('role.owner')}</Badge>
                        ) : (
                          <div className="w-32 sm:w-40">
                            <Select value={u.global_role} onValueChange={(v) => handleRoleChange(u, v)}>
                              <SelectTrigger className="h-7 text-xs"><SelectValue /></SelectTrigger>
                              <SelectContent>
                                <SelectItem value="admin">{t('role.admin')}</SelectItem>
                                <SelectItem value="member">{t('role.member')}</SelectItem>
                              </SelectContent>
                            </Select>
                          </div>
                        )}
                      </TableCell>
                      <TableCell>
                        <Badge variant={u.disabled ? 'destructive' : 'success'}>
                          {u.disabled ? t('common.disabled') : t('common.active')}
                        </Badge>
                      </TableCell>
                      <TableCell className="font-mono text-muted-foreground">{formatDateTime(u.created_at, lang)}</TableCell>
                      <TableCell className="text-right">
                        {u.global_role !== 'owner' && (
                          <Button variant="ghost" size="icon" className="h-7 w-7 text-rose-400" onClick={() => handleDeleteUser(u)}>
                            <Trash2 className="h-3.5 w-3.5" />
                          </Button>
                        )}
                      </TableCell>
                    </TableRow>
                  ))}
                </TableBody>
              </Table>
            </CardContent>
          </Card>
        </TabsContent>

        <TabsContent value="tokens" className="space-y-4">
          <Card>
            <CardHeader>
              <CardTitle>{t('users.tokenTitle')}</CardTitle>
              <CardDescription>{t('users.tokenDesc')}</CardDescription>
            </CardHeader>
            <CardContent className="space-y-4">
              <form onSubmit={handleCreateToken} className="space-y-3 max-w-lg">
                <Input placeholder={t('users.tokenPlaceholder')} value={tokenName} onChange={(e) => setTokenName(e.target.value)} />
                <Select value={tokenMode} onValueChange={(v) => setTokenMode(v as 'scoped' | 'full')}>
                  <SelectTrigger><SelectValue /></SelectTrigger>
                  <SelectContent>
                    <SelectItem value="scoped">{lang === 'zh' ? '最小权限令牌' : 'Scoped token'}</SelectItem>
                    <SelectItem value="full">{lang === 'zh' ? '完整用户权限' : 'Full account permissions'}</SelectItem>
                  </SelectContent>
                </Select>
                {tokenMode === 'scoped' && <>
                  <Select value={tokenService} onValueChange={(v) => { setTokenService(v); setTokenPermissions(['inspect']) }}>
                    <SelectTrigger><SelectValue /></SelectTrigger>
                    <SelectContent>
                      <SelectItem value="all">{lang === 'zh' ? '所有可见服务（仅状态）' : 'All visible services (status only)'}</SelectItem>
                      {tokenServices.map(s => <SelectItem key={s.id} value={s.id}>{s.name} · {s.environment_id} · {s.project_id}</SelectItem>)}
                    </SelectContent>
                  </Select>
                  {tokenService !== 'all' && <div className="space-y-2">
                    {['inspect','deploy','logs','secrets','terminal','change','delete'].map(permission => (
                      <label key={permission} className="flex items-center gap-2 text-xs">
                        <input type="checkbox" checked={tokenPermissions.includes(permission)} onChange={(e) => setTokenPermissions(prev => e.target.checked ? [...prev, permission] : prev.filter(p => p !== permission))} />
                        {permission}
                      </label>
                    ))}
                    <label className="flex items-center gap-2 text-xs"><input type="checkbox" checked={tokenConfirm} onChange={e => setTokenConfirm(e.target.checked)} />{lang === 'zh' ? '变更需要显式确认' : 'Require explicit confirmation for changes'}</label>
                  </div>}
                </>}
                <Button type="submit" size="sm" disabled={tokenMode === 'scoped' && tokenService !== 'all' && tokenPermissions.length === 0}>
                  <Plus className="h-3.5 w-3.5" /> {t('users.generateToken')}
                </Button>
              </form>
              {newTokenPlain && (
                <div className="flex flex-col gap-2 rounded-lg border border-emerald-500/30 bg-emerald-500/5 px-3 py-2.5 font-mono text-xs text-emerald-400 sm:flex-row sm:items-center sm:justify-between">
                  <span className="break-all">{newTokenPlain}</span>
                  <Button
                    size="sm"
                    variant="secondary"
                    onClick={() => {
                      navigator.clipboard.writeText(newTokenPlain)
                      toast.success(t('common.copied'))
                    }}
                  >
                    <Copy className="h-3.5 w-3.5" /> {t('common.copy')}
                  </Button>
                </div>
              )}
              <Table>
                <TableHeader>
                  <TableRow>
                    <TableHead>{t('users.colTokenName')}</TableHead>
                    <TableHead>{t('users.colPrefix')}</TableHead>
                    <TableHead>{lang === 'zh' ? '权限范围' : 'Scope'}</TableHead>
                    <TableHead>{t('users.colLastUsed')}</TableHead>
                    <TableHead className="text-right">{t('users.colRevoke')}</TableHead>
                  </TableRow>
                </TableHeader>
                <TableBody>
                  {tokens.map((tok) => (
                    <TableRow key={tok.id}>
                      <TableCell className="font-medium">{tok.name}</TableCell>
                      <TableCell className="font-mono text-muted-foreground">{tok.prefix}••••••••</TableCell>
                      <TableCell className="max-w-48 break-all text-xs">{tok.scope || 'full'}</TableCell>
                      <TableCell className="font-mono text-muted-foreground">{formatRelativeTime(tok.last_used_at, lang)}</TableCell>
                      <TableCell className="text-right">
                        <Button variant="ghost" size="icon" className="h-7 w-7 text-rose-400" onClick={() => handleDeleteToken(tok.id)}>
                          <Trash2 className="h-3.5 w-3.5" />
                        </Button>
                      </TableCell>
                    </TableRow>
                  ))}
                </TableBody>
              </Table>
            </CardContent>
          </Card>
        </TabsContent>

        <TabsContent value="audit" className="space-y-3">
          <div className="flex items-center justify-end">
            <Button asChild variant="outline" size="sm">
              <Link to="/audit">
                {t('audit.openCenter')}
                <ArrowUpRight className="h-3.5 w-3.5" />
              </Link>
            </Button>
          </div>
          <AuditLogsPanel compact showExportInline />
        </TabsContent>
      </Tabs>
    </div>
  )
}
