import React from 'react'
import { FileKey2 } from 'lucide-react'
import { type User } from '@/lib/api'
import { useI18n } from '@/lib/i18n'
import { ConfigMapsPanel } from '@/components/ConfigMapsPanel'

interface ConfigMapsPageProps {
  user: User
}

export function ConfigMapsPage({ user }: ConfigMapsPageProps) {
  const { lang } = useI18n()
  const isAdmin = user.global_role === 'owner' || user.global_role === 'admin'

  return (
    <div className="space-y-5">
      <div className="space-y-1">
        <div className="flex items-center gap-2">
          <FileKey2 className="h-5 w-5 text-sky-400" />
          <h1 className="text-xl font-semibold tracking-tight">
            {lang === 'zh' ? '配置中心 (ConfigMap & Secret)' : 'Configuration Center (ConfigMap & Secret)'}
          </h1>
        </div>
        <p className="text-xs text-muted-foreground">
          {lang === 'zh'
            ? '集中管理全局、项目级与环境级配置文件及加密凭证，通过 Docker Swarm 原生 Config/Secret 安全分发，支持版本 Diff、回滚与批量滚动更新。'
            : 'Centralized versioned ConfigMaps & Secrets distributed via native Docker Swarm Configs/Secrets with Diff, rollback, and batch rollouts.'}
        </p>
      </div>

      <ConfigMapsPanel canManageGlobal={isAdmin} />
    </div>
  )
}
