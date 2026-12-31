import React from 'react'

type Loader<T extends React.ComponentType<any>> = () => Promise<{ default: T }>

export interface PreloadableComponent<T extends React.ComponentType<any>> {
  Component: React.LazyExoticComponent<T>
  preload: () => Promise<void>
}

function lazyWithPreload<T extends React.ComponentType<any>>(loader: Loader<T>): PreloadableComponent<T> {
  let inflight: Promise<{ default: T }> | null = null
  const load = () => {
    if (!inflight) {
      inflight = loader().catch((err) => {
        inflight = null
        throw err
      })
    }
    return inflight
  }
  return {
    Component: React.lazy(load),
    preload: () => load().then(() => undefined).catch(() => undefined),
  }
}

export const OverviewRoute = lazyWithPreload(() =>
  import('@/pages/OverviewPage').then((m) => ({ default: m.OverviewPage })),
)
export const NodesRoute = lazyWithPreload(() =>
  import('@/pages/NodesPage').then((m) => ({ default: m.NodesPage })),
)
export const ProjectsRoute = lazyWithPreload(() =>
  import('@/pages/ProjectsPage').then((m) => ({ default: m.ProjectsPage })),
)
export const ProjectDetailRoute = lazyWithPreload(() =>
  import('@/pages/ProjectDetailPage').then((m) => ({ default: m.ProjectDetailPage })),
)
export const ServiceDetailRoute = lazyWithPreload(() =>
  import('@/pages/ServiceDetailPage').then((m) => ({ default: m.ServiceDetailPage })),
)
export const MonitoringRoute = lazyWithPreload(() =>
  import('@/pages/MonitoringPage').then((m) => ({ default: m.MonitoringPage })),
)
export const ServerMonitoringDetailRoute = lazyWithPreload(() =>
  import('@/pages/ServerMonitoringDetailPage').then((m) => ({ default: m.ServerMonitoringDetailPage })),
)
export const AlertsRoute = lazyWithPreload(() =>
  import('@/pages/AlertsPage').then((m) => ({ default: m.AlertsPage })),
)
export const UsersRoute = lazyWithPreload(() =>
  import('@/pages/UsersPage').then((m) => ({ default: m.UsersPage })),
)
export const AuditLogsRoute = lazyWithPreload(() =>
  import('@/pages/AuditLogsPage').then((m) => ({ default: m.AuditLogsPage })),
)
export const RegistriesRoute = lazyWithPreload(() =>
  import('@/pages/RegistriesPage').then((m) => ({ default: m.RegistriesPage })),
)
export const TemplatesRoute = lazyWithPreload(() =>
  import('@/pages/TemplatesPage').then((m) => ({ default: m.TemplatesPage })),
)
export const ConfigMapsRoute = lazyWithPreload(() =>
  import('@/pages/ConfigMapsPage').then((m) => ({ default: m.ConfigMapsPage })),
)
export const MigrateRoute = lazyWithPreload(() =>
  import('@/pages/MigratePage').then((m) => ({ default: m.MigratePage })),
)
export const SettingsRoute = lazyWithPreload(() =>
  import('@/pages/SettingsPage').then((m) => ({ default: m.SettingsPage })),
)

export const AIAssistantLazy = lazyWithPreload(() =>
  import('@/components/AIAssistant').then((m) => ({ default: m.AIAssistant })),
)
export const ContainerTerminalLazy = lazyWithPreload(() =>
  import('@/components/ContainerTerminal').then((m) => ({ default: m.ContainerTerminal })),
)
export const ServiceMonitoringTabLazy = lazyWithPreload(() =>
  import('@/components/ServiceMonitoringTab').then((m) => ({ default: m.ServiceMonitoringTab })),
)

export function preloadRoute(pathname: string) {
  const path = pathname.split('?')[0].split('#')[0]
  if (path === '/' || path === '') return OverviewRoute.preload()
  if (path === '/nodes') return NodesRoute.preload()
  if (path === '/projects') return ProjectsRoute.preload()
  if (path.startsWith('/projects/')) return ProjectDetailRoute.preload()
  if (path.startsWith('/services/')) return ServiceDetailRoute.preload()
  if (path.startsWith('/monitoring/servers/')) return ServerMonitoringDetailRoute.preload()
  if (path === '/monitoring') return MonitoringRoute.preload()
  if (path === '/alerts') return AlertsRoute.preload()
  if (path === '/registries') return RegistriesRoute.preload()
  if (path === '/templates') return TemplatesRoute.preload()
  if (path === '/configmaps') return ConfigMapsRoute.preload()
  if (path === '/migrate') return MigrateRoute.preload()
  if (path === '/users') return UsersRoute.preload()
  if (path === '/audit') return AuditLogsRoute.preload()
  if (path === '/settings') return SettingsRoute.preload()
  return Promise.resolve()
}

export function preloadAIAssistant() {
  return AIAssistantLazy.preload()
}

// Quietly warms lightweight primary route chunks after initial render settles so sidebar
// switches feel instantaneous while keeping heavy optional bundles (xterm terminal, AI markdown)
// strictly on-demand/hover.
export function startIdleRoutePrefetch(isAdmin: boolean): () => void {
  let cancelled = false
  const timers: number[] = []
  const queue: PreloadableComponent<any>[] = [
    OverviewRoute,
    ProjectsRoute,
    NodesRoute,
    MonitoringRoute,
    ConfigMapsRoute,
    TemplatesRoute,
    RegistriesRoute,
    AlertsRoute,
    SettingsRoute,
    ProjectDetailRoute,
    ServiceDetailRoute,
    ServerMonitoringDetailRoute,
  ]
  if (isAdmin) {
    queue.push(MigrateRoute, UsersRoute, AuditLogsRoute)
  }

  const runNext = (idx: number) => {
    if (cancelled || idx >= queue.length) return
    const fire = () => {
      if (cancelled) return
      void queue[idx].preload().finally(() => {
        if (cancelled) return
        const id = window.setTimeout(() => runNext(idx + 1), 120)
        timers.push(id)
      })
    }
    const ric = (window as any).requestIdleCallback as ((cb: () => void, opts?: { timeout: number }) => number) | undefined
    if (typeof ric === 'function') {
      ric(fire, { timeout: 1200 })
    } else {
      const id = window.setTimeout(fire, 150)
      timers.push(id)
    }
  }

  const startTimer = window.setTimeout(() => runNext(0), 700)
  timers.push(startTimer)

  return () => {
    cancelled = true
    for (const id of timers) {
      window.clearTimeout(id)
    }
  }
}
