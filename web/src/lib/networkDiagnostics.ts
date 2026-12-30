import type { NetworkCheck, NetworkReport } from './api'

export function skipped(status: string) {
  return ['offline', 'upgrade', 'unavailable', 'no_network', 'invalid', 'cancelled'].includes(status)
}

export function diagnosticAdvice(report: NetworkReport, zh: boolean) {
  const { nodes, checks, service } = report
  const hints: string[] = []
  const failed = (c: NetworkCheck) => c.status !== 'ok' && !skipped(c.status)
  const naming = (id: string) => nodes.find((n) => n.id === id)?.name || id
  if (report.cached) hints.push(zh ? '管理节点暂时无法响应，本次使用两分钟内的集群信息。' : 'Manager unavailable. Using a cluster snapshot less than two minutes old.')
  if (nodes.some((n) => n.agent === 'upgrade')) hints.push(zh ? '旧版 Agent 无法发起检测。请在服务器集群页更新对应 Agent。' : 'Update the older Agents on the Servers page to enable checks from those nodes.')
  if (nodes.some((n) => n.agent === 'offline' || n.agent === 'unavailable')) hints.push(zh ? '部分 Agent 未响应。检查节点在线状态及 Agent 到控制面的连接。' : 'Some Agents did not respond. Check their connections to the control plane.')
  if (nodes.some((n) => n.state !== 'ready')) hints.push(zh ? '部分节点尚未就绪。请检查 Docker 运行状态和 Swarm 成员状态。' : 'Some nodes are not ready. Check Docker and Swarm membership.')
  const invalidTargets = Array.from(new Set(checks.filter((c) => c.status === 'invalid').map((c) => naming(c.target))))
  if (invalidTargets.length) {
    hints.push(
      zh
        ? `节点 ${invalidTargets.join('、')} 的 Swarm 通告地址无效（通常为初始化时使用了 127.0.0.1 或 0.0.0.0），会导致跨节点 Overlay 网络与 Ingress 端口网格全部失效；请使用节点间可互通的 IP（公网 IP 或互通内网 IP）重新初始化或加入 Swarm。`
        : `Swarm advertised address is invalid for ${invalidTargets.join(', ')} (often initialized with 127.0.0.1/0.0.0.0), breaking cross-node overlay and ingress mesh. Re-initialize/rejoin Swarm with a mutually reachable IP.`,
    )
  }
  if (nodes.length < 2 && !service) hints.push(zh ? '当前只有一个节点，无法双向互测。' : 'At least two members are required for a two-way check.')
  if (checks.some((c) => c.kind === 'manager' && failed(c))) hints.push(zh ? '管理端口连接失败。核对管理节点的通告地址和节点间的 TCP 入站规则。' : 'Check the manager address and inbound rules for the Swarm management port.')
  const gossip = checks.filter((c) => c.kind === 'gossip')
  const asymmetric = gossip.find((c) => failed(c) && gossip.some((r) => r.source === c.target && r.target === c.source && r.status === 'ok'))
  if (asymmetric) {
    const pair = naming(asymmetric.source) + ' → ' + naming(asymmetric.target)
    hints.push(zh ? pair + ' 单向失败。检查源节点出站、目标节点入站和回程路由。' : pair + ' failed in one direction. Check egress, ingress and return routing.')
  } else if (gossip.some(failed)) hints.push(zh ? '节点发现失败。检查节点之间的路由及 TCP 7946 双向规则。' : 'Check peer routing and TCP 7946 in both directions.')

  if (!service) return hints
  if (service.status === 'missing') hints.push(zh ? 'Docker 未发布这个 TCP 端口。核对最近部署记录和已保存的端口映射。' : 'Docker has not published this TCP port. Check the latest deployment and saved ports.')
  if (service.status === 'changed') hints.push(zh ? '实际映射与保存值不同。发布端口按 Docker 实际配置检测，请核对最近一次部署。' : 'The saved mapping differs from Docker. Published-port tests follow Docker’s live configuration.')
  if (service.status === 'unknown') hints.push(zh ? '无法读取 Docker 的实际端口，已跳过发布端口和公网检测。检查管理节点的 Agent 版本及服务状态。' : 'Live ports unavailable. Published and public tests skipped. Verify the manager Agent and service.')
  if (service.running < 0) hints.push(zh ? '无法获取运行副本，请检查任务列表。' : 'Unable to retrieve active tasks. Check the task list.')
  if (service.running === 0) hints.push(zh ? '当前没有运行中的副本。先在概览和实时日志中检查启动错误。' : 'No running replicas. Check tasks and logs for startup failures.')
  if (nodes.some((n) => n.unhealthy)) hints.push(zh ? '监控检测到容器健康检查失败，优先排查应用日志。' : 'A container health check failed. Inspect application logs.')
  const eligible = nodes.filter((n) => service.actual?.publish_mode !== 'host' || n.running > 0)
  if (service.actual?.publish_mode === 'host') hints.push(zh ? 'Host 模式仅在运行副本的节点发布端口，请使用对应节点的公网 IP。' : 'Host mode publishes only on nodes with running replicas. Use a replica node’s public IP.')
  if (service.actual && eligible.some((n) => !n.public_ip)) hints.push(zh ? '部分节点缺少公网 IP，无法检查对应公网入口。' : 'Nodes without public IPs cannot be checked externally.')
  const local = checks.filter((c) => c.kind === 'published' && c.source === c.target)
  const external = checks.filter((c) => c.kind === 'public' && failed(c))
  const outsideOnly = external.find((c) => local.some((l) => l.target === c.target && l.status === 'ok'))
  if (outsideOnly) hints.push(naming(outsideOnly.target) + (zh ? ' 节点地址可达，公网入口失败。检查公网 IP、NAT、来源限制和云安全组。' : ' works internally but fails from the control plane. Check the public IP, NAT, allowed sources and cloud firewall.'))
  if (local.some(failed)) hints.push(zh ? '节点自身的发布端口不可达。检查容器是否监听目标端口及非回环地址，再检查 Docker 转发规则。' : 'A node cannot reach its published port. Check the application bind address, target port and Docker forwarding.')
  if (checks.some((c) => c.kind === 'published' && c.source !== c.target && failed(c))) hints.push(zh ? '跨节点访问发布端口失败。对比目标节点自测结果，检查节点间规则和 Swarm 路由网格。' : 'Compare cross-node failures with local checks and review peer rules and Swarm routing mesh.')
  if (checks.some((c) => c.kind === 'task' && failed(c)) && !report.nat_vxlan?.detected) {
    hints.push(
      zh
        ? '副本直连超时/失败。请检查各节点防火墙/安全组是否双向放行 UDP 4789（VXLAN Overlay）与 TCP/UDP 7946，且所有节点的 Swarm --advertise-addr 均为彼此可达的公网或内网 IP（不能为 127.0.0.1）。'
        : 'Direct task connection failed. Verify UDP 4789 (VXLAN overlay) and TCP/UDP 7946 are open in both directions and every node uses a reachable Swarm --advertise-addr (never 127.0.0.1).',
    )
  }
  if (service.running > 0 && !checks.some((c) => c.kind === 'task' && !skipped(c.status))) hints.push(zh ? '缺少可访问副本网络的 Agent 或副本地址，未完成容器直连测试。' : 'No accessible task network or task address. Direct task test unavailable.')
  if (external.length && !outsideOnly && !local.some(failed)) hints.push(zh ? '控制面访问公网入口失败。检查公网 IP 和允许的来源，并结合节点自测定位。' : 'Public access failed from the control plane. Verify the IP, allowed sources and node-local checks.')
  return hints
}
