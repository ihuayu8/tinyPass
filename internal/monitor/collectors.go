package monitor

import (
	"context"
	"os"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/shirou/gopsutil/v4/cpu"
	"github.com/shirou/gopsutil/v4/disk"
	"github.com/shirou/gopsutil/v4/host"
	"github.com/shirou/gopsutil/v4/load"
	"github.com/shirou/gopsutil/v4/mem"
	gnet "github.com/shirou/gopsutil/v4/net"

	"github.com/tinypass/tinypass/internal/docker"
	"github.com/tinypass/tinypass/internal/netutil"
	"github.com/tinypass/tinypass/internal/store"
)

// NodeCollector gathers Host (/proc) and Container (Docker API) metrics on a single machine.
type NodeCollector struct {
	docker        *docker.Client
	publicIP      publicIPCache
	latency       *latencyProber
	hostPrivateMu sync.Mutex
	hostPrivateIP string
	hostPrivTried bool

	mu           sync.Mutex
	prevNetTime  time.Time
	prevNetRx    uint64
	prevNetTx    uint64
	prevNetRxPkt uint64
	prevNetTxPkt uint64
	prevNICs     map[string]nicIOCounters
	prevDiskTime time.Time
	prevDiskRead uint64
	prevDiskWr   uint64

	prevContainer map[string]containerIOCounters
}

type nicIOCounters struct {
	ts      time.Time
	rxBytes uint64
	txBytes uint64
}

type containerIOCounters struct {
	ts         time.Time
	cpuTotal   uint64
	sysCPU     uint64
	netRx      uint64
	netTx      uint64
	blockRead  uint64
	blockWrite uint64
}

func NewNodeCollector(dockerClient *docker.Client) *NodeCollector {
	return &NodeCollector{
		docker:        dockerClient,
		latency:       newLatencyProber(),
		prevNICs:      make(map[string]nicIOCounters),
		prevContainer: make(map[string]containerIOCounters),
	}
}

// CollectSystemInfo inspects static/slow-changing host & Docker daemon metadata.
func (nc *NodeCollector) CollectSystemInfo(ctx context.Context) (store.NodeSystemInfo, string, bool) {
	hn, _ := os.Hostname()
	info := store.NodeSystemInfo{
		Hostname:  strings.TrimSpace(hn),
		PrivateIP: netutil.PrivateIP(netutil.DetectLocalIP()),
		OS:        runtime.GOOS,
		Arch:      runtime.GOARCH,
		CPUCores:  runtime.NumCPU(),
	}
	if hi, err := host.InfoWithContext(ctx); err == nil {
		info.OS = hi.OS
		info.Platform = strings.TrimSpace(hi.Platform + " " + hi.PlatformVersion)
		info.Kernel = hi.KernelVersion
		info.UptimeSec = hi.Uptime
		if strings.TrimSpace(hi.Hostname) != "" && info.Hostname == "" {
			info.Hostname = strings.TrimSpace(hi.Hostname)
		}
	}
	if vm, err := mem.VirtualMemoryWithContext(ctx); err == nil {
		info.MemTotalBytes = vm.Total
	}
	dockerAvail := false
	if nc.docker != nil {
		if dinfo, err := nc.docker.Info(ctx); err == nil {
			dockerAvail = true
			info.DockerVersion = dinfo.ServerVersion
			if strings.TrimSpace(dinfo.Name) != "" {
				// Docker /info Name is the actual host machine hostname even inside containers.
				info.Hostname = strings.TrimSpace(dinfo.Name)
			}
			if strings.EqualFold(strings.TrimSpace(dinfo.Swarm.LocalNodeState), "active") {
				info.SwarmNodeID = strings.TrimSpace(dinfo.Swarm.NodeID)
				if dinfo.Swarm.Cluster != nil {
					info.SwarmClusterID = strings.TrimSpace(dinfo.Swarm.Cluster.ID)
				}
				if dinfo.Swarm.ControlAvailable {
					info.SwarmRole = "manager"
				} else {
					info.SwarmRole = "worker"
				}
			}
		}
	}
	if dockerAvail {
		info.PublicIP = nc.publicIP.get(ctx, detectPublicIP)
		if hostPriv := nc.detectHostPrivateIP(ctx); hostPriv != "" {
			info.PrivateIP = hostPriv
		}
	}
	return info, info.PublicIP, dockerAvail
}

