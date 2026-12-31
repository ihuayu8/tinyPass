import React, { useEffect, useState } from 'react'
import { BrowserRouter, Navigate, Route, Routes } from 'react-router-dom'
import { Toaster } from 'sonner'
import { api, type User } from '@/lib/api'
import { I18nProvider, useI18n } from '@/lib/i18n'
import { Layout } from '@/components/Layout'
const AuthPage = React.lazy(() => import('@/pages/AuthPage').then(m => ({ default: m.AuthPage })))
const OverviewPage = React.lazy(() => import('@/pages/OverviewPage').then(m => ({ default: m.OverviewPage })))
const NodesPage = React.lazy(() => import('@/pages/NodesPage').then(m => ({ default: m.NodesPage })))
const ProjectsPage = React.lazy(() => import('@/pages/ProjectsPage').then(m => ({ default: m.ProjectsPage })))
const ProjectDetailPage = React.lazy(() => import('@/pages/ProjectDetailPage').then(m => ({ default: m.ProjectDetailPage })))
const ServiceDetailPage = React.lazy(() => import('@/pages/ServiceDetailPage').then(m => ({ default: m.ServiceDetailPage })))
const MonitoringPage = React.lazy(() => import('@/pages/MonitoringPage').then(m => ({ default: m.MonitoringPage })))
const ServerMonitoringDetailPage = React.lazy(() => import('@/pages/ServerMonitoringDetailPage').then(m => ({ default: m.ServerMonitoringDetailPage })))
const AlertsPage = React.lazy(() => import('@/pages/AlertsPage').then(m => ({ default: m.AlertsPage })))
const UsersPage = React.lazy(() => import('@/pages/UsersPage').then(m => ({ default: m.UsersPage })))
const AuditLogsPage = React.lazy(() => import('@/pages/AuditLogsPage').then(m => ({ default: m.AuditLogsPage })))
const RegistriesPage = React.lazy(() => import('@/pages/RegistriesPage').then(m => ({ default: m.RegistriesPage })))
const TemplatesPage = React.lazy(() => import('@/pages/TemplatesPage').then(m => ({ default: m.TemplatesPage })))
const ConfigMapsPage = React.lazy(() => import('@/pages/ConfigMapsPage').then(m => ({ default: m.ConfigMapsPage })))
const MigratePage = React.lazy(() => import('@/pages/MigratePage').then(m => ({ default: m.MigratePage })))
const SettingsPage = React.lazy(() => import('@/pages/SettingsPage').then(m => ({ default: m.SettingsPage })))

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

  const canDiagnose = user?.global_role === 'owner' || user?.global_role === 'admin'
  return (
    <BrowserRouter>
      <Toaster theme="dark" position="bottom-right" richColors />
      <React.Suspense fallback={<div className="p-6 text-xs text-muted-foreground">{t('common.initControlPlane')}</div>}>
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
      </React.Suspense>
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
