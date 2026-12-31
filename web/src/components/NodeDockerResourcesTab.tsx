import React, { useEffect, useMemo, useState } from 'react'
import { toast } from 'sonner'
import { HardDrive, Layers, Loader2, Network, RefreshCw, Search, Trash2 } from 'lucide-react'
import { api, type DockerResourcesSnapshot } from '@/lib/api'
import { formatBytes, formatDateTime } from '@/lib/utils'
import { useI18n } from '@/lib/i18n'
import { Badge, Button, Input } from '@/components/ui/primitives'
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow, Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/overlays'

interface Props {
  nodeId: string
  online: boolean
}

export function NodeDockerResourcesTab({ nodeId, online }: Props) {
  const { lang } = useI18n()
  const [data, setData] = useState<DockerResourcesSnapshot | null>(null)
  const [loading, setLoading] = useState(false)
  const [error, setError] = useState('')
  const [search, setSearch] = useState('')
  const [deletingKey, setDeletingKey] = useState('')

  const load = async () => {
    if (!online) {
      setError(lang === 'zh' ? '节点当前离线，无法获取 Docker 资源列表' : 'Node is offline')
      return
    }
    setLoading(true)
    setError('')
    try {
      const res = await api.listNodeDockerResources(nodeId)
      setData(res)
    } catch (err: any) {
      setError(err?.message || 'Failed to load Docker resources')
    } finally {
      setLoading(false)
    }
  }

  useEffect(() => {
    load()
  }, [nodeId, online])

  const q = search.trim().toLowerCase()
  const images = useMemo(
    () =>
      (data?.images ?? []).filter(
        (img) => !q || img.id.toLowerCase().includes(q) || img.repo_tags.some((t) => t.toLowerCase().includes(q)),
      ),
    [data?.images, q],
  )
  const volumes = useMemo(
    () =>
      (data?.volumes ?? []).filter(
        (v) => !q || v.name.toLowerCase().includes(q) || v.driver.toLowerCase().includes(q),
      ),
    [data?.volumes, q],
  )
  const networks = useMemo(
    () =>
      (data?.networks ?? []).filter(
        (n) => !q || n.name.toLowerCase().includes(q) || n.driver.toLowerCase().includes(q) || n.id.toLowerCase().includes(q),
      ),
    [data?.networks, q],
  )

  const totalImageSize = useMemo(() => (data?.images ?? []).reduce((sum, img) => sum + (img.size || 0), 0), [data?.images])

  const handleDelete = async (kind: 'image' | 'volume' | 'network', id: string, label: string, force = false) => {
    const confirmMsg =
      lang === 'zh'
        ? `确认${force ? '强制' : ''}删除该 Docker ${kind === 'image' ? '镜像' : kind === 'volume' ? '数据卷' : '网络'}「${label}」？`
        : `${force ? 'Force ' : ''}delete Docker ${kind} "${label}"?`
    if (!window.confirm(confirmMsg)) return
    const key = `${kind}:${id}`
    setDeletingKey(key)
    try {
      await api.removeNodeDockerResource(nodeId, kind, id, force)
      toast.success(lang === 'zh' ? '资源已删除' : 'Resource removed')
      await load()
    } catch (err: any) {
      toast.error(err?.message || 'Delete failed')
    } finally {
      setDeletingKey('')
    }
  }

  return (
    <div className="space-y-3">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="relative flex-1 min-w-[200px] max-w-xs">
          <Search className="pointer-events-none absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-muted-foreground" />
          <Input
            className="h-8 pl-8 text-xs"
            placeholder={lang === 'zh' ? '搜索镜像、卷名或网络...' : 'Search images, volumes, networks...'}
            value={search}
            onChange={(e) => setSearch(e.target.value)}
          />
        </div>
        <div className="flex items-center gap-2 text-xs text-muted-foreground font-mono">
          {data && (
            <span>
              {lang === 'zh' ? '镜像总占空间: ' : 'Images total: '}
              <strong className="text-foreground">{formatBytes(totalImageSize)}</strong>
            </span>
          )}
          <Button variant="outline" size="sm" className="h-8" onClick={load} disabled={loading}>
            <RefreshCw className={`h-3.5 w-3.5 ${loading ? 'animate-spin' : ''}`} />
            {lang === 'zh' ? '刷新' : 'Refresh'}
          </Button>
        </div>
      </div>

      {error && (
        <div className="rounded-lg border border-rose-500/30 bg-rose-500/10 p-3 text-xs text-rose-400">
          {error}
        </div>
      )}

      {loading && !data ? (
        <div className="py-10 text-center text-xs text-muted-foreground flex items-center justify-center gap-2">
          <Loader2 className="h-4 w-4 animate-spin" /> {lang === 'zh' ? '正在读取节点 Docker 资源...' : 'Loading Docker resources...'}
        </div>
      ) : (
        <Tabs defaultValue="images">
          <TabsList>
            <TabsTrigger value="images">
              <Layers className="h-3.5 w-3.5" /> {lang === 'zh' ? '镜像' : 'Images'} ({images.length})
            </TabsTrigger>
            <TabsTrigger value="volumes">
              <HardDrive className="h-3.5 w-3.5" /> {lang === 'zh' ? '数据卷' : 'Volumes'} ({volumes.length})
            </TabsTrigger>
            <TabsTrigger value="networks">
              <Network className="h-3.5 w-3.5" /> {lang === 'zh' ? '网络' : 'Networks'} ({networks.length})
            </TabsTrigger>
          </TabsList>

          <TabsContent value="images" className="max-h-[420px] overflow-auto rounded-lg border border-border/70">
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>{lang === 'zh' ? '镜像标签 / ID' : 'Repository Tag / ID'}</TableHead>
                  <TableHead>{lang === 'zh' ? '体积' : 'Size'}</TableHead>
                  <TableHead>{lang === 'zh' ? '状态' : 'Status'}</TableHead>
                  <TableHead>{lang === 'zh' ? '创建时间' : 'Created'}</TableHead>
                  <TableHead className="text-right">{lang === 'zh' ? '操作' : 'Action'}</TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {images.length === 0 ? (
                  <TableRow><TableCell colSpan={5} className="text-center text-xs text-muted-foreground py-8">{lang === 'zh' ? '无镜像' : 'No images'}</TableCell></TableRow>
                ) : (
                  images.map((img) => {
                    const label = img.repo_tags[0] || img.id.slice(0, 19)
                    const busy = deletingKey === `image:${img.id}`
                    return (
                      <TableRow key={img.id} className="text-xs">
                        <TableCell className="font-mono">
                          <div className="font-medium break-all">{img.repo_tags.join(', ')}</div>
                          <div className="text-[10px] text-muted-foreground">{img.id.replace('sha256:', '').slice(0, 12)}</div>
                        </TableCell>
                        <TableCell className="font-mono whitespace-nowrap">{formatBytes(img.size)}</TableCell>
                        <TableCell>
                          <Badge variant={img.in_use ? 'success' : 'secondary'} className="text-[10px]">
                            {img.in_use ? (lang === 'zh' ? '使用中' : 'In Use') : (lang === 'zh' ? '未使用' : 'Unused')}
                          </Badge>
                        </TableCell>
                        <TableCell className="font-mono text-muted-foreground whitespace-nowrap">
                          {img.created > 0 ? formatDateTime(img.created, lang) : '—'}
                        </TableCell>
                        <TableCell className="text-right whitespace-nowrap">
                          <Button
                            variant="ghost"
                            size="sm"
                            className="h-7 px-2 text-rose-400 hover:text-rose-300"
                            disabled={busy}
                            onClick={() => handleDelete('image', img.id, label, !img.in_use)}
                          >
                            {busy ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Trash2 className="h-3.5 w-3.5" />}
                          </Button>
                        </TableCell>
                      </TableRow>
                    )
                  })
                )}
              </TableBody>
            </Table>
          </TabsContent>

          <TabsContent value="volumes" className="max-h-[420px] overflow-auto rounded-lg border border-border/70">
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>{lang === 'zh' ? '卷名称' : 'Volume Name'}</TableHead>
                  <TableHead>{lang === 'zh' ? '驱动' : 'Driver'}</TableHead>
                  <TableHead>{lang === 'zh' ? '状态' : 'Status'}</TableHead>
                  <TableHead className="text-right">{lang === 'zh' ? '操作' : 'Action'}</TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {volumes.length === 0 ? (
                  <TableRow><TableCell colSpan={4} className="text-center text-xs text-muted-foreground py-8">{lang === 'zh' ? '无数据卷' : 'No volumes'}</TableCell></TableRow>
                ) : (
                  volumes.map((v) => {
                    const busy = deletingKey === `volume:${v.name}`
                    return (
                      <TableRow key={v.name} className="text-xs">
                        <TableCell className="font-mono">
                          <div className="font-medium break-all">{v.name}</div>
                          <div className="text-[10px] text-muted-foreground truncate max-w-[360px]" title={v.mountpoint}>{v.mountpoint}</div>
                        </TableCell>
                        <TableCell className="font-mono">{v.driver}</TableCell>
                        <TableCell>
                          <Badge variant={v.in_use ? 'success' : 'secondary'} className="text-[10px]">
                            {v.in_use ? (lang === 'zh' ? '已挂载' : 'In Use') : (lang === 'zh' ? '闲置' : 'Unused')}
                          </Badge>
                        </TableCell>
                        <TableCell className="text-right">
                          <Button
                            variant="ghost"
                            size="sm"
                            className="h-7 px-2 text-rose-400 hover:text-rose-300"
                            disabled={busy || v.in_use}
                            title={v.in_use ? (lang === 'zh' ? '数据卷正在被容器使用' : 'Volume in use') : (lang === 'zh' ? '删除数据卷' : 'Delete volume')}
                            onClick={() => handleDelete('volume', v.name, v.name, false)}
                          >
                            {busy ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Trash2 className="h-3.5 w-3.5" />}
                          </Button>
                        </TableCell>
                      </TableRow>
                    )
                  })
                )}
              </TableBody>
            </Table>
          </TabsContent>

          <TabsContent value="networks" className="max-h-[420px] overflow-auto rounded-lg border border-border/70">
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>{lang === 'zh' ? '网络名称' : 'Network'}</TableHead>
                  <TableHead>{lang === 'zh' ? '驱动 / 作用域' : 'Driver / Scope'}</TableHead>
                  <TableHead>{lang === 'zh' ? '已连接容器' : 'Containers'}</TableHead>
                  <TableHead className="text-right">{lang === 'zh' ? '操作' : 'Action'}</TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {networks.length === 0 ? (
                  <TableRow><TableCell colSpan={4} className="text-center text-xs text-muted-foreground py-8">{lang === 'zh' ? '无网络' : 'No networks'}</TableCell></TableRow>
                ) : (
                  networks.map((n) => {
                    const busy = deletingKey === `network:${n.id}`
                    return (
                      <TableRow key={n.id} className="text-xs">
                        <TableCell className="font-mono">
                          <div className="flex items-center gap-1.5 font-medium">
                            {n.name}
                            {n.protected && <Badge variant="outline" className="text-[9px]">{lang === 'zh' ? '系统' : 'System'}</Badge>}
                          </div>
                          <div className="text-[10px] text-muted-foreground">{n.id.slice(0, 12)}</div>
                        </TableCell>
                        <TableCell className="font-mono">{n.driver} / {n.scope}</TableCell>
                        <TableCell className="font-mono">{n.containers}</TableCell>
                        <TableCell className="text-right">
                          <Button
                            variant="ghost"
                            size="sm"
                            className="h-7 px-2 text-rose-400 hover:text-rose-300"
                            disabled={busy || n.protected || n.containers > 0}
                            onClick={() => handleDelete('network', n.id, n.name, false)}
                          >
                            {busy ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Trash2 className="h-3.5 w-3.5" />}
                          </Button>
                        </TableCell>
                      </TableRow>
                    )
                  })
                )}
              </TableBody>
            </Table>
          </TabsContent>
        </Tabs>
      )}
    </div>
  )
}