func (nc *NodeCollector) detectHostPrivateIP(ctx context.Context) string {
	nc.hostPrivateMu.Lock()
	if nc.hostPrivTried {
		ip := nc.hostPrivateIP
		nc.hostPrivateMu.Unlock()
		return ip
	}
	nc.hostPrivTried = true
	nc.hostPrivateMu.Unlock()

	if nc.docker == nil {
		return ""
	}
	ip := nc.docker.DetectHostPrivateIP(ctx, "")
	if ip != "" {
		nc.hostPrivateMu.Lock()
		nc.hostPrivateIP = ip
		nc.hostPrivateMu.Unlock()
	}
	return ip
}

// CollectHost reads live CPU, Load, Memory, Swap, Disk, Disk I/O, and Network I/O from the host.
func (nc *NodeCollector) CollectHost(ctx context.Context, nodeID string) store.HostMetric {
	now := time.Now()
	m := store.HostMetric{
		NodeID:      nodeID,
		Timestamp:   now.Unix(),
		Granularity: "5s",
	}

	if pcts, err := cpu.PercentWithContext(ctx, 0, false); err == nil && len(pcts) > 0 {
		m.CPUPct = round2(pcts[0])
	}
	if times, err := cpu.TimesWithContext(ctx, false); err == nil && len(times) > 0 {
		t := times[0]
		total := t.User + t.System + t.Idle + t.Nice + t.Iowait + t.Irq + t.Softirq + t.Steal
		if total > 0 {
			m.CPUUser = round2((t.User + t.Nice) / total * 100)
			m.CPUSys = round2(t.System / total * 100)
			m.CPUIOWait = round2(t.Iowait / total * 100)
		}
	}

	if avg, err := load.AvgWithContext(ctx); err == nil {
		m.Load1 = round2(avg.Load1)
		m.Load5 = round2(avg.Load5)
		m.Load15 = round2(avg.Load15)
	}

	if vm, err := mem.VirtualMemoryWithContext(ctx); err == nil {
		m.MemUsedBytes = vm.Used
		m.MemTotalBytes = vm.Total
		m.MemPct = round2(vm.UsedPercent)
	}
	if sw, err := mem.SwapMemoryWithContext(ctx); err == nil {
		m.SwapPct = round2(sw.UsedPercent)
	}

	if du, err := disk.UsageWithContext(ctx, "/"); err == nil {
		m.DiskUsedBytes = du.Used
		m.DiskTotalBytes = du.Total
		m.DiskPct = round2(du.UsedPercent)
	}

	nc.mu.Lock()
	defer nc.mu.Unlock()

	if nicCounters, err := gnet.IOCountersWithContext(ctx, true); err == nil && len(nicCounters) > 0 {
		selected := make([]gnet.IOCountersStat, 0, len(nicCounters))
		fallbackNonLoop := make([]gnet.IOCountersStat, 0, len(nicCounters))
		for _, ic := range nicCounters {
			low := strings.ToLower(strings.TrimSpace(ic.Name))
			if low == "" || low == "lo" || strings.HasPrefix(low, "lo0") || strings.Contains(low, "loopback") {
				continue
			}
			fallbackNonLoop = append(fallbackNonLoop, ic)
			if !isVirtualOrLoopbackNIC(ic.Name) {
				selected = append(selected, ic)
			}
		}
		if len(selected) == 0 {
			selected = fallbackNonLoop
		}

		var totalRx, totalTx, totalRxPkt, totalTxPkt uint64
		ifaces := make([]store.NetInterfaceMetric, 0, len(selected))
		seenNIC := make(map[string]struct{}, len(selected))
		for _, ic := range selected {
			seenNIC[ic.Name] = struct{}{}
			totalRx += ic.BytesRecv
			totalTx += ic.BytesSent
			totalRxPkt += ic.PacketsRecv
			totalTxPkt += ic.PacketsSent

			ifaceMetric := store.NetInterfaceMetric{
				Name:      ic.Name,
				RxBytes:   ic.BytesRecv,
				TxBytes:   ic.BytesSent,
				RxPackets: ic.PacketsRecv,
				TxPackets: ic.PacketsSent,
				ErrCount:  ic.Errin + ic.Errout,
				DropCount: ic.Dropin + ic.Dropout,
			}
			if prev, ok := nc.prevNICs[ic.Name]; ok {
				dt := now.Sub(prev.ts).Seconds()
				if dt > 0 {
					if ic.BytesRecv >= prev.rxBytes {
						ifaceMetric.RxBps = round2(float64(ic.BytesRecv-prev.rxBytes) / dt)
					}
					if ic.BytesSent >= prev.txBytes {
						ifaceMetric.TxBps = round2(float64(ic.BytesSent-prev.txBytes) / dt)
					}
				}
			}
			nc.prevNICs[ic.Name] = nicIOCounters{ts: now, rxBytes: ic.BytesRecv, txBytes: ic.BytesSent}
			// Keep interfaces that have traffic or are primary NICs
			if ic.BytesRecv > 0 || ic.BytesSent > 0 || len(selected) <= 4 {
				ifaces = append(ifaces, ifaceMetric)
			}
		}
		for name := range nc.prevNICs {
			if _, ok := seenNIC[name]; !ok {
				delete(nc.prevNICs, name)
			}
		}
		sort.SliceStable(ifaces, func(i, j int) bool {
			ti := ifaces[i].RxBytes + ifaces[i].TxBytes
			tj := ifaces[j].RxBytes + ifaces[j].TxBytes
			if ti != tj {
				return ti > tj
			}
			return ifaces[i].Name < ifaces[j].Name
		})
		if len(ifaces) > 12 {
			ifaces = ifaces[:12]
		}
		m.NetRxBytes = totalRx
		m.NetTxBytes = totalTx
		m.NetInterfaces = ifaces

		if !nc.prevNetTime.IsZero() {
			dt := now.Sub(nc.prevNetTime).Seconds()
			if dt > 0 {
				if totalRx >= nc.prevNetRx {
					m.NetRxBps = round2(float64(totalRx-nc.prevNetRx) / dt)
				}
				if totalTx >= nc.prevNetTx {
					m.NetTxBps = round2(float64(totalTx-nc.prevNetTx) / dt)
				}
				if totalRxPkt >= nc.prevNetRxPkt {
					m.NetRxPPS = round2(float64(totalRxPkt-nc.prevNetRxPkt) / dt)
				}
				if totalTxPkt >= nc.prevNetTxPkt {
					m.NetTxPPS = round2(float64(totalTxPkt-nc.prevNetTxPkt) / dt)
				}
			}
		}
		nc.prevNetRx, nc.prevNetTx = totalRx, totalTx
		nc.prevNetRxPkt, nc.prevNetTxPkt = totalRxPkt, totalTxPkt
		nc.prevNetTime = now
	}

	// Attach non-blocking 4-line carrier/BGP network latency measurements.
	if nc.latency != nil {
		nc.latency.maybeTriggerAsync()
		lat := nc.latency.snapshot()
		m.LatencyCTMs = lat.CTMs
		m.LatencyCUMs = lat.CUMs
		m.LatencyCMMs = lat.CMMs
		m.LatencyBGPMs = lat.BGPMs
		m.LatencyCTLoss = lat.CTLoss
		m.LatencyCULoss = lat.CULoss
		m.LatencyCMLoss = lat.CMLoss
		m.LatencyBGPLoss = lat.BGPLoss
	}

	if dCounters, err := disk.IOCountersWithContext(ctx); err == nil {
		var rBytes, wBytes uint64
		for _, dc := range dCounters {
			rBytes += dc.ReadBytes
			wBytes += dc.WriteBytes
		}
		if !nc.prevDiskTime.IsZero() {
			dt := now.Sub(nc.prevDiskTime).Seconds()
			if dt > 0 && rBytes >= nc.prevDiskRead && wBytes >= nc.prevDiskWr {
				m.DiskReadBps = round2(float64(rBytes-nc.prevDiskRead) / dt)
				m.DiskWriteBps = round2(float64(wBytes-nc.prevDiskWr) / dt)
			}
		}
		nc.prevDiskRead, nc.prevDiskWr, nc.prevDiskTime = rBytes, wBytes, now
	}

	return m
}

