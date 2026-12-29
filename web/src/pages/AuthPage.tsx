import React, { useState } from 'react'
import { toast } from 'sonner'
import { Activity, Languages, Lock, Server, ShieldCheck, Zap } from 'lucide-react'
import { api, type User } from '@/lib/api'
import { useI18n } from '@/lib/i18n'
import { Badge, Button, Card, CardContent, CardDescription, CardHeader, CardTitle, Input, Label } from '@/components/ui/primitives'

interface AuthPageProps {
  needsSetup: boolean
  dbDialect: string
  version: string
  onAuthenticated: (user: User) => void
}

export function AuthPage({ needsSetup, dbDialect, version, onAuthenticated }: AuthPageProps) {
  const { lang, toggleLang, t } = useI18n()
  const [email, setEmail] = useState('')
  const [name, setName] = useState('')
  const [password, setPassword] = useState('')
  const [totpCode, setTotpCode] = useState('')
  const [need2FA, setNeed2FA] = useState(false)
  const [loading, setLoading] = useState(false)

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault()
    setLoading(true)
    try {
      if (needsSetup) {
        const res = await api.setup({ email, name, password })
        toast.success(t('auth.toastSetupOk'))
        onAuthenticated(res.user)
        return
      }
      const res = await api.login({ email, password, totp_code: need2FA ? totpCode : undefined })
      if (res.requires_2fa) {
        setNeed2FA(true)
        toast.info(lang === 'zh' ? '请输入 6 位 2FA 动态验证码' : 'Enter your 6-digit 2FA code')
        return
      }
      if (res.user) {
        toast.success(t('auth.toastLoginOk'))
        onAuthenticated(res.user)
      }
    } catch (err: any) {
      toast.error(err?.message || t('auth.toastFailed'))
    } finally {
      setLoading(false)
    }
  }

  return (
    <div className="relative flex min-h-[100dvh] items-center justify-center overflow-hidden bg-background bg-grid-pattern px-4 pb-[max(2.5rem,env(safe-area-inset-bottom))] pt-[max(2.5rem,env(safe-area-inset-top))]">
      {/* Top-right language switcher */}
      <div className="absolute right-4 top-[max(1rem,env(safe-area-inset-top))] z-20 sm:right-5 sm:top-5">
        <Button variant="outline" size="sm" onClick={toggleLang} className="gap-1.5 font-mono text-xs">
          <Languages className="h-3.5 w-3.5" />
          {lang === 'zh' ? 'EN' : '中文'}
        </Button>
      </div>

      {/* Subtle radial top vignette */}
      <div className="pointer-events-none absolute -top-40 left-1/2 h-[320px] w-[440px] -translate-x-1/2 rounded-full bg-sky-500/8 blur-3xl sm:h-[420px] sm:w-[720px]" />

      <div className="relative z-10 w-full max-w-md space-y-6">
        {/* Brand header */}
        <div className="flex flex-col items-center text-center space-y-2.5">
          <div className="flex h-11 w-11 items-center justify-center rounded-xl bg-foreground text-background shadow-lg">
            <Zap className="h-5 w-5 fill-current" />
          </div>
          <div className="space-y-1">
            <div className="flex items-center justify-center gap-2">
              <h1 className="text-xl font-semibold tracking-tight">tinyPass</h1>
              <Badge variant="outline" className="font-mono text-[10px]">
                v{version} · {dbDialect}
              </Badge>
            </div>
            <p className="text-xs text-muted-foreground max-w-xs">{t('auth.tagline')}</p>
          </div>
        </div>

        <Card className="border-border/80 bg-card/90 backdrop-blur-md shadow-2xl">
          <CardHeader>
            <CardTitle>{needsSetup ? t('auth.initTitle') : t('auth.loginTitle')}</CardTitle>
            <CardDescription>{needsSetup ? t('auth.initDesc') : t('auth.loginDesc')}</CardDescription>
          </CardHeader>
          <CardContent>
            <form onSubmit={handleSubmit} className="space-y-4">
              {needsSetup && (
                <div className="space-y-1.5">
                  <Label htmlFor="name">{t('auth.displayName')}</Label>
                  <Input
                    id="name"
                    placeholder={t('auth.displayNamePlaceholder')}
                    value={name}
                    onChange={(e) => setName(e.target.value)}
                    required
                  />
                </div>
              )}
              <div className="space-y-1.5">
                <Label htmlFor="email">{t('auth.email')}</Label>
                <Input
                  id="email"
                  type="email"
                  placeholder="admin@example.com"
                  value={email}
                  onChange={(e) => setEmail(e.target.value)}
                  required
                />
              </div>
              <div className="space-y-1.5">
                <Label htmlFor="password">{t('auth.password')}</Label>
                <Input
                  id="password"
                  type="password"
                  placeholder={needsSetup ? t('auth.passwordSetupPlaceholder') : '••••••••'}
                  minLength={needsSetup ? 8 : 1}
                  value={password}
                  onChange={(e) => setPassword(e.target.value)}
                  required
                />
              </div>
              {need2FA && (
                <div className="space-y-1.5">
                  <Label htmlFor="totp">{lang === 'zh' ? '2FA 动态验证码 (6位)' : '2FA Authenticator Code'}</Label>
                  <Input
                    id="totp"
                    className="font-mono tracking-widest text-center text-base"
                    maxLength={6}
                    placeholder="000000"
                    value={totpCode}
                    onChange={(e) => setTotpCode(e.target.value)}
                    autoFocus
                    required
                  />
                </div>
              )}
              <Button type="submit" className="w-full" disabled={loading}>
                {loading ? t('common.pleaseWait') : needsSetup ? t('auth.createOwner') : t('auth.signIn')}
              </Button>
            </form>
          </CardContent>
        </Card>

        {/* Architecture highlights */}
        <div className="grid grid-cols-3 gap-1.5 text-center sm:gap-2">
          <div className="rounded-lg border border-border/60 bg-card/40 px-1.5 py-2 sm:px-2.5">
            <Server className="mx-auto mb-1 h-3.5 w-3.5 text-sky-400" />
            <div className="text-[10px] font-medium leading-tight sm:text-[11px]">{t('auth.featMultiServer')}</div>
          </div>
          <div className="rounded-lg border border-border/60 bg-card/40 px-1.5 py-2 sm:px-2.5">
            <Lock className="mx-auto mb-1 h-3.5 w-3.5 text-emerald-400" />
            <div className="text-[10px] font-medium leading-tight sm:text-[11px]">{t('auth.featAutoHttps')}</div>
          </div>
          <div className="rounded-lg border border-border/60 bg-card/40 px-1.5 py-2 sm:px-2.5">
            <Activity className="mx-auto mb-1 h-3.5 w-3.5 text-violet-400" />
            <div className="text-[10px] font-medium leading-tight sm:text-[11px]">{t('auth.featMonitor')}</div>
          </div>
        </div>

        <div className="flex items-center justify-center gap-1.5 text-[11px] text-muted-foreground">
          <ShieldCheck className="h-3.5 w-3.5" />
          {t('auth.footer')}
        </div>
      </div>
    </div>
  )
}
