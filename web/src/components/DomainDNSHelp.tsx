import { AlertTriangle, RefreshCw } from 'lucide-react'
import type { DomainDNSCheck } from '@/lib/api'
import { useI18n } from '@/lib/i18n'
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/overlays'
import { Button } from '@/components/ui/primitives'

interface DomainDNSHelpProps {
  check: DomainDNSCheck | null
  busy: boolean
  deploy?: boolean
  onClose: () => void
  onRetry: () => void
  onSkip?: () => void
}

export function DomainDNSHelp({ check, busy, deploy, onClose, onRetry, onSkip }: DomainDNSHelpProps) {
  const { lang, t } = useI18n()
  if (!check) return null
  const zh = lang === 'zh'
  const record = check.expected_ip.includes(':') ? 'AAAA' : 'A'
  const retryLabel = !onSkip ? (zh ? '重新检测' : 'Retry')
    : deploy ? (zh ? '重新检测并部署' : 'Retry and deploy') : (zh ? '重新检测并绑定' : 'Retry and bind')
  const message = {
    unresolved: zh ? '暂未查到该域名的 A 或 AAAA 记录。' : 'No A or AAAA records were found for this domain.',
    mismatch: zh ? '当前解析结果中没有节点公网 IP。' : 'The domain does not resolve to the node’s public IP.',
    lookup_failed: zh ? '控制端查询 DNS 失败，请稍后重试。' : 'The control plane could not query DNS. Please try again later.',
    no_public_ip: zh ? '未获取到节点公网 IP，暂时无法核对解析结果。' : 'The node’s public IP is unavailable, so the records could not be verified.',
  }
  return (
    <Dialog open onOpenChange={(open) => { if (!open && !busy) onClose() }}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle className="flex items-center gap-2">
            <AlertTriangle className="h-4 w-4 text-amber-400" />
            {zh ? '域名解析未通过检测' : 'Domain DNS check failed'}
          </DialogTitle>
          <DialogDescription>{message[check.status]}</DialogDescription>
        </DialogHeader>
        <dl className="grid grid-cols-[auto_minmax(0,1fr)] gap-x-4 gap-y-2 rounded-lg border border-border bg-secondary/40 p-3 text-xs">
          <dt className="text-muted-foreground">{zh ? '域名' : 'Domain'}</dt>
          <dd className="break-all font-mono">{check.host}</dd>
          <dt className="text-muted-foreground">{zh ? '当前解析' : 'Current DNS'}</dt>
          <dd className="break-all font-mono">
            {check.addresses.join(', ') || (check.status === 'lookup_failed' ? (zh ? '查询失败' : 'Lookup failed') : (zh ? '无记录' : 'No records'))}
          </dd>
          <dt className="text-muted-foreground">{zh ? '目标记录' : 'Expected record'}</dt>
          <dd className="break-all font-mono text-emerald-500">
            {check.expected_ip ? `${record}  ${check.expected_ip}` : t('nodes.noPublicIP')}
          </dd>
        </dl>
        <div className="space-y-2 text-xs leading-relaxed">
          <p>{check.expected_ip
            ? (zh ? `请在 DNS 服务商处为该域名添加或修改 ${record} 记录，填入节点公网 IP。保存后等待解析生效，再重新检测。`
              : `Set the domain’s ${record} record to the node’s public IP at your DNS provider. Wait for the change to propagate, then retry.`)
            : (zh ? '请确认节点在线。在「服务器集群」中编辑节点，填写公网 IP 后重试。也可在节点上设置 TINYPASS_PUBLIC_IP 并重启对应服务。'
              : 'Check that the node is online. Edit its public IP in Servers and retry, or set TINYPASS_PUBLIC_IP on the node and restart its service.')}</p>
          <p className="text-muted-foreground">{zh
            ? '使用 CDN 或代理时，解析结果可能是代理 IP，请核对回源地址。解析配置有误可能导致访问或证书签发失败。'
            : 'A CDN may return proxy IPs. Verify the origin address. Incorrect DNS can prevent access or certificate issuance.'}</p>
        </div>
        <DialogFooter className="gap-y-2 sm:flex-wrap">
          <Button size="sm" variant="ghost" disabled={busy} onClick={onClose}>
            {onSkip ? (zh ? '返回修改' : 'Edit') : (zh ? '关闭' : 'Close')}
          </Button>
          {onSkip && (
            <Button size="sm" variant="outline" disabled={busy} onClick={onSkip}>
              {deploy ? (zh ? '跳过检测并部署' : 'Skip and deploy') : (zh ? '跳过检测并绑定' : 'Skip and bind')}
            </Button>
          )}
          <Button size="sm" disabled={busy} onClick={onRetry}>
            <RefreshCw className={busy ? 'animate-spin' : ''} />
            {retryLabel}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