// CollectContainers samples resource usage and lifecycle status across all Docker containers on this node.
func (nc *NodeCollector) CollectContainers(ctx context.Context, nodeID string) []store.ContainerMetric {
	if nc.docker == nil {
		return nil
	}
	containers, err := nc.docker.ListContainers(ctx, true)
	if err != nil {
		return nil
	}

	now := time.Now()
	out := make([]store.ContainerMetric, 0, len(containers))
	seen := make(map[string]struct{}, len(containers))

	var wg sync.WaitGroup
	var outMu sync.Mutex

	// Bound concurrent container stats calls to avoid CPU spikes on low-end VPS
	sem := make(chan struct{}, 12)

	for _, c := range containers {
		seen[c.ID] = struct{}{}
		name := ""
		if len(c.Names) > 0 {
			name = strings.TrimPrefix(c.Names[0], "/")
		}
		cm := store.ContainerMetric{
			NodeID:         nodeID,
			ServiceID:      c.Labels["tinypass.service_id"],
			ContainerID:    c.ID,
			ContainerName:  name,
			Image:          c.Image,
			SwarmService:   strings.TrimSpace(c.Labels["com.docker.swarm.service.name"]),
			ComposeProject: strings.TrimSpace(c.Labels["com.docker.compose.project"]),
			Timestamp:      now.Unix(),
			Granularity:    "5s",
			Status:         c.State,
		}

		if c.State != "running" {
			outMu.Lock()
			out = append(out, cm)
			outMu.Unlock()
			continue
		}

		wg.Add(1)
		sem <- struct{}{}
		go func(c docker.ContainerSummary, base store.ContainerMetric) {
			defer wg.Done()
			defer func() { <-sem }()

			cCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
			defer cancel()

			if insp, err := nc.docker.InspectContainer(cCtx, c.ID); err == nil {
				base.RestartCount = insp.RestartCount
				base.StartedAt = insp.State.StartedAt
				if insp.State.Health != nil {
					base.Health = insp.State.Health.Status
				}
				if base.ServiceID == "" && insp.Config.Labels != nil {
					base.ServiceID = insp.Config.Labels["tinypass.service_id"]
				}
			}

			if snap, err := nc.docker.ContainerStats(cCtx, c.ID); err == nil {
				base.CPUPct = round2(snap.CPUPct)
				base.MemBytes = snap.MemBytes
				base.MemLimitBytes = snap.MemLimitBytes
				base.MemPct = round2(snap.MemPct)
				base.PIDs = snap.PIDs

				nc.mu.Lock()
				if prev, ok := nc.prevContainer[c.ID]; ok {
					// Compute CPU% from consecutive one-shot samples when Docker did not return PreCPUStats
					if base.CPUPct == 0 && snap.SystemCPUUsage > prev.sysCPU && snap.TotalCPUUsage >= prev.cpuTotal {
						cpuDelta := float64(snap.TotalCPUUsage - prev.cpuTotal)
						sysDelta := float64(snap.SystemCPUUsage - prev.sysCPU)
						onlineCPUs := float64(snap.OnlineCPUs)
						if onlineCPUs <= 0 {
							onlineCPUs = 1
						}
						if sysDelta > 0 && cpuDelta > 0 {
							base.CPUPct = round2((cpuDelta / sysDelta) * onlineCPUs * 100.0)
						}
					}
					dt := now.Sub(prev.ts).Seconds()
					if dt > 0 {
						if snap.NetRxBytes >= prev.netRx {
							base.NetRxBps = round2(float64(snap.NetRxBytes-prev.netRx) / dt)
						}
						if snap.NetTxBytes >= prev.netTx {
							base.NetTxBps = round2(float64(snap.NetTxBytes-prev.netTx) / dt)
						}
						if snap.BlockRead >= prev.blockRead {
							base.BlockReadBps = round2(float64(snap.BlockRead-prev.blockRead) / dt)
						}
						if snap.BlockWrite >= prev.blockWrite {
							base.BlockWriteBps = round2(float64(snap.BlockWrite-prev.blockWrite) / dt)
						}
					}
				}
				nc.prevContainer[c.ID] = containerIOCounters{
					ts:         now,
					cpuTotal:   snap.TotalCPUUsage,
					sysCPU:     snap.SystemCPUUsage,
					netRx:      snap.NetRxBytes,
					netTx:      snap.NetTxBytes,
					blockRead:  snap.BlockRead,
					blockWrite: snap.BlockWrite,
				}
				nc.mu.Unlock()
			}

			outMu.Lock()
			out = append(out, base)
			outMu.Unlock()
		}(c, cm)
	}
	wg.Wait()

	// Evict removed containers from delta cache
	nc.mu.Lock()
	for id := range nc.prevContainer {
		if _, ok := seen[id]; !ok {
			delete(nc.prevContainer, id)
		}
	}
	nc.mu.Unlock()

	return out
}

func round2(v float64) float64 {
	return float64(int64(v*100+0.5)) / 100
}
