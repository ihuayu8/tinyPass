import React, { useEffect, useState, useTransition } from 'react'
import { Link, NavLink, Outlet, useLocation, useNavigate } from 'react-router-dom'
import { Command } from 'cmdk'
import {
  Activity,
  ArrowRightLeft,
  Bell,
  Bot,
  Boxes,
  ChevronDown,
  Command as CommandIcon,
  Container,
  Cpu,
  Database,
  FileKey2,
  FolderKanban,
  Languages,
  LayoutDashboard,
  LogOut,
  Menu,
  Moon,
  ScrollText,
  Search,
  Server,
  Settings,
  ShieldCheck,
  Sparkles,
  Sun,
  X,
  Zap,
} from 'lucide-react'
import { cn } from '@/lib/utils'
import { api, type NodeItem, type Project, type User } from '@/lib/api'
import { useI18n, type TranslationKey } from '@/lib/i18n'
import { Badge, Button, StatusDot } from '@/components/ui/primitives'
import { AIAssistantLazy, preloadAIAssistant, preloadRoute } from '@/lib/routePreload'

const AIAssistant = AIAssistantLazy.Component

// Delayed fallback inside <Layout>'s <Outlet />: stays invisible for the first 120ms so fast
// cached/preloaded route chunks never flash a skeleton, while slow links show a clean themed shell.
function RouteContentFallback() {
  const [visible, setVisible] = useState(false)
  useEffect(() => {
    const id = window.setTimeout(() => setVisible(true), 120)
    return () => window.clearTimeout(id)
  }, [])
  if (!visible) return null
  return (
    <div className="animate-tp-fade space-y-5">
      <div className="flex items-center justify-between gap-4">
        <div className="space-y-2">
          <div className="h-6 w-44 rounded-md bg-secondary/70 animate-pulse" />
          <div className="h-3.5 w-72 max-w-full rounded-md bg-secondary/50 animate-pulse" />
        </div>
        <div className="h-8 w-24 rounded-md bg-secondary/60 animate-pulse" />
      </div>
      <div className="grid grid-cols-1 gap-4 sm:grid-cols-2 xl:grid-cols-4">
        {[0, 1, 2, 3].map((i) => (
          <div key={i} className="h-28 rounded-xl border border-border/60 bg-card/50 p-4 space-y-3">
            <div className="h-3 w-24 rounded bg-secondary/60 animate-pulse" />
            <div className="h-7 w-20 rounded bg-secondary/70 animate-pulse" />
            <div className="h-2 w-full rounded bg-secondary/50 animate-pulse" />
          </div>
        ))}
      </div>
      <div className="h-64 rounded-xl border border-border/60 bg-card/50 animate-pulse" />
    </div>
  )
}

interface LayoutProps {
  user: User
  dbDialect: string
  version: string
  onLogout: () => void
}

interface NavItem {
  to: string
  key: TranslationKey
  icon: React.ComponentType<{ className?: string }>
  end?: boolean
  adminOnly?: boolean
  matchPrefixes?: string[]
}

interface NavGroup {
  id: string
  labelKey: TranslationKey
  items: NavItem[]
}

const navGroups: NavGroup[] = [
  {
    id: 'workspace',
    labelKey: 'nav.group.workspace',
    items: [
      { to: '/', key: 'nav.overview', icon: LayoutDashboard, end: true },
      { to: '/projects', key: 'nav.projects', icon: FolderKanban, matchPrefixes: ['/services/'] },
      { to: '/configmaps', key: 'nav.configmaps', icon: FileKey2 },
      { to: '/templates', key: 'nav.templates', icon: Sparkles },
      { to: '/migrate', key: 'nav.migrate', icon: ArrowRightLeft, adminOnly: true },
    ],
  },
  {
    id: 'infra',
    labelKey: 'nav.group.infra',
    items: [
      { to: '/nodes', key: 'nav.nodes', icon: Server },
      { to: '/registries', key: 'nav.registries', icon: Container },
    ],
  },
  {
    id: 'observability',
    labelKey: 'nav.group.observability',
    items: [
      { to: '/monitoring', key: 'nav.monitoring', icon: Activity },
      { to: '/alerts', key: 'nav.alerts', icon: Bell },
    ],
  },
  {
    id: 'system',
    labelKey: 'nav.group.system',
    items: [
      { to: '/users', key: 'nav.users', icon: ShieldCheck, adminOnly: true },
      { to: '/audit', key: 'nav.audit', icon: ScrollText, adminOnly: true },
      { to: '/settings', key: 'nav.settings', icon: Settings },
    ],
  },
]

