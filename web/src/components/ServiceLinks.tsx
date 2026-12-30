import type { ReactNode } from 'react'
import { ExternalLink } from 'lucide-react'
import type { Domain, PortMapping } from '@/lib/api'

interface DomainLinkProps {
  domain: Domain
  className?: string
  children?: ReactNode
}

export function domainAddress({ host, path_prefix }: Domain) {
  if (!path_prefix || path_prefix === '/') return host
  return path_prefix.startsWith('/') ? host + path_prefix : `${host}/${path_prefix}`
}

export function DomainLink({ domain, className, children }: DomainLinkProps) {
  const address = domainAddress(domain)
  const href = `${domain.https_enabled ? 'https' : 'http'}://${address}`

  return (
    <a href={href} target="_blank" rel="noopener noreferrer" title={href} className={className}>
      {children ?? (
        <>
          {address}
          <ExternalLink className="h-3 w-3" />
        </>
      )}
    </a>
  )
}

interface PublishedPortLinkProps {
  host: string
  port: PortMapping
  children: ReactNode
}

export function PublishedPortLink({ host, port, children }: PublishedPortLinkProps) {
  const { host_port, container_port, protocol } = port
  const validPort = Number.isInteger(host_port) && host_port > 0 && host_port <= 65535
  if (!host || !validPort || (protocol || 'tcp').toLowerCase() !== 'tcp') {
    return <>{children}</>
  }

  const hostname = host.includes(':') && !host.startsWith('[') ? `[${host}]` : host
  const https = [host_port, container_port].some((p) => p === 443 || p === 8443)
  const href = `${https ? 'https' : 'http'}://${hostname}:${host_port}`

  return (
    <a
      href={href}
      target="_blank"
      rel="noopener noreferrer"
      title={href}
      className="inline-flex items-center gap-1 underline-offset-4 hover:underline"
    >
      {children}
      <ExternalLink className="h-3 w-3" />
    </a>
  )
}
