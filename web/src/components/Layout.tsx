import React, { useEffect, useState } from 'react'
import { Link, NavLink, Outlet, useNavigate } from 'react-router-dom'
import { Command } from 'cmdk'
import {
  Activity,
  Bell,
  Bot,
  Boxes,
  Command as CommandIcon,
  Container,
  Cpu,
  Database,
  FolderKanban,
  Languages,
  LayoutDashboard,
  LogOut,
  Moon,
  Search,
  Server,
  Settings,
  ShieldCheck,
  Sparkles,
  Sun,
  Zap,
} from 'lucide-react'
import { cn } from '@/lib/utils'
import { api, type NodeItem, type Project, type User } from '@/lib/api'
import { useI18n, type TranslationKey } from '@/lib/i18n'
import { Badge, Button, StatusDot } from '@/components/ui/primitives'
import { AIAssistant } from '@/components/AIAssistant'

interface LayoutProps {
  user: User
  dbDialect: string
  version: string
  onLogout: () => void
}

const navItems: { to: string; key: TranslationKey; icon: React.ComponentType<{ className?: string }>; end?: boolean }[] = [
  { to: '/', key: 'nav.overview', icon: LayoutDashboard, end: true },
  { to: '/projects', key: 'nav.projects', icon: FolderKanban },
  { to: '/templates', key: 'nav.templates', icon: Sparkles },
  { to: '/nodes', key: 'nav.nodes', icon: Server },
  { to: '/monitoring', key: 'nav.monitoring', icon: Activity },
  { to: '/alerts', key: 'nav.alerts', icon: Bell },
  { to: '/registries', key: 'nav.registries', icon: Container },
  { to: '/users', key: 'nav.users', icon: ShieldCheck },
  { to: '/settings', key: 'nav.settings', icon: Settings },
]

