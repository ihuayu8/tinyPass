import React, { useEffect, useState } from 'react'
import { toast } from 'sonner'
import { Copy, Key, Plus, ShieldCheck, Trash2, UserPlus } from 'lucide-react'
import { api, type APIToken, type AuditLog, type User } from '@/lib/api'
import { formatDateTime, formatRelativeTime } from '@/lib/utils'
import { useI18n } from '@/lib/i18n'
import { Badge, Button, Card, CardContent, CardDescription, CardHeader, CardTitle, Input, Label } from '@/components/ui/primitives'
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
  const [audits, setAudits] = useState<AuditLog[]>([])

  const [userOpen, setUserOpen] = useState(false)
  const [uName, setUName] = useState('')
  const [uEmail, setUEmail] = useState('')
  const [uPass, setUPass] = useState('')
  const [uRole, setURole] = useState<'admin' | 'member'>('member')

  const [tokenName, setTokenName] = useState('')
  const [newTokenPlain, setNewTokenPlain] = useState('')

  const load = async () => {
    try {
      const [u, tList, a] = await Promise.all([api.listUsers(), api.listTokens(), api.listAuditLogs()])
      setUsers(u)
      setTokens(tList)
      setAudits(a)
    } catch {}
  }

  useEffect(() => {
    load()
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
      const res = await api.createToken({ name: tokenName || 'CI/CD Token', expires_in_days: 90 })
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
          <TabsTrigger value="audit">{t('users.tabAudit')} ({audits.length})</TabsTrigger>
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
              <form onSubmit={handleCreateToken} className="flex max-w-md flex-col gap-2 sm:flex-row">
                <Input placeholder={t('users.tokenPlaceholder')} value={tokenName} onChange={(e) => setTokenName(e.target.value)} />
                <Button type="submit" size="sm">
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
                    <TableHead>{t('users.colLastUsed')}</TableHead>
                    <TableHead className="text-right">{t('users.colRevoke')}</TableHead>
                  </TableRow>
                </TableHeader>
                <TableBody>
                  {tokens.map((tok) => (
                    <TableRow key={tok.id}>
                      <TableCell className="font-medium">{tok.name}</TableCell>
                      <TableCell className="font-mono text-muted-foreground">{tok.prefix}••••••••</TableCell>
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

        <TabsContent value="audit">
          <Card>
            <CardContent className="pt-5">
              <Table>
                <TableHeader>
                  <TableRow>
                    <TableHead>{t('common.time')}</TableHead>
                    <TableHead>{t('users.colActor')}</TableHead>
                    <TableHead>{t('users.colAction')}</TableHead>
                    <TableHead>{t('users.colResource')}</TableHead>
                    <TableHead>IP</TableHead>
                  </TableRow>
                </TableHeader>
                <TableBody>
                  {audits.map((a) => (
                    <TableRow key={a.id} className="font-mono">
                      <TableCell className="text-muted-foreground">{formatDateTime(a.created_at, lang)}</TableCell>
                      <TableCell>{a.user_email}</TableCell>
                      <TableCell><Badge variant="outline">{a.action}</Badge></TableCell>
                      <TableCell className="text-muted-foreground">{a.resource_type}:{a.resource_id.slice(-8)}</TableCell>
                      <TableCell className="text-muted-foreground">{a.ip}</TableCell>
                    </TableRow>
                  ))}
                </TableBody>
              </Table>
            </CardContent>
          </Card>
        </TabsContent>
      </Tabs>
    </div>
  )
}