const navItems: NavItem[] = navGroups.flatMap((g) => g.items)

const COLLAPSED_GROUPS_KEY = 'tinypass_nav_collapsed_groups'

export function Layout({ user, dbDialect, version, onLogout }: LayoutProps) {
  const navigate = useNavigate()
  const location = useLocation()
  const { lang, toggleLang, t } = useI18n()
  const [dark, setDark] = useState(() => document.documentElement.classList.contains('dark'))
  const [cmdOpen, setCmdOpen] = useState(false)
  const [aiOpen, setAiOpen] = useState(false)
  const [aiMounted, setAiMounted] = useState(false)
  useEffect(() => { if (aiOpen) setAiMounted(true) }, [aiOpen])
  const [navPending, startNavTransition] = useTransition()
  const [pendingPath, setPendingPath] = useState<string | null>(null)
  const [mobileNavOpen, setMobileNavOpen] = useState(false)

  useEffect(() => {
    if (!navPending) setPendingPath(null)
  }, [navPending])

  const smoothNavigate = (to: string, onNavigate?: () => void) => {
    onNavigate?.()
    if (to === location.pathname) return
    void preloadRoute(to)
    setPendingPath(to)
    startNavTransition(() => {
      navigate(to)
    })
  }
  const [nodes, setNodes] = useState<NodeItem[]>([])
  const [projects, setProjects] = useState<Project[]>([])
  const [collapsedGroups, setCollapsedGroups] = useState<Record<string, boolean>>(() => {
    try {
      const raw = localStorage.getItem(COLLAPSED_GROUPS_KEY)
      return raw ? JSON.parse(raw) : {}
    } catch {
      return {}
    }
  })

  const toggleGroup = (groupId: string) => {
    setCollapsedGroups((prev) => {
      const next = { ...prev, [groupId]: !prev[groupId] }
      try {
        localStorage.setItem(COLLAPSED_GROUPS_KEY, JSON.stringify(next))
      } catch {}
      return next
    })
  }

  const isItemVisible = (item: NavItem) => !(item.adminOnly && user.global_role === 'member')

  const isItemActive = (item: NavItem, navLinkActive: boolean) => {
    if (navLinkActive) return true
    if (item.matchPrefixes?.some((prefix) => location.pathname.startsWith(prefix))) return true
    return false
  }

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
      if (e.key === 'Escape') {
        setMobileNavOpen(false)
        setCmdOpen(false)
      }
    }
    document.addEventListener('keydown', down)
    return () => document.removeEventListener('keydown', down)
  }, [])

  // Close the mobile drawer whenever the route changes and ensure the active group is expanded
  useEffect(() => {
    setMobileNavOpen(false)
    const activeGroup = navGroups.find((g) =>
      g.items.some((item) => {
        if (item.end) return location.pathname === item.to
        return (
          location.pathname === item.to ||
          location.pathname.startsWith(item.to + '/') ||
          Boolean(item.matchPrefixes?.some((p) => location.pathname.startsWith(p)))
        )
      }),
    )
    if (activeGroup && collapsedGroups[activeGroup.id]) {
      setCollapsedGroups((prev) => {
        const next = { ...prev, [activeGroup.id]: false }
        try {
          localStorage.setItem(COLLAPSED_GROUPS_KEY, JSON.stringify(next))
        } catch {}
        return next
      })
    }
  }, [location.pathname])

  // Lock page scroll while the mobile drawer is open
  useEffect(() => {
    if (!mobileNavOpen) return
    const prev = document.body.style.overflow
    document.body.style.overflow = 'hidden'
    return () => {
      document.body.style.overflow = prev
    }
  }, [mobileNavOpen])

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

  /** Shared sidebar body: rendered in the desktop rail and in the mobile slide-over */
  const renderSidebarBody = (onNavigate?: () => void) => (
    <>
      {/* Brand */}
      <div className="flex h-14 items-center justify-between border-b border-border/70 px-4">
        <Link to="/" className="group flex items-center gap-2.5" onClick={onNavigate}>
          <div className="flex h-7 w-7 items-center justify-center rounded-lg bg-foreground text-background shadow-xs transition-transform group-hover:scale-105">
            <Zap className="h-4 w-4 fill-current" />
          </div>
          <div className="flex flex-col">
            <span className="text-sm font-semibold leading-none tracking-tight">tinyPass</span>
            <span className="mt-0.5 text-[10px] font-mono text-muted-foreground">v{version}</span>
          </div>
        </Link>
        <div className="flex items-center gap-1.5">
          <Badge variant="outline" className="h-5 px-1.5 py-0 font-mono text-[10px]">
            <Database className="h-2.5 w-2.5" />
            {dbDialect}
          </Badge>
          {onNavigate && (
            <Button variant="ghost" size="icon" className="-mr-1.5 h-9 w-9" onClick={onNavigate} aria-label="Close navigation">
              <X className="h-4 w-4" />
            </Button>
          )}
        </div>
      </div>

      {/* Command Palette & AI Assistant Triggers */}
      <div className="space-y-1.5 px-3 pb-2 pt-3">
        <button
          onClick={() => {
            onNavigate?.()
            setCmdOpen(true)
          }}
          className="flex w-full cursor-pointer items-center justify-between rounded-lg border border-border bg-background/60 px-2.5 py-2 text-xs text-muted-foreground transition-colors hover:border-foreground/20 hover:text-foreground lg:py-1.5"
        >
          <span className="flex items-center gap-2">
            <Search className="h-3.5 w-3.5" />
            {t('nav.quickJump')}
          </span>
          <kbd className="hidden items-center gap-0.5 rounded border border-border bg-secondary px-1.5 py-0.5 font-mono text-[10px] lg:inline-flex">
            <CommandIcon className="h-2.5 w-2.5" />K
          </kbd>
        </button>

        <button
          onMouseEnter={() => { void preloadAIAssistant() }}
          onFocus={() => { void preloadAIAssistant() }}
          onClick={() => {
            onNavigate?.()
            setAiOpen(true)
          }}
          className="flex w-full cursor-pointer items-center justify-between rounded-lg border border-blue-500/30 bg-gradient-to-r from-blue-500/10 via-indigo-500/10 to-emerald-500/10 px-2.5 py-2 text-xs font-medium text-foreground transition-all hover:border-blue-500/50 hover:from-blue-500/15 hover:to-emerald-500/15 lg:py-1.5"
        >
          <span className="flex items-center gap-2">
            <Sparkles className="h-3.5 w-3.5 text-blue-400" />
            {lang === 'zh' ? 'AI 运维助手' : 'AI Assistant'}
          </span>
          <kbd className="hidden items-center gap-0.5 rounded border border-blue-500/30 bg-background/60 px-1.5 py-0.5 font-mono text-[10px] text-blue-300 lg:inline-flex">
            <CommandIcon className="h-2.5 w-2.5" />J
          </kbd>
        </button>
      </div>

      {/* Categorized Primary Nav */}
      <nav className="flex-1 space-y-3.5 overflow-y-auto px-3 py-2.5">
        {navGroups.map((group, idx) => {
          const visibleItems = group.items.filter(isItemVisible)
          if (visibleItems.length === 0) return null
          const collapsed = Boolean(collapsedGroups[group.id])
          return (
            <div key={group.id} className={cn(idx > 0 && 'border-t border-border/50 pt-3')}>
              <button
                type="button"
                onClick={() => toggleGroup(group.id)}
                className="group mb-1 flex w-full cursor-pointer items-center justify-between px-2 py-0.5 text-[10px] font-semibold uppercase tracking-wider text-muted-foreground/70 transition-colors hover:text-muted-foreground"
              >
                <span>{t(group.labelKey)}</span>
                <ChevronDown
                  className={cn(
                    'h-3 w-3 opacity-50 transition-transform duration-150 group-hover:opacity-100',
                    collapsed && '-rotate-90',
                  )}
                />
              </button>
              {!collapsed && (
                <div className="space-y-0.5">
                  {visibleItems.map((item) => {
                    const Icon = item.icon
                    const isTransitionTarget = navPending && pendingPath === item.to
                    return (
                      <NavLink
                        key={item.to}
                        to={item.to}
                        end={item.end}
                        onMouseEnter={() => { void preloadRoute(item.to) }}
                        onFocus={() => { void preloadRoute(item.to) }}
                        onPointerDown={() => { void preloadRoute(item.to) }}
                        onClick={(e) => {
                          if (e.metaKey || e.ctrlKey || e.shiftKey || e.altKey || e.button !== 0) {
                            onNavigate?.()
                            return
                          }
                          e.preventDefault()
                          smoothNavigate(item.to, onNavigate)
                        }}
                        className={({ isActive }) =>
                          cn(
                            'flex items-center gap-2.5 rounded-lg px-2.5 py-2 text-[13px] font-medium transition-all duration-150 lg:py-1.5',
                            isTransitionTarget || isItemActive(item, isActive)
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
                </div>
              )}
            </div>
          )
        })}
      </nav>

      {/* Footer User Profile + Theme & Language Switcher */}
      <div className="space-y-2 border-t border-border/70 p-3 pb-[max(0.75rem,env(safe-area-inset-bottom))] lg:pb-3">
        <div className="flex items-center justify-between gap-1 px-1">
          <div className="flex min-w-0 items-center gap-2">
            <div className="flex h-7 w-7 shrink-0 items-center justify-center rounded-full border border-border bg-secondary text-xs font-semibold uppercase">
              {user.name.slice(0, 2)}
            </div>
            <div className="min-w-0">
              <div className="truncate text-xs font-medium leading-none">{user.name}</div>
              <div className="mt-0.5 truncate text-[10px] text-muted-foreground">{t(`role.${user.global_role}` as TranslationKey)}</div>
            </div>
          </div>
          <div className="flex shrink-0 items-center gap-0.5">
            <Button variant="ghost" size="icon" className="h-8 w-8 lg:h-7 lg:w-7" onClick={toggleLang} title={t('nav.toggleLang')}>
              <span className="font-mono text-[10px] font-semibold">{lang === 'zh' ? 'EN' : '中'}</span>
            </Button>
            <Button variant="ghost" size="icon" className="h-8 w-8 lg:h-7 lg:w-7" onClick={toggleTheme} title={t('nav.toggleTheme')}>
              {dark ? <Sun className="h-3.5 w-3.5" /> : <Moon className="h-3.5 w-3.5" />}
            </Button>
            <Button variant="ghost" size="icon" className="h-8 w-8 lg:h-7 lg:w-7" onClick={onLogout} title={t('nav.signOut')}>
              <LogOut className="h-3.5 w-3.5" />
            </Button>
          </div>
        </div>
      </div>
    </>
  )

  return (
    <div className="flex min-h-[100dvh] bg-background text-foreground">
      {/* Desktop Sidebar */}
      <aside className="sticky top-0 hidden h-screen w-60 shrink-0 flex-col border-r border-border bg-card/60 backdrop-blur-sm lg:flex">
        {renderSidebarBody()}
      </aside>

      {/* Mobile Slide-over Navigation */}
      {mobileNavOpen && (
        <div className="fixed inset-0 z-50 lg:hidden" role="dialog" aria-modal="true">
          <div
            className="animate-tp-fade absolute inset-0 bg-black/60 backdrop-blur-[2px]"
            onClick={() => setMobileNavOpen(false)}
          />
          <aside className="animate-tp-drawer absolute inset-y-0 left-0 flex w-[86%] max-w-[300px] flex-col border-r border-border bg-card shadow-2xl">
            {renderSidebarBody(() => setMobileNavOpen(false))}
          </aside>
        </div>
      )}

      {/* Main Content */}
      <div className="flex min-w-0 flex-1 flex-col">
        {/* Mobile Top Bar */}
        <header className="sticky top-0 z-30 flex min-h-14 items-center justify-between gap-2 border-b border-border bg-background/85 px-3 pt-[env(safe-area-inset-top)] backdrop-blur-md lg:hidden">
          <div className="flex items-center gap-2">
            <Button
              variant="ghost"
              size="icon"
              className="h-9 w-9"
              onClick={() => setMobileNavOpen(true)}
              aria-label={lang === 'zh' ? '打开导航菜单' : 'Open navigation'}
            >
              <Menu className="h-[18px] w-[18px]" />
            </Button>
            <Link to="/" className="flex items-center gap-2">
              <div className="flex h-6 w-6 items-center justify-center rounded-md bg-foreground text-background">
                <Zap className="h-3.5 w-3.5 fill-current" />
              </div>
              <span className="text-sm font-semibold tracking-tight">tinyPass</span>
              <span className="font-mono text-[10px] text-muted-foreground">v{version}</span>
            </Link>
          </div>
          <div className="flex items-center gap-1">
            <Button
              variant="ghost"
              size="icon"
              className="h-9 w-9"
              onClick={() => setCmdOpen(true)}
              aria-label={t('nav.quickJump')}
            >
              <Search className="h-4 w-4" />
            </Button>
            <Button variant="ghost" size="icon" className="h-9 w-9" onClick={toggleTheme} aria-label={t('nav.toggleTheme')}>
              {dark ? <Sun className="h-4 w-4" /> : <Moon className="h-4 w-4" />}
            </Button>
          </div>
        </header>

        <main className="relative mx-auto w-full max-w-[1440px] flex-1 px-4 pb-24 pt-5 sm:px-6 sm:pb-10 sm:pt-6 lg:px-8 lg:pb-6 lg:pt-6">
          {navPending && (
            <div className="pointer-events-none fixed inset-x-0 top-0 z-50 h-0.5 overflow-hidden bg-transparent lg:left-60">
              <div className="animate-tp-progress h-full w-full bg-gradient-to-r from-transparent via-sky-400 to-transparent" />
            </div>
          )}
          <React.Suspense fallback={<RouteContentFallback />}>
            <Outlet />
          </React.Suspense>
        </main>
      </div>

      {/* Global Command Palette (Cmd+K) */}
      {cmdOpen && (
        <div
          className="fixed inset-0 z-50 flex items-start justify-center bg-black/70 px-3 pt-[10vh] backdrop-blur-[2px] sm:px-4 sm:pt-[15vh]"
          onClick={() => setCmdOpen(false)}
        >
          <div
            className="animate-tp-sheet w-full max-w-lg overflow-hidden rounded-xl border border-border bg-popover shadow-2xl"
            onClick={(e) => e.stopPropagation()}
          >
            <Command className="flex flex-col">
              <div className="flex items-center border-b border-border px-3">
                <Search className="mr-2 h-4 w-4 shrink-0 text-muted-foreground" />
                <Command.Input
                  autoFocus
                  placeholder={t('nav.cmdPlaceholder')}
                  className="flex h-11 w-full bg-transparent py-3 text-sm outline-none placeholder:text-muted-foreground"
                />
              </div>
              <Command.List className="max-h-[55dvh] overflow-y-auto p-2 text-xs sm:max-h-80">
                <Command.Empty className="py-6 text-center text-muted-foreground">{t('nav.cmdEmpty')}</Command.Empty>
                <Command.Group heading={t('nav.cmdNavGroup')} className="px-2 py-1 text-[10px] font-semibold uppercase tracking-wider text-muted-foreground">
                  {navItems
                    .filter(isItemVisible)
                    .map((item) => (
                    <Command.Item
                      key={item.to}
                      onMouseEnter={() => { void preloadRoute(item.to) }}
                      onSelect={() => {
                        smoothNavigate(item.to)
                        setCmdOpen(false)
                      }}
                      className="flex cursor-pointer items-center gap-2.5 rounded-md px-2.5 py-2.5 text-xs text-foreground aria-selected:bg-accent sm:py-2"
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
                    className="flex cursor-pointer items-center gap-2.5 rounded-md px-2.5 py-2.5 text-xs text-foreground aria-selected:bg-accent sm:py-2"
                  >
                    <Bot className="h-3.5 w-3.5 text-blue-400" />
                    {lang === 'zh' ? '打开 AI 运维助手 (⌘J)' : 'Open AI Assistant (⌘J)'}
                  </Command.Item>
                  <Command.Item
                    onSelect={() => {
                      toggleLang()
                      setCmdOpen(false)
                    }}
                    className="flex cursor-pointer items-center gap-2.5 rounded-md px-2.5 py-2.5 text-xs text-foreground aria-selected:bg-accent sm:py-2"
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
                        className="flex cursor-pointer items-center justify-between gap-2 rounded-md px-2.5 py-2.5 text-xs text-foreground aria-selected:bg-accent sm:py-2"
                      >
                        <span className="flex min-w-0 items-center gap-2">
                          <StatusDot status={n.status} />
                          <Cpu className="h-3.5 w-3.5 shrink-0 text-muted-foreground" />
                          <span className="truncate">{n.name}</span>
                        </span>
                        <span className="shrink-0 font-mono text-[11px] text-muted-foreground">{n.public_ip || '—'}</span>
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
                        className="flex cursor-pointer items-center justify-between gap-2 rounded-md px-2.5 py-2.5 text-xs text-foreground aria-selected:bg-accent sm:py-2"
                      >
                        <span className="flex min-w-0 items-center gap-2">
                          <Boxes className="h-3.5 w-3.5 shrink-0 text-muted-foreground" />
                          <span className="truncate">{p.name}</span>
                        </span>
                        <span className="shrink-0 font-mono text-[11px] text-muted-foreground">{p.service_count}</span>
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
          onMouseEnter={() => { void preloadAIAssistant() }}
          onFocus={() => { void preloadAIAssistant() }}
          onClick={() => setAiOpen(true)}
          title={lang === 'zh' ? '打开 tinyPass AI 助手 (⌘J)' : 'Open tinyPass AI Assistant (⌘J)'}
          aria-label={lang === 'zh' ? '打开 AI 助手' : 'Open AI Assistant'}
          className="fixed bottom-[max(1.25rem,env(safe-area-inset-bottom))] right-4 z-40 flex h-11 w-11 cursor-pointer items-center justify-center gap-2 rounded-full border border-blue-500/40 bg-background/90 text-xs font-medium text-foreground shadow-lg shadow-blue-500/10 backdrop-blur-md transition-all hover:scale-105 hover:border-blue-400/70 hover:shadow-blue-500/20 sm:right-5 sm:h-auto sm:w-auto sm:px-3.5 sm:py-2"
        >
          <Sparkles className="h-4 w-4 text-blue-400 sm:h-3.5 sm:w-3.5" />
          <span className="sr-only sm:not-sr-only">{lang === 'zh' ? 'AI 助手' : 'AI Copilot'}</span>
        </button>
      )}

      {/* Global In-page AI Assistant Drawer */}
      {(aiOpen || aiMounted) && <React.Suspense fallback={null}><AIAssistant open={aiOpen} onClose={() => setAiOpen(false)} user={user} /></React.Suspense>}
    </div>
  )
}
