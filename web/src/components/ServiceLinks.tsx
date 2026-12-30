import type { ReactNode } from 'react'
import { ExternalLink } from 'lucide-react'
import type { Domain, PortMapping } from '@/lib/api'
import { useI18n } from '@/lib/i18n'

interface DomainLinkProps {
  domain: Domain
  publicIP: string
  ports: PortMapping[]
  className?: string
  children?: ReactNode
}

function domainPath({ path_prefix }: Domain) {
  if (!path_prefix || path_prefix === '/') return ''
  return path_prefix.startsWith('/') ? path_prefix : `/${path_prefix}`
}

export function domainAddress(domain: Domain) {
  return domain.host + domainPath(domain)
}

function canOpen({ host_port, protocol }: PortMapping) {
  return Number.isInteger(host_port) && host_port > 0 && host_port <= 65535 && (protocol || 'tcp').toLowerCase() === 'tcp'
}

export function portAddress(host: string, port: PortMapping) {
  const hostname = host.includes(':') && !host.startsWith('[') ? `[${host}]` : host
  return `${hostname}:${port.host_port}`
}

export function DomainLink({ domain, publicIP, ports, className, children }: DomainLinkProps) {
  const { lang } = useI18n()
  const address = domainAddress(domain)
  const href = `${domain.https_enabled ? 'https' : 'http'}://${address}`
  const directPorts = publicIP ? (ports ?? []).filter((p) => p.container_port === domain.target_port && canOpen(p)) : []

  return (
    <>
      <a href={href} target="_blank" rel="noopener noreferrer" title={href} className={className}>
        {children ?? (
          <>
            {address}
            <ExternalLink className="h-3 w-3" />
          </>
        )}
      </a>
      {directPorts.map((port) => (
        <PublishedPortLink key={port.host_port} host={publicIP} port={port} path={domainPath(domain)}>
          <span className="font-mono text-[11px] text-emerald-600 dark:text-emerald-400 md:whitespace-nowrap">
            {lang === 'zh' ? '公网直连' : 'Direct IP'} · <span className="break-all md:break-normal">{portAddress(publicIP, port)}</span>
          </span>
        </PublishedPortLink>
      ))}
    </>
  )
}

interface PublishedPortLinkProps {
  host: string
  port: PortMapping
  path?: string
  children: ReactNode
}

export function PublishedPortLink({ host, port, path = '', children }: PublishedPortLinkProps) {
  if (!host || !canOpen(port)) return <>{children}</>
  const { host_port, container_port } = port
  const https = [host_port, container_port].some((p) => p === 443 || p === 8443)
  const href = `${https ? 'https' : 'http'}://${portAddress(host, port)}${path}`

  return (
    <a
      href={href}
      target="_blank"
      rel="noopener noreferrer"
      title={href}
      className="inline-flex max-w-full items-center gap-1 underline-offset-4 hover:underline"
    >
      {children}
      <ExternalLink className="h-3 w-3 shrink-0" />
    </a>
  )
}
