import React, { useEffect, useState } from 'react'
import { toast } from 'sonner'
import { Container, Plus, Shield, Trash2 } from 'lucide-react'
import { api, type Registry } from '@/lib/api'
import { formatDateTime } from '@/lib/utils'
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
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@/components/ui/overlays'

export function RegistriesPage() {
  const { lang } = useI18n()
  const [list, setList] = useState<Registry[]>([])
  const [open, setOpen] = useState(false)
  const [name, setName] = useState('')
  const [serverUrl, setServerUrl] = useState('ghcr.io')
  const [username, setUsername] = useState('')
  const [password, setPassword] = useState('')

  const load = async () => {
    try {
      setList(await api.listRegistries())
    } catch {}
  }

  useEffect(() => {
    load()
  }, [])

  const handleCreate = async (e: React.FormEvent) => {
    e.preventDefault()
    try {
      await api.createRegistry({ name, server_url: serverUrl, username, password })
      toast.success(lang === 'zh' ? '镜像仓库凭证已加密保存' : 'Registry credentials saved')
      setOpen(false)
      setName('')
      setUsername('')
      setPassword('')
      await load()
    } catch (err: any) {
      toast.error(err?.message || 'Failed')
    }
  }

  const handleDelete = async (r: Registry) => {
    if (!confirm(lang === 'zh' ? `确定删除私有镜像仓库「${r.name}」？` : `Delete registry "${r.name}"?`)) return
    try {
      await api.deleteRegistry(r.id)
      toast.success(lang === 'zh' ? '已删除镜像仓库' : 'Registry deleted')
      await load()
    } catch (err: any) {
      toast.error(err?.message || 'Delete failed')
    }
  }

  return (
    <div className="space-y-6">
      <div className="flex flex-wrap items-center justify-between gap-4">
        <div>
          <h1 className="text-xl font-semibold tracking-tight">
            {lang === 'zh' ? '私有镜像仓库' : 'Container Registries'}
          </h1>
          <p className="text-xs text-muted-foreground mt-1">
            {lang === 'zh'
              ? '安全管理 Docker Hub、GHCR、Harbor、阿里云 ACR 等私有镜像凭证，密码均经 AES-256-GCM 加密存储。'
              : 'Manage encrypted credentials for Docker Hub, GHCR, Harbor, and private OCI registries.'}
          </p>
        </div>

        <Dialog open={open} onOpenChange={setOpen}>
          <DialogTrigger asChild>
            <Button size="sm">
              <Plus className="h-3.5 w-3.5" /> {lang === 'zh' ? '添加镜像仓库' : 'Add Registry'}
            </Button>
          </DialogTrigger>
          <DialogContent>
            <DialogHeader>
              <DialogTitle>{lang === 'zh' ? '添加私有镜像仓库' : 'Add Container Registry'}</DialogTitle>
              <DialogDescription>
                {lang === 'zh'
                  ? '在服务配置中关联后，本地与远端 Agent 拉取私有镜像时将自动注入鉴权头。'
                  : 'Attach to any service to authenticate image pulls across local and remote nodes.'}
              </DialogDescription>
            </DialogHeader>
            <form onSubmit={handleCreate} className="space-y-3.5">
              <div className="space-y-1.5">
                <Label>{lang === 'zh' ? '名称' : 'Name'}</Label>
                <Input placeholder="GitHub Container Registry" value={name} onChange={(e) => setName(e.target.value)} required />
              </div>
              <div className="space-y-1.5">
                <Label>{lang === 'zh' ? '仓库地址 (Server URL)' : 'Registry Server URL'}</Label>
                <Input className="font-mono" placeholder="ghcr.io / registry.cn-hangzhou.aliyuncs.com" value={serverUrl} onChange={(e) => setServerUrl(e.target.value)} required />
              </div>
              <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                <div className="space-y-1.5">
                  <Label>{lang === 'zh' ? '用户名' : 'Username'}</Label>
                  <Input className="font-mono" value={username} onChange={(e) => setUsername(e.target.value)} required />
                </div>
                <div className="space-y-1.5">
                  <Label>{lang === 'zh' ? '密码 / Access Token' : 'Password / Token'}</Label>
                  <Input type="password" value={password} onChange={(e) => setPassword(e.target.value)} required />
                </div>
              </div>
              <DialogFooter>
                <Button type="submit">{lang === 'zh' ? '加密保存' : 'Save Registry'}</Button>
              </DialogFooter>
            </form>
          </DialogContent>
        </Dialog>
      </div>

      <Card>
        <CardHeader>
          <CardTitle className="flex items-center gap-2">
            <Container className="h-4 w-4 text-sky-400" />
            {lang === 'zh' ? `已配置仓库 (${list.length})` : `Configured Registries (${list.length})`}
          </CardTitle>
          <CardDescription>
            {lang === 'zh' ? '所有凭证仅以密文落盘，不在列表中回显明文密码。' : 'Secrets are encrypted at rest and never echoed back.'}
          </CardDescription>
        </CardHeader>
        <CardContent>
          {list.length === 0 ? (
            <div className="py-12 text-center text-xs text-muted-foreground">
              <Shield className="mx-auto h-6 w-6 mb-2 opacity-40" />
              {lang === 'zh' ? '尚未配置私有镜像仓库。' : 'No private registries configured yet.'}
            </div>
          ) : (
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>{lang === 'zh' ? '名称' : 'Name'}</TableHead>
                  <TableHead>{lang === 'zh' ? '仓库地址' : 'Server URL'}</TableHead>
                  <TableHead>{lang === 'zh' ? '账号' : 'Username'}</TableHead>
                  <TableHead>{lang === 'zh' ? '创建时间' : 'Created'}</TableHead>
                  <TableHead className="text-right">{lang === 'zh' ? '操作' : 'Action'}</TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {list.map((r) => (
                  <TableRow key={r.id}>
                    <TableCell className="font-medium">{r.name}</TableCell>
                    <TableCell className="font-mono text-sky-400">{r.server_url}</TableCell>
                    <TableCell className="font-mono text-muted-foreground">
                      <Badge variant="outline">{r.username}</Badge>
                    </TableCell>
                    <TableCell className="font-mono text-muted-foreground">{formatDateTime(r.created_at, lang)}</TableCell>
                    <TableCell className="text-right">
                      <Button variant="ghost" size="icon" className="h-7 w-7 text-rose-400" onClick={() => handleDelete(r)}>
                        <Trash2 className="h-3.5 w-3.5" />
                      </Button>
                    </TableCell>
                  </TableRow>
                ))}
              </TableBody>
            </Table>
          )}
        </CardContent>
      </Card>
    </div>
  )
}
