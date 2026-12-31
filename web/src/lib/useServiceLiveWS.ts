import { useCallback, useEffect, useRef, useState } from 'react'
import type { AppMetric, ContainerMetric, Deployment, Service, SwarmTask } from '@/lib/api'

export interface ServiceTasksPayload {
  swarm_service_name: string
  internal_dns_aliases: string[]
  replicas: number
  tasks: SwarmTask[]
  task_logs_supported: boolean
}

export interface ServiceWSSnapshot {
  service?: Service
  deployments?: Deployment[]
  tasks_data?: ServiceTasksPayload
  container_metric?: ContainerMetric
  app_metric?: AppMetric
}

export type ServiceWSStatus = 'connecting' | 'connected' | 'reconnecting'

interface UseServiceLiveWSOptions {
  onSnapshot?: (data: ServiceWSSnapshot) => void
  onService?: (svc: Service) => void
  onDeployments?: (deps: Deployment[]) => void
  onTasks?: (tasksData: ServiceTasksPayload) => void
  onMetrics?: (container?: ContainerMetric, app?: AppMetric) => void
}

export function useServiceLiveWS(serviceId: string, opts: UseServiceLiveWSOptions) {
  const [status, setStatus] = useState<ServiceWSStatus>('connecting')
  const wsRef = useRef<WebSocket | null>(null)
  const optsRef = useRef(opts)
  optsRef.current = opts

  const requestRefresh = useCallback(() => {
    const ws = wsRef.current
    if (ws && ws.readyState === WebSocket.OPEN) {
      try {
        ws.send(JSON.stringify({ type: 'refresh' }))
        return true
      } catch {
        return false
      }
    }
    return false
  }, [])

  useEffect(() => {
    if (!serviceId) return
    let disposed = false
    let retryMs = 1000
    let reconnectTimer: number | null = null

    const clearTimer = () => {
      if (reconnectTimer !== null) {
        window.clearTimeout(reconnectTimer)
        reconnectTimer = null
      }
    }

    const connect = () => {
      if (disposed) return
      clearTimer()
      const proto = window.location.protocol === 'https:' ? 'wss:' : 'ws:'
      const url = `${proto}//${window.location.host}/api/v1/services/${encodeURIComponent(serviceId)}/ws`

      const ws = new WebSocket(url)
      wsRef.current = ws

      ws.onopen = () => {
        if (disposed) {
          ws.close()
          return
        }
        retryMs = 1000
        setStatus('connected')
      }

      ws.onmessage = (evt) => {
        if (disposed || typeof evt.data !== 'string') return
        try {
          const msg = JSON.parse(evt.data)
          switch (msg.type) {
            case 'snapshot':
              optsRef.current.onSnapshot?.(msg)
              break
            case 'service':
              if (msg.service) optsRef.current.onService?.(msg.service)
              break
            case 'deployments':
              if (Array.isArray(msg.deployments)) optsRef.current.onDeployments?.(msg.deployments)
              break
            case 'tasks':
              if (msg.tasks_data) optsRef.current.onTasks?.(msg.tasks_data)
              break
            case 'metrics':
              optsRef.current.onMetrics?.(msg.container_metric, msg.app_metric)
              break
          }
        } catch {
          // ignore malformed frame
        }
      }

      ws.onclose = () => {
        if (wsRef.current === ws) wsRef.current = null
        if (disposed) return
        setStatus('reconnecting')
        const delay = retryMs
        retryMs = Math.min(retryMs * 2, 8000)
        reconnectTimer = window.setTimeout(connect, delay)
      }

      ws.onerror = () => {
        try {
          ws.close()
        } catch {
          // ignore
        }
      }
    }

    setStatus('connecting')
    connect()

    const handleVisible = () => {
      if (document.visibilityState === 'visible' && !disposed) {
        if (!wsRef.current || wsRef.current.readyState === WebSocket.CLOSED) {
          retryMs = 1000
          connect()
        } else if (wsRef.current.readyState === WebSocket.OPEN) {
          try {
            wsRef.current.send(JSON.stringify({ type: 'refresh' }))
          } catch {}
        }
      }
    }

    const handleOnline = () => {
      if (!disposed && (!wsRef.current || wsRef.current.readyState === WebSocket.CLOSED)) {
        retryMs = 1000
        connect()
      }
    }

    document.addEventListener('visibilitychange', handleVisible)
    window.addEventListener('online', handleOnline)

    return () => {
      disposed = true
      clearTimer()
      document.removeEventListener('visibilitychange', handleVisible)
      window.removeEventListener('online', handleOnline)
      if (wsRef.current) {
        try {
          wsRef.current.close()
        } catch {}
        wsRef.current = null
      }
    }
  }, [serviceId])

  return { status, requestRefresh }
}