export function Layout({ user, dbDialect, version, onLogout }: LayoutProps) {
  const navigate = useNavigate()
  const { lang, toggleLang, t } = useI18n()
  const [dark, setDark] = useState(() => document.documentElement.classList.contains('dark'))
  const [cmdOpen, setCmdOpen] = useState(false)
  const [aiOpen, setAiOpen] = useState(false)
  const [nodes, setNodes] = useState<NodeItem[]>([])
  const [projects, setProjects] = useState<Project[]>([])

  useEffect(() => {
    const down = (e: KeyboardEvent) => {
      if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 'k') {
        e.preventDefault()
        setCmdOpen((o) => !o)
      }
      if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 'j') {
        e.preventDefault()
        setAiOpen((o) => !o)
      }
    }
    document.addEventListener('keydown', down)
    return () => document.removeEventListener('keydown', down)
  }, [])

  useEffect(() => {
    if (!cmdOpen) return
    api.listNodes().then(setNodes).catch(() => {})
    api.listProjects().then(setProjects).catch(() => {})
  }, [cmdOpen])

  const toggleTheme = () => {
    const next = !dark
    setDark(next)
    document.documentElement.classList.toggle('dark', next)
  }

  return (
    <div className="flex min-h-screen bg-background text-foreground">
      {/* Sidebar */}
      <aside className="sticky top-0 flex h-screen w-60 shrink-0 flex-col border-r border-border bg-card/60 backdrop-blur-sm">
        {/* Brand */}
        <div className="flex h-14 items-center justify-between px-4 border-b border-border/70">
          <Link to="/" className="flex items-center gap-2.5 group">
            <div className="flex h-7 w-7 items-center justify-center rounded-lg bg-foreground text-background shadow-xs transition-transform group-hover:scale-105">
              <Zap className="h-4 w-4 fill-current" />
            </div>
            <div className="flex flex-col">
              <span className="text-sm font-semibold tracking-tight leading-none">tinyPass</span>
              <span className="text-[10px] font-mono text-muted-foreground mt-0.5">v{version}</span>
            </div>
          </Link>
          <Badge variant="outline" className="font-mono text-[10px] px-1.5 py-0 h-5">
            <Database className="h-2.5 w-2.5" />
            {dbDialect}
          </Badge>
        </div>

        {/* Command Palette & AI Assistant Triggers */}
        <div className="px-3 pt-3 pb-2 space-y-1.5">
          <button
            onClick={() => setCmdOpen(true)}
            className="flex w-full items-center justify-between rounded-lg border border-border bg-background/60 px-2.5 py-1.5 text-xs text-muted-foreground transition-colors hover:border-foreground/20 hover:text-foreground cursor-pointer"
          >
            <span className="flex items-center gap-2">
              <Search className="h-3.5 w-3.5" />
              {t('nav.quickJump')}
            </span>
            <kbd className="inline-flex items-center gap-0.5 rounded border border-border bg-secondary px-1.5 py-0.5 font-mono text-[10px]">
              <CommandIcon className="h-2.5 w-2.5" />K
            </kbd>
          </button>

          <button
            onClick={() => setAiOpen(true)}
            className="flex w-full items-center justify-between rounded-lg border border-blue-500/30 bg-gradient-to-r from-blue-500/10 via-indigo-500/10 to-emerald-500/10 px-2.5 py-1.5 text-xs font-medium text-foreground transition-all hover:border-blue-500/50 hover:from-blue-500/15 hover:to-emerald-500/15 cursor-pointer"
          >
            <span className="flex items-center gap-2">
              <Sparkles className="h-3.5 w-3.5 text-blue-400" />
              {lang === 'zh' ? 'AI 运维助手' : 'AI Assistant'}
            </span>
            <kbd className="inline-flex items-center gap-0.5 rounded border border-blue-500/30 bg-background/60 px-1.5 py-0.5 font-mono text-[10px] text-blue-300">
              <CommandIcon className="h-2.5 w-2.5" />J
            </kbd>
          </button>
        </div>

        {/* Primary Nav */}
        <nav className="flex-1 space-y-0.5 px-3 py-2 overflow-y-auto">
          <div className="px-2 pb-1.5 pt-1 text-[10px] font-semibold uppercase tracking-wider text-muted-foreground/70">
            {t('nav.section')}
          </div>
          {navItems.map((item) => {
            if (item.to === '/users' && user.global_role === 'member') return null
            const Icon = item.icon
            return (
              <NavLink
                key={item.to}
                to={item.to}
                end={item.end}
                className={({ isActive }) =>
                  cn(
                    'flex items-center gap-2.5 rounded-lg px-2.5 py-2 text-[13px] font-medium transition-all duration-150',
                    isActive
                      ? 'bg-accent text-foreground shadow-[inset_0_1px_0_0_rgba(255,255,255,0.05)]'
                      : 'text-muted-foreground hover:bg-accent/50 hover:text-foreground',
                  )
                }
              >
                <Icon className="h-4 w-4 shrink-0 opacity-85" />
                <span>{t(item.key)}</span>
              </NavLink>
            )
          })}
        </nav>

        {/* Footer User Profile + Theme & Language Switcher */}
        <div className="border-t border-border/70 p-3 space-y-2">
          <div className="flex items-center justify-between px-1 gap-1">
            <div className="flex items-center gap-2 min-w-0">
              <div className="flex h-7 w-7 shrink-0 items-center justify-center rounded-full bg-secondary border border-border text-xs font-semibold uppercase">
                {user.name.slice(0, 2)}
              </div>
              <div className="min-w-0">
                <div className="truncate text-xs font-medium leading-none">{user.name}</div>
                <div className="truncate text-[10px] text-muted-foreground mt-0.5">{t(`role.${user.global_role}` as TranslationKey)}</div>
              </div>
            </div>
            <div className="flex items-center gap-0.5 shrink-0">
              <Button variant="ghost" size="icon" className="h-7 w-7" onClick={toggleLang} title={t('nav.toggleLang')}>
                <span className="font-mono text-[10px] font-semibold">{lang === 'zh' ? 'EN' : '中'}</span>
              </Button>
              <Button variant="ghost" size="icon" className="h-7 w-7" onClick={toggleTheme} title={t('nav.toggleTheme')}>
                {dark ? <Sun className="h-3.5 w-3.5" /> : <Moon className="h-3.5 w-3.5" />}
              </Button>
              <Button variant="ghost" size="icon" className="h-7 w-7" onClick={onLogout} title={t('nav.signOut')}>
                <LogOut className="h-3.5 w-3.5" />
              </Button>
            </div>
          </div>
        </div>
      </aside>

      {/* Main Content */}
      <div className="flex flex-1 flex-col min-w-0">
        <main className="flex-1 mx-auto w-full max-w-[1440px] px-6 py-6 lg:px-8">
          <Outlet />
        </main>
      </div>

      {/* Global Command Palette (Cmd+K) */}
      {cmdOpen && (
        <div
          className="fixed inset-0 z-50 flex items-start justify-center bg-black/70 backdrop-blur-[2px] pt-[15vh]"
          onClick={() => setCmdOpen(false)}
        >
          <div
            className="w-full max-w-lg overflow-hidden rounded-xl border border-border bg-popover shadow-2xl"
            onClick={(e) => e.stopPropagation()}
          >
            <Command className="flex flex-col">
              <div className="flex items-center border-b border-border px-3">
                <Search className="mr-2 h-4 w-4 text-muted-foreground" />
                <Command.Input
                  autoFocus
                  placeholder={t('nav.cmdPlaceholder')}
                  className="flex h-11 w-full bg-transparent py-3 text-sm outline-none placeholder:text-muted-foreground"
                />
              </div>
              <Command.List className="max-h-80 overflow-y-auto p-2 text-xs">
                <Command.Empty className="py-6 text-center text-muted-foreground">{t('nav.cmdEmpty')}</Command.Empty>
                <Command.Group heading={t('nav.cmdNavGroup')} className="px-2 py-1 text-[10px] font-semibold uppercase tracking-wider text-muted-foreground">
                  {navItems.map((item) => (
                    <Command.Item
                      key={item.to}
                      onSelect={() => {
                        navigate(item.to)
                        setCmdOpen(false)
                      }}
                      className="flex items-center gap-2.5 rounded-md px-2.5 py-2 text-xs text-foreground cursor-pointer aria-selected:bg-accent"
                    >
                      <item.icon className="h-3.5 w-3.5 text-muted-foreground" />
                      {t(item.key)}
                    </Command.Item>
                  ))}
                  <Command.Item
                    onSelect={() => {
                      setCmdOpen(false)
                      setAiOpen(true)
                    }}
                    className="flex items-center gap-2.5 rounded-md px-2.5 py-2 text-xs text-foreground cursor-pointer aria-selected:bg-accent"
                  >
                    <Bot className="h-3.5 w-3.5 text-blue-400" />
                    {lang === 'zh' ? '打开 AI 运维助手 (⌘J)' : 'Open AI Assistant (⌘J)'}
                  </Command.Item>
                  <Command.Item
                    onSelect={() => {
                      toggleLang()
                      setCmdOpen(false)
                    }}
                    className="flex items-center gap-2.5 rounded-md px-2.5 py-2 text-xs text-foreground cursor-pointer aria-selected:bg-accent"
                  >
                    <Languages className="h-3.5 w-3.5 text-muted-foreground" />
                    {t('nav.toggleLang')}
                  </Command.Item>
                </Command.Group>
                {nodes.length > 0 && (
                  <Command.Group heading={t('nav.cmdServersGroup')} className="px-2 py-1 text-[10px] font-semibold uppercase tracking-wider text-muted-foreground">
                    {nodes.map((n) => (
                      <Command.Item
                        key={n.id}
                        onSelect={() => {
                          navigate('/nodes')
                          setCmdOpen(false)
                        }}
                        className="flex items-center justify-between rounded-md px-2.5 py-2 text-xs text-foreground cursor-pointer aria-selected:bg-accent"
                      >
                        <span className="flex items-center gap-2">
                          <StatusDot status={n.status} />
                          <Cpu className="h-3.5 w-3.5 text-muted-foreground" />
                          {n.name}
                        </span>
                        <span className="font-mono text-[11px] text-muted-foreground">{n.host_ip}</span>
                      </Command.Item>
                    ))}
                  </Command.Group>
                )}
                {projects.length > 0 && (
                  <Command.Group heading={t('nav.cmdProjectsGroup')} className="px-2 py-1 text-[10px] font-semibold uppercase tracking-wider text-muted-foreground">
                    {projects.map((p) => (
                      <Command.Item
                        key={p.id}
                        onSelect={() => {
                          navigate(`/projects/${p.id}`)
                          setCmdOpen(false)
                        }}
                        className="flex items-center justify-between rounded-md px-2.5 py-2 text-xs text-foreground cursor-pointer aria-selected:bg-accent"
                      >
                        <span className="flex items-center gap-2">
                          <Boxes className="h-3.5 w-3.5 text-muted-foreground" />
                          {p.name}
                        </span>
                        <span className="font-mono text-[11px] text-muted-foreground">{p.service_count}</span>
                      </Command.Item>
                    ))}
                  </Command.Group>
                )}
              </Command.List>
            </Command>
          </div>
        </div>
      )}

      {/* Floating quick AI Assistant button when drawer is closed */}
      {!aiOpen && (
        <button
          type="button"
          onClick={() => setAiOpen(true)}
          title={lang === 'zh' ? '打开 tinyPass AI 助手 (⌘J)' : 'Open tinyPass AI Assistant (⌘J)'}
          className="fixed bottom-5 right-5 z-40 flex items-center gap-2 rounded-full border border-blue-500/40 bg-background/90 backdrop-blur-md px-3.5 py-2 text-xs font-medium text-foreground shadow-lg shadow-blue-500/10 transition-all hover:scale-105 hover:border-blue-400/70 hover:shadow-blue-500/20 cursor-pointer"
        >
          <Sparkles className="h-3.5 w-3.5 text-blue-400" />
          <span>{lang === 'zh' ? 'AI 助手' : 'AI Copilot'}</span>
        </button>
      )}

      {/* Global In-page AI Assistant Drawer */}
      <AIAssistant open={aiOpen} onClose={() => setAiOpen(false)} user={user} />
    </div>
  )
}
