import React, { useEffect, useState } from 'react'
import { BrowserRouter, Navigate, Route, Routes } from 'react-router-dom'
import { Toaster } from 'sonner'
import { api, type User } from '@/lib/api'
import { I18nProvider, useI18n } from '@/lib/i18n'
import { Layout } from '@/components/Layout'
import { AuthPage } from '@/pages/AuthPage'
import {
  AlertsRoute,
  AuditLogsRoute,
  ConfigMapsRoute,
  MigrateRoute,
  MonitoringRoute,
  NodesRoute,
  OverviewRoute,
  ProjectDetailRoute,
  ProjectsRoute,
  RegistriesRoute,
  ServerMonitoringDetailRoute,
  ServiceDetailRoute,
  SettingsRoute,
  TemplatesRoute,
  UsersRoute,
  startIdleRoutePrefetch,
} from '@/lib/routePreload'

const OverviewPage = OverviewRoute.Component
const NodesPage = NodesRoute.Component
const ProjectsPage = ProjectsRoute.Component
const ProjectDetailPage = ProjectDetailRoute.Component
const ServiceDetailPage = ServiceDetailRoute.Component
const MonitoringPage = MonitoringRoute.Component
const ServerMonitoringDetailPage = ServerMonitoringDetailRoute.Component
const AlertsPage = AlertsRoute.Component
const UsersPage = UsersRoute.Component
const AuditLogsPage = AuditLogsRoute.Component
const RegistriesPage = RegistriesRoute.Component
const TemplatesPage = TemplatesRoute.Component
const ConfigMapsPage = ConfigMapsRoute.Component
const MigratePage = MigrateRoute.Component
const SettingsPage = SettingsRoute.Component

function AppRoutes() {
  const { t } = useI18n()
  const [booting, setBooting] = useState(true)
  const [needsSetup, setNeedsSetup] = useState(false)
  const [dbDialect, setDbDialect] = useState('sqlite')
  const [version, setVersion] = useState('0.1.0')
  const [user, setUser] = useState<User | null>(null)

  useEffect(() => {
    const boot = async () => {
      try {
        const status = await api.setupStatus()
        setNeedsSetup(status.needs_setup)
        setDbDialect(status.db_dialect)
        setVersion(status.version)
        if (!status.needs_setup) {
          try {
            const me = await api.me()
            setUser(me.user)
          } catch {
            setUser(null)
          }
        }
      } finally {
        setBooting(false)
      }
    }
    boot()
  }, [])

  const canDiagnose = user?.global_role === 'owner' || user?.global_role === 'admin'

  // Warm lightweight primary route chunks during browser idle time once authenticated
  useEffect(() => {
    if (!user) return
    return startIdleRoutePrefetch(canDiagnose)
  }, [user?.id, canDiagnose])

  const refreshUser = () => {
    api.me().then((me) => setUser(me.user)).catch(() => {})
  }

  const handleLogout = async () => {
    await api.logout().catch(() => {})
    setUser(null)
  }

  if (booting) {
    return (
      <div className="flex min-h-screen items-center justify-center bg-background text-xs font-mono text-muted-foreground">
        {t('common.initControlPlane')}
      </div>
    )
  }

  return (
    <BrowserRouter>
      <Toaster theme="dark" position="bottom-right" richColors />
      {!user ? (
        <AuthPage
          needsSetup={needsSetup}
          dbDialect={dbDialect}
          version={version}
          onAuthenticated={(u) => {
            setNeedsSetup(false)
            setUser(u)
          }}
        />
      ) : (
        <Routes>
          <Route element={<Layout user={user} dbDialect={dbDialect} version={version} onLogout={handleLogout} />}>
            <Route path="/" element={<OverviewPage />} />
            <Route path="/nodes" element={<NodesPage canDiagnose={canDiagnose} />} />
            <Route path="/projects" element={<ProjectsPage />} />
            <Route path="/projects/:id" element={<ProjectDetailPage />} />
            <Route path="/configmaps" element={<ConfigMapsPage user={user} />} />
            <Route path="/templates" element={<TemplatesPage />} />
            <Route path="/migrate" element={<MigratePage />} />
            <Route path="/services/:id" element={<ServiceDetailPage canDiagnose={canDiagnose} />} />
            <Route path="/monitoring" element={<MonitoringPage />} />
            <Route path="/monitoring/servers/:serverId" element={<ServerMonitoringDetailPage isAdmin={canDiagnose} />} />
            <Route path="/alerts" element={<AlertsPage />} />
            <Route path="/registries" element={<RegistriesPage />} />
            <Route path="/users" element={<UsersPage />} />
            <Route path="/audit" element={<AuditLogsPage user={user} />} />
            <Route path="/settings" element={<SettingsPage user={user} onUserUpdate={refreshUser} />} />
            <Route path="*" element={<Navigate to="/" replace />} />
          </Route>
        </Routes>
      )}
    </BrowserRouter>
  )
}

export function App() {
  return (
    <I18nProvider>
      <AppRoutes />
    </I18nProvider>
  )
}

export default App
