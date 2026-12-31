import React, { useEffect, useRef, useState } from 'react'
import { toast } from 'sonner'
import {
  ArrowUp,
  Download,
  FileCode2,
  FilePlus2,
  Folder,
  FolderPlus,
  Loader2,
  RefreshCw,
  Save,
  Trash2,
  Upload,
} from 'lucide-react'
import { api, type Service, type ServiceFileEntry } from '@/lib/api'
import { formatBytes } from '@/lib/utils'
import { useI18n } from '@/lib/i18n'
import { Badge, Button, Card, CardContent, CardDescription, CardHeader, CardTitle, Input, Textarea } from '@/components/ui/primitives'
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '@/components/ui/overlays'

interface Props {
  svc: Service
}

export function ServiceFilesTab({ svc }: Props) {
  const { lang } = useI18n()
  const [curPath, setCurPath] = useState(svc.workdir || '/')
  const [pathInput, setPathInput] = useState(svc.workdir || '/')
  const [entries, setEntries] = useState<ServiceFileEntry[]>([])
  const [loading, setLoading] = useState(false)
  const [error, setError] = useState('')

  // Editor panel
  const [openFilePath, setOpenFilePath] = useState('')
  const [fileContent, setFileContent] = useState('')
  const [fileIsBinary, setFileIsBinary] = useState(false)
  const [fileSize, setFileSize] = useState(0)
  const [loadingFile, setLoadingFile] = useState(false)
  const [savingFile, setSavingFile] = useState(false)
  const uploadInputRef = useRef<HTMLInputElement>(null)

  const loadDir = async (targetPath: string) => {
    setLoading(true)
    setError('')
    try {
      const res = await api.listServiceFiles(svc.id, targetPath)
      setCurPath(res.path || targetPath)
      setPathInput(res.path || targetPath)
      setEntries(res.entries || [])
    } catch (err: any) {
      setError(err?.message || 'Failed to list directory')
    } finally {
      setLoading(false)
    }
  }

  useEffect(() => {
    const startDir = svc.workdir || svc.volumes?.[0]?.target || '/'
    setOpenFilePath('')
    loadDir(startDir)
  }, [svc.id])

  const openFile = async (entry: ServiceFileEntry) => {
    if (entry.is_dir) {
      loadDir(entry.path)
      return
    }
    setLoadingFile(true)
    setOpenFilePath(entry.path)
    try {
      const res = await api.readServiceFile(svc.id, entry.path)
      setFileIsBinary(res.is_binary)
      setFileSize(res.size)
      setFileContent(res.content || '')
    } catch (err: any) {
      toast.error(err?.message || 'Read file failed')
      setOpenFilePath('')
    } finally {
      setLoadingFile(false)
    }
  }

  const handleSaveFile = async () => {
    if (!openFilePath) return
    setSavingFile(true)
    try {
      await api.writeServiceFile(svc.id, { path: openFilePath, content: fileContent })
      toast.success(lang === 'zh' ? `已保存 ${openFilePath}` : `Saved ${openFilePath}`)
      await loadDir(curPath)
    } catch (err: any) {
      toast.error(err?.message || 'Save failed')
    } finally {
      setSavingFile(false)
    }
  }

  const handleMkdir = async () => {
    const name = window.prompt(lang === 'zh' ? '输入新目录名称:' : 'New folder name:')
    if (!name?.trim()) return
    const nextPath = `${curPath.replace(/\/$/, '')}/${name.trim()}`
    try {
      await api.mkdirServiceFile(svc.id, nextPath)
      toast.success(lang === 'zh' ? '目录已创建' : 'Folder created')
      await loadDir(curPath)
    } catch (err: any) {
      toast.error(err?.message || 'Create folder failed')
    }
  }

  const handleNewFile = async () => {
    const name = window.prompt(lang === 'zh' ? '输入新文件名:' : 'New file name:')
    if (!name?.trim()) return
    const nextPath = `${curPath.replace(/\/$/, '')}/${name.trim()}`
    try {
      await api.writeServiceFile(svc.id, { path: nextPath, content: '' })
      toast.success(lang === 'zh' ? '文件已创建' : 'File created')
      await loadDir(curPath)
      setOpenFilePath(nextPath)
      setFileIsBinary(false)
      setFileContent('')
      setFileSize(0)
    } catch (err: any) {
      toast.error(err?.message || 'Create file failed')
    }
  }

  const handleUpload = (e: React.ChangeEvent<HTMLInputElement>) => {
    const file = e.target.files?.[0]
    e.target.value = ''
    if (!file) return
    if (file.size > 2 * 1024 * 1024) {
      toast.error(lang === 'zh' ? '单次上传文件大小不能超过 2 MB' : 'Max upload size is 2 MB')
      return
    }
    const reader = new FileReader()
    reader.onload = async () => {
      const result = String(reader.result || '')
      const base64 = result.includes(',') ? result.split(',')[1] : result
      const targetPath = `${curPath.replace(/\/$/, '')}/${file.name}`
      try {
        await api.writeServiceFile(svc.id, { path: targetPath, content_base64: base64 })
        toast.success(lang === 'zh' ? `已上传 ${file.name}` : `Uploaded ${file.name}`)
        await loadDir(curPath)
      } catch (err: any) {
        toast.error(err?.message || 'Upload failed')
      }
    }
    reader.readAsDataURL(file)
  }

  const handleDelete = async (entry: ServiceFileEntry) => {
    if (!window.confirm(lang === 'zh' ? `确认删除「${entry.path}」？此操作不可撤销。` : `Delete "${entry.path}"?`)) return
    try {
      await api.deleteServiceFile(svc.id, entry.path)
      toast.success(lang === 'zh' ? '已删除' : 'Deleted')
      if (openFilePath === entry.path) setOpenFilePath('')
      await loadDir(curPath)
    } catch (err: any) {
      toast.error(err?.message || 'Delete failed')
    }
  }

  const goParent = () => {
    if (curPath === '/' || !curPath) return
    const parts = curPath.split('/').filter(Boolean)
    parts.pop()
    loadDir('/' + parts.join('/'))
  }

  const quickPaths = Array.from(
    new Set([
      '/',
      ...(svc.workdir ? [svc.workdir] : []),
      ...(svc.volumes ?? []).map((v) => v.target).filter(Boolean),
    ]),
  )

  return (
    <Card>
      <CardHeader className="flex flex-row flex-wrap items-center justify-between gap-2">
        <div>
          <CardTitle className="flex items-center gap-2">
            <Folder className="h-4 w-4 text-amber-400" />
            {lang === 'zh' ? '容器与数据卷在线文件管理' : 'Container & Volume File Manager'}
          </CardTitle>
          <CardDescription>
            {lang === 'zh'
              ? '直连服务运行容器浏览目录、在线编辑配置文件、上传/下载文件（单文件上限 2 MB，支持本地与远端节点）。'
              : 'Browse directories, edit config files inline, and upload/download files inside the active container.'}
          </CardDescription>
        </div>
        <div className="flex flex-wrap items-center gap-1.5">
          <input ref={uploadInputRef} type="file" className="hidden" onChange={handleUpload} />
          <Button variant="outline" size="sm" onClick={() => uploadInputRef.current?.click()}>
            <Upload className="h-3.5 w-3.5" /> {lang === 'zh' ? '上传' : 'Upload'}
          </Button>
          <Button variant="outline" size="sm" onClick={handleNewFile}>
            <FilePlus2 className="h-3.5 w-3.5" /> {lang === 'zh' ? '新建文件' : 'New File'}
          </Button>
          <Button variant="outline" size="sm" onClick={handleMkdir}>
            <FolderPlus className="h-3.5 w-3.5" /> {lang === 'zh' ? '新建目录' : 'New Folder'}
          </Button>
        </div>
      </CardHeader>

      <CardContent className="space-y-3">
        {/* Path navigation bar */}
        <div className="flex flex-wrap items-center gap-2">
          <Button variant="outline" size="icon" className="h-8 w-8 shrink-0" disabled={curPath === '/'} onClick={goParent} title={lang === 'zh' ? '上一级目录' : 'Parent'}>
            <ArrowUp className="h-3.5 w-3.5" />
          </Button>
          <form
            className="flex flex-1 items-center gap-1.5 min-w-[200px]"
            onSubmit={(e) => {
              e.preventDefault()
              loadDir(pathInput || '/')
            }}
          >
            <Input className="h-8 font-mono text-xs" value={pathInput} onChange={(e) => setPathInput(e.target.value)} />
            <Button type="submit" variant="secondary" size="sm" className="h-8">{lang === 'zh' ? '跳转' : 'Go'}</Button>
          </form>
          <Button variant="outline" size="icon" className="h-8 w-8 shrink-0" onClick={() => loadDir(curPath)} disabled={loading}>
            <RefreshCw className={`h-3.5 w-3.5 ${loading ? 'animate-spin' : ''}`} />
          </Button>
        </div>

        {/* Quick-jump mounted volumes & workdir */}
        {quickPaths.length > 1 && (
          <div className="flex flex-wrap items-center gap-1.5 text-[11px]">
            <span className="text-muted-foreground">{lang === 'zh' ? '快捷路径:' : 'Quick:'}</span>
            {quickPaths.map((p) => (
              <button
                key={p}
                type="button"
                onClick={() => loadDir(p)}
                className={`rounded border px-2 py-0.5 font-mono transition cursor-pointer ${
                  curPath === p ? 'border-primary bg-primary/10 text-foreground' : 'border-border text-muted-foreground hover:bg-muted'
                }`}
              >
                {p}
              </button>
            ))}
          </div>
        )}

        {error && (
          <div className="rounded-lg border border-rose-500/30 bg-rose-500/10 p-3 text-xs text-rose-400">
            {error}
          </div>
        )}

        <div className="grid grid-cols-1 gap-4 lg:grid-cols-12">
          {/* File list */}
          <div className={`max-h-[460px] overflow-auto rounded-lg border border-border/70 ${openFilePath ? 'lg:col-span-6' : 'lg:col-span-12'}`}>
            {loading ? (
              <div className="py-12 text-center text-xs text-muted-foreground flex items-center justify-center gap-2">
                <Loader2 className="h-4 w-4 animate-spin" /> {lang === 'zh' ? '加载目录中...' : 'Loading...'}
              </div>
            ) : entries.length === 0 ? (
              <div className="py-12 text-center text-xs text-muted-foreground">{lang === 'zh' ? '目录为空' : 'Empty directory'}</div>
            ) : (
              <Table>
                <TableHeader>
                  <TableRow>
                    <TableHead>{lang === 'zh' ? '名称' : 'Name'}</TableHead>
                    <TableHead>{lang === 'zh' ? '大小' : 'Size'}</TableHead>
                    <TableHead>{lang === 'zh' ? '权限' : 'Mode'}</TableHead>
                    <TableHead className="text-right">{lang === 'zh' ? '操作' : 'Action'}</TableHead>
                  </TableRow>
                </TableHeader>
                <TableBody>
                  {entries.map((entry) => (
                    <TableRow
                      key={entry.path}
                      className={`text-xs cursor-pointer ${openFilePath === entry.path ? 'bg-accent/60' : ''}`}
                      onClick={() => openFile(entry)}
                    >
                      <TableCell className="font-mono">
                        <div className="flex items-center gap-2">
                          {entry.is_dir ? (
                            <Folder className="h-3.5 w-3.5 shrink-0 text-amber-400" />
                          ) : (
                            <FileCode2 className="h-3.5 w-3.5 shrink-0 text-sky-400" />
                          )}
                          <span className="truncate max-w-[240px]" title={entry.name}>{entry.name}</span>
                          {entry.is_link && <Badge variant="outline" className="text-[9px] px-1 py-0">link</Badge>}
                        </div>
                      </TableCell>
                      <TableCell className="font-mono text-muted-foreground whitespace-nowrap">
                        {entry.is_dir ? '—' : formatBytes(entry.size)}
                      </TableCell>
                      <TableCell className="font-mono text-[10px] text-muted-foreground whitespace-nowrap">
                        {entry.mode}
                      </TableCell>
                      <TableCell className="text-right whitespace-nowrap" onClick={(e) => e.stopPropagation()}>
                        {!entry.is_dir && (
                          <a
                            href={api.getServiceFileDownloadUrl(svc.id, entry.path)}
                            className="inline-flex h-7 w-7 items-center justify-center rounded-md hover:bg-muted text-muted-foreground hover:text-foreground"
                            title={lang === 'zh' ? '下载' : 'Download'}
                          >
                            <Download className="h-3.5 w-3.5" />
                          </a>
                        )}
                        <Button
                          variant="ghost"
                          size="icon"
                          className="h-7 w-7 text-rose-400"
                          title={lang === 'zh' ? '删除' : 'Delete'}
                          onClick={() => handleDelete(entry)}
                        >
                          <Trash2 className="h-3.5 w-3.5" />
                        </Button>
                      </TableCell>
                    </TableRow>
                  ))}
                </TableBody>
              </Table>
            )}
          </div>

          {/* Inline editor panel */}
          {openFilePath && (
            <div className="lg:col-span-6 flex flex-col rounded-lg border border-border/70 bg-card">
              <div className="flex flex-wrap items-center justify-between gap-2 border-b border-border/60 px-3 py-2">
                <div className="min-w-0">
                  <div className="font-mono text-xs font-medium truncate" title={openFilePath}>{openFilePath}</div>
                  <div className="font-mono text-[10px] text-muted-foreground">{formatBytes(fileSize)}</div>
                </div>
                <div className="flex items-center gap-1.5">
                  <a
                    href={api.getServiceFileDownloadUrl(svc.id, openFilePath)}
                    className="inline-flex items-center gap-1 rounded-md border border-border px-2 py-1 text-xs hover:bg-muted"
                  >
                    <Download className="h-3 w-3" /> {lang === 'zh' ? '下载' : 'Download'}
                  </a>
                  {!fileIsBinary && (
                    <Button size="sm" className="h-7 px-2.5 text-xs" disabled={savingFile || loadingFile} onClick={handleSaveFile}>
                      {savingFile ? <Loader2 className="h-3 w-3 animate-spin" /> : <Save className="h-3 w-3" />}
                      {lang === 'zh' ? '保存' : 'Save'}
                    </Button>
                  )}
                </div>
              </div>
              <div className="p-2 flex-1">
                {loadingFile ? (
                  <div className="py-16 text-center text-xs text-muted-foreground flex items-center justify-center gap-2">
                    <Loader2 className="h-4 w-4 animate-spin" /> {lang === 'zh' ? '读取文件中...' : 'Reading...'}
                  </div>
                ) : fileIsBinary ? (
                  <div className="py-16 text-center text-xs text-muted-foreground">
                    {lang === 'zh' ? '该文件为二进制格式，暂不支持在线文本编辑，请点击右上角「下载」。' : 'Binary file cannot be edited as text. Click Download.'}
                  </div>
                ) : (
                  <Textarea
                    className="font-mono text-xs min-h-[380px] resize-y leading-relaxed"
                    value={fileContent}
                    onChange={(e) => setFileContent(e.target.value)}
                  />
                )}
              </div>
            </div>
          )}
        </div>
      </CardContent>
    </Card>
  )
}
