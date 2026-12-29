import React, { useEffect, useState } from 'react'
import { Link } from 'react-router-dom'
import { toast } from 'sonner'
import { ArrowRight, Boxes, FolderKanban, Plus, Trash2 } from 'lucide-react'
import { api, type Project } from '@/lib/api'
import { formatRelativeTime } from '@/lib/utils'
import { useI18n } from '@/lib/i18n'
import { Badge, Button, Card, CardContent, CardHeader, CardTitle, Input, Label, StatusDot, Textarea } from '@/components/ui/primitives'
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle, DialogTrigger } from '@/components/ui/overlays'

export function ProjectsPage() {
  const { lang, t } = useI18n()
  const [projects, setProjects] = useState<Project[]>([])
  const [open, setOpen] = useState(false)
  const [name, setName] = useState('')
  const [description, setDescription] = useState('')
  const [loading, setLoading] = useState(false)

  const load = async () => {
    try {
      const list = await api.listProjects()
      setProjects(list)
    } catch (err: any) {
      toast.error(err?.message || 'Failed to load projects')
    }
  }

  useEffect(() => {
    load()
  }, [])

  const handleCreate = async (e: React.FormEvent) => {
    e.preventDefault()
    setLoading(true)
    try {
      await api.createProject({ name, description })
      toast.success(lang === 'zh' ? `项目「${name}」创建成功` : `Project "${name}" created`)
      setName('')
      setDescription('')
      setOpen(false)
      await load()
    } catch (err: any) {
      toast.error(err?.message || 'Failed')
    } finally {
      setLoading(false)
    }
  }

  const handleDelete = async (e: React.MouseEvent, p: Project) => {
    e.preventDefault()
    e.stopPropagation()
    if (!confirm(`${t('projects.confirmDelete')} (${p.name})`)) return
    try {
      await api.deleteProject(p.id)
      toast.success(lang === 'zh' ? '项目已删除' : 'Project deleted')
      await load()
    } catch (err: any) {
      toast.error(err?.message || 'Delete failed')
    }
  }

  return (
    <div className="space-y-6">
      <div className="flex flex-wrap items-center justify-between gap-4">
        <div>
          <h1 className="text-xl font-semibold tracking-tight">{t('projects.title')}</h1>
          <p className="text-xs text-muted-foreground mt-1">{t('projects.subtitle')}</p>
        </div>

        <Dialog open={open} onOpenChange={setOpen}>
          <DialogTrigger asChild>
            <Button size="sm">
              <Plus className="h-3.5 w-3.5" /> {t('projects.new')}
            </Button>
          </DialogTrigger>
          <DialogContent>
            <DialogHeader>
              <DialogTitle>{t('projects.createTitle')}</DialogTitle>
              <DialogDescription>{t('projects.createDesc')}</DialogDescription>
            </DialogHeader>
            <form onSubmit={handleCreate} className="space-y-4">
              <div className="space-y-1.5">
                <Label>{t('projects.name')}</Label>
                <Input placeholder="core-platform" value={name} onChange={(e) => setName(e.target.value)} required />
              </div>
              <div className="space-y-1.5">
                <Label>{t('projects.desc')}</Label>
                <Textarea placeholder={t('projects.descPlaceholder')} value={description} onChange={(e) => setDescription(e.target.value)} />
              </div>
              <DialogFooter>
                <Button type="submit" disabled={loading}>
                  {loading ? t('projects.creating') : t('projects.createBtn')}
                </Button>
              </DialogFooter>
            </form>
          </DialogContent>
        </Dialog>
      </div>

      {projects.length === 0 ? (
        <Card className="border-dashed">
          <CardContent className="flex flex-col items-center justify-center py-16 text-center">
            <div className="flex h-11 w-11 items-center justify-center rounded-xl bg-secondary border border-border mb-3">
              <FolderKanban className="h-5 w-5 text-muted-foreground" />
            </div>
            <h3 className="text-sm font-medium">{t('projects.emptyTitle')}</h3>
            <p className="text-xs text-muted-foreground mt-1 max-w-sm">{t('projects.emptyDesc')}</p>
            <Button size="sm" className="mt-4" onClick={() => setOpen(true)}>
              <Plus className="h-3.5 w-3.5" /> {t('projects.emptyBtn')}
            </Button>
          </CardContent>
        </Card>
      ) : (
        <div className="grid grid-cols-1 gap-4 md:grid-cols-2 xl:grid-cols-3">
          {projects.map((p) => (
            <Link key={p.id} to={`/projects/${p.id}`} className="group block">
              <Card className="h-full transition-all hover:border-foreground/25 hover:bg-card/90">
                <CardHeader className="pb-3">
                  <div className="flex items-start justify-between gap-2">
                    <div className="flex items-center gap-2.5 min-w-0">
                      <div className="flex h-8 w-8 shrink-0 items-center justify-center rounded-lg bg-secondary border border-border">
                        <Boxes className="h-4 w-4 text-emerald-400" />
                      </div>
                      <div className="min-w-0">
                        <CardTitle className="truncate group-hover:text-foreground">{p.name}</CardTitle>
                        <div className="text-[11px] font-mono text-muted-foreground mt-0.5 truncate">{p.slug}</div>
                      </div>
                    </div>
                    <Button
                      variant="ghost"
                      size="icon"
                      className="h-8 w-8 shrink-0 text-muted-foreground hover:text-rose-400 lg:h-7 lg:w-7 lg:opacity-0 lg:group-hover:opacity-100"
                      onClick={(e) => handleDelete(e, p)}
                    >
                      <Trash2 className="h-3.5 w-3.5" />
                    </Button>
                  </div>
                </CardHeader>
                <CardContent className="space-y-4">
                  <p className="text-xs text-muted-foreground line-clamp-2 min-h-[2rem]">
                    {p.description || t('projects.noDesc')}
                  </p>
                  <div className="flex items-center justify-between pt-3 border-t border-border/60 text-xs">
                    <div className="flex items-center gap-2 font-mono">
                      <Badge variant={p.running_count > 0 ? 'success' : 'secondary'}>
                        <StatusDot status={p.running_count > 0 ? 'running' : 'stopped'} pulse={p.running_count > 0} />
                        {p.running_count}/{p.service_count} {t('projects.runningOf')}
                      </Badge>
                    </div>
                    <span className="flex items-center gap-1 text-[11px] text-muted-foreground group-hover:text-foreground transition-colors">
                      {formatRelativeTime(p.updated_at, lang)}
                      <ArrowRight className="h-3 w-3" />
                    </span>
                  </div>
                </CardContent>
              </Card>
            </Link>
          ))}
        </div>
      )}
    </div>
  )
}
