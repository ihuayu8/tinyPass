package monitor

import (
	"os"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/shirou/gopsutil/v4/process"
)

const (
	maxControlPlanePoints  = 720 // 1 hour at 5s intervals
	maxControlPlaneSamples = 100
)

// ControlPlaneSubsystemStats supplies DB pool, WebSocket, and SSE counts from the API/Hub layer.
type ControlPlaneSubsystemStats struct {
	DBDialect          string
	DBOpenConns        int
	DBInUse            int
	DBIdle             int
	DBWaitCount        int64
	DBWaitMs           float64
	DBPingMs           float64
	DBSizeBytes        int64
	ClusterAgentsCount int
	SwarmMembersCount  int
	SSESubscribers     int
	ProxyEnabled       bool
	DataDir            string
}

// ControlPlaneInfo holds static/slow metadata for the tinyPass control plane process.
type ControlPlaneInfo struct {
	Version      string `json:"version"`
	GoVersion    string `json:"go_version"`
	OS           string `json:"os"`
	Arch         string `json:"arch"`
	NumCPU       int    `json:"num_cpu"`
	PID          int    `json:"pid"`
	StartedAt    int64  `json:"started_at"`
	UptimeSec    int64  `json:"uptime_sec"`
	DBDialect    string `json:"db_dialect"`
	DBSizeBytes  int64  `json:"db_size_bytes"`
	ProxyEnabled bool   `json:"proxy_enabled"`
	DataDir      string `json:"data_dir"`
}

// ControlPlaneMetric captures one 5-second sample of tinyPass control-plane self-performance.
type ControlPlaneMetric struct {
	Timestamp          int64   `json:"ts_sec"`
	ProcessCPUPct      float64 `json:"process_cpu_pct"`
	ProcessRSSBytes    uint64  `json:"process_rss_bytes"`
	ProcessRSSMB       float64 `json:"process_rss_mb"`
	HeapAllocMB        float64 `json:"heap_alloc_mb"`
	HeapInuseMB        float64 `json:"heap_inuse_mb"`
	HeapSysMB          float64 `json:"heap_sys_mb"`
	SysMemMB           float64 `json:"sys_mem_mb"`
	StackInuseMB       float64 `json:"stack_inuse_mb"`
	Goroutines         int     `json:"goroutines"`
	GCNum              uint32  `json:"gc_num"`
	GCPauseMs          float64 `json:"gc_pause_ms"`
	GCCPUPct           float64 `json:"gc_cpu_pct"`
	OpenFDs            int32   `json:"open_fds"`
	UptimeSec          int64   `json:"uptime_sec"`
	APIReqCount        int64   `json:"api_req_count"`
	APIRPS             float64 `json:"api_rps"`
	API2xx             int64   `json:"api_2xx"`
	API4xx             int64   `json:"api_4xx"`
	API5xx             int64   `json:"api_5xx"`
	APIErrRatePct      float64 `json:"api_err_rate_pct"`
	APILatencyAvgMs    float64 `json:"api_latency_avg_ms"`
	APILatencyP50Ms    float64 `json:"api_latency_p50_ms"`
	APILatencyP95Ms    float64 `json:"api_latency_p95_ms"`
	APILatencyP99Ms    float64 `json:"api_latency_p99_ms"`
	APIInflight        int64   `json:"api_inflight"`
	DBOpenConns        int     `json:"db_open_conns"`
	DBInUse            int     `json:"db_in_use"`
	DBIdle             int     `json:"db_idle"`
	DBWaitCount        int64   `json:"db_wait_count"`
	DBPingMs           float64 `json:"db_ping_ms"`
	DBSizeBytes        int64   `json:"db_size_bytes"`
	ClusterAgentsCount int     `json:"cluster_agents_online"`
	SwarmMembersCount  int     `json:"swarm_members_online"`
	WSAgentsTotal      int     `json:"ws_agents_total"`
	SSESubscribers     int     `json:"sse_subscribers"`
}

// ControlPlaneSample records a slow (>300ms) or 5xx API request served by the tinyPass control plane.
type ControlPlaneSample struct {
	Method    string  `json:"method"`
	Path      string  `json:"path"`
	Status    int     `json:"status"`
	LatencyMs float64 `json:"latency_ms"`
	Timestamp int64   `json:"ts_sec"`
}

// ControlPlaneCollector continuously collects Go runtime, OS process, DB pool, and HTTP API telemetry
// for the tinyPass control plane itself.
type ControlPlaneCollector struct {
	version   string
	pid       int
	startedAt time.Time
	proc      *process.Process

	providerMu sync.RWMutex
	provider   func() ControlPlaneSubsystemStats

	inflight atomic.Int64

	apiMu          sync.Mutex
	windowStart    time.Time
	reqCount       int64
	s2xx           int64
	s4xx           int64
	s5xx           int64
	latenciesMs    []float64
	samples        []ControlPlaneSample

	mu     sync.RWMutex
	ring   []ControlPlaneMetric
	latest *ControlPlaneMetric
}

func NewControlPlaneCollector(version string) *ControlPlaneCollector {
	pid := os.Getpid()
	p, _ := process.NewProcess(int32(pid))
	if p != nil {
		// Prime CPU percent baseline so the first 5s sample has a valid delta.
		_, _ = p.Percent(0)
	}
	now := time.Now()
	return &ControlPlaneCollector{
		version:     version,
		pid:         pid,
		startedAt:   now,
		proc:        p,
		windowStart: now,
		ring:        make([]ControlPlaneMetric, 0, 128),
	}
}

func (c *ControlPlaneCollector) SetStatsProvider(fn func() ControlPlaneSubsystemStats) {
	c.providerMu.Lock()
	c.provider = fn
	c.providerMu.Unlock()
}

func (c *ControlPlaneCollector) TrackInflight(delta int64) {
	c.inflight.Add(delta)
}

func (c *ControlPlaneCollector) RecordAPIRequest(method, path string, status int, latencyMs float64) {
	c.apiMu.Lock()
	defer c.apiMu.Unlock()
	c.reqCount++
	switch {
	case status >= 500:
		c.s5xx++
	case status >= 400:
		c.s4xx++
	default:
		c.s2xx++
	}
	if len(c.latenciesMs) < 4096 {
		c.latenciesMs = append(c.latenciesMs, latencyMs)
	}
	if status >= 500 || latencyMs >= 300 {
		c.samples = append(c.samples, ControlPlaneSample{
			Method:    method,
			Path:      path,
			Status:    status,
			LatencyMs: round2(latencyMs),
			Timestamp: time.Now().Unix(),
		})
		if len(c.samples) > maxControlPlaneSamples {
			c.samples = c.samples[len(c.samples)-maxControlPlaneSamples:]
		}
	}
}

// Collect samples all control-plane metrics, appends a point to the live ring buffer, and returns it.
func (c *ControlPlaneCollector) Collect(now time.Time) ControlPlaneMetric {
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)

	var gcPauseMs float64
	if ms.NumGC > 0 {
		lastIdx := (ms.NumGC + 255) % 256
		gcPauseMs = float64(ms.PauseNs[lastIdx]) / 1e6
	}

	var procCPU float64
	var rssBytes uint64
	var openFDs int32
	if c.proc != nil {
		if pct, err := c.proc.Percent(0); err == nil && pct >= 0 {
			procCPU = round2(pct)
		}
		if mi, err := c.proc.MemoryInfo(); err == nil && mi != nil {
			rssBytes = mi.RSS
		}
		if fds, err := c.proc.NumFDs(); err == nil {
			openFDs = fds
		}
	}

	c.apiMu.Lock()
	elapsed := now.Sub(c.windowStart).Seconds()
	if elapsed < 1 {
		elapsed = 1
	}
	reqCount := c.reqCount
	s2xx := c.s2xx
	s4xx := c.s4xx
	s5xx := c.s5xx
	lats := c.latenciesMs
	c.windowStart = now
	c.reqCount = 0
	c.s2xx = 0
	c.s4xx = 0
	c.s5xx = 0
	c.latenciesMs = nil
	c.apiMu.Unlock()

	var avgMs, p50, p95, p99 float64
	if len(lats) > 0 {
		sort.Float64s(lats)
		var sum float64
		for _, v := range lats {
			sum += v
		}
		avgMs = round2(sum / float64(len(lats)))
		p50 = round2(percentileSorted(lats, 0.50))
		p95 = round2(percentileSorted(lats, 0.95))
		p99 = round2(percentileSorted(lats, 0.99))
	}
	var errRate float64
	if reqCount > 0 {
		errRate = round2(float64(s5xx) / float64(reqCount) * 100.0)
	}

	var sub ControlPlaneSubsystemStats
	c.providerMu.RLock()
	prov := c.provider
	c.providerMu.RUnlock()
	if prov != nil {
		sub = prov()
	}

	inflight := c.inflight.Load()
	if inflight < 0 {
		inflight = 0
	}

	pt := ControlPlaneMetric{
		Timestamp:          now.Unix(),
		ProcessCPUPct:      procCPU,
		ProcessRSSBytes:    rssBytes,
		ProcessRSSMB:       round2(float64(rssBytes) / 1024 / 1024),
		HeapAllocMB:        round2(float64(ms.HeapAlloc) / 1024 / 1024),
		HeapInuseMB:        round2(float64(ms.HeapInuse) / 1024 / 1024),
		HeapSysMB:          round2(float64(ms.HeapSys) / 1024 / 1024),
		SysMemMB:           round2(float64(ms.Sys) / 1024 / 1024),
		StackInuseMB:       round2(float64(ms.StackInuse) / 1024 / 1024),
		Goroutines:         runtime.NumGoroutine(),
		GCNum:              ms.NumGC,
		GCPauseMs:          round2(gcPauseMs),
		GCCPUPct:           round2(ms.GCCPUFraction * 100.0),
		OpenFDs:            openFDs,
		UptimeSec:          int64(now.Sub(c.startedAt).Seconds()),
		APIReqCount:        reqCount,
		APIRPS:             round2(float64(reqCount) / elapsed),
		API2xx:             s2xx,
		API4xx:             s4xx,
		API5xx:             s5xx,
		APIErrRatePct:      errRate,
		APILatencyAvgMs:    avgMs,
		APILatencyP50Ms:    p50,
		APILatencyP95Ms:    p95,
		APILatencyP99Ms:    p99,
		APIInflight:        inflight,
		DBOpenConns:        sub.DBOpenConns,
		DBInUse:            sub.DBInUse,
		DBIdle:             sub.DBIdle,
		DBWaitCount:        sub.DBWaitCount,
		DBPingMs:           round2(sub.DBPingMs),
		DBSizeBytes:        sub.DBSizeBytes,
		ClusterAgentsCount: sub.ClusterAgentsCount,
		SwarmMembersCount:  sub.SwarmMembersCount,
		WSAgentsTotal:      sub.ClusterAgentsCount + sub.SwarmMembersCount,
		SSESubscribers:     sub.SSESubscribers,
	}

	c.mu.Lock()
	ptCopy := pt
	c.latest = &ptCopy
	c.ring = append(c.ring, pt)
	if len(c.ring) > maxControlPlanePoints {
		c.ring = c.ring[len(c.ring)-maxControlPlanePoints:]
	}
	c.mu.Unlock()
	return pt
}

func (c *ControlPlaneCollector) Latest() *ControlPlaneMetric {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.latest == nil {
		return nil
	}
	cp := *c.latest
	return &cp
}

func (c *ControlPlaneCollector) Series(sinceSec int64) []ControlPlaneMetric {
	c.mu.RLock()
	defer c.mu.RUnlock()
	out := make([]ControlPlaneMetric, 0, len(c.ring))
	for _, pt := range c.ring {
		if pt.Timestamp >= sinceSec {
			out = append(out, pt)
		}
	}
	return out
}

func (c *ControlPlaneCollector) RecentSamples(limit int) []ControlPlaneSample {
	c.apiMu.Lock()
	defer c.apiMu.Unlock()
	if limit <= 0 {
		limit = 30
	}
	out := make([]ControlPlaneSample, 0, min(limit, len(c.samples)))
	for i := len(c.samples) - 1; i >= 0 && len(out) < limit; i-- {
		out = append(out, c.samples[i])
	}
	return out
}

func (c *ControlPlaneCollector) Info() ControlPlaneInfo {
	var sub ControlPlaneSubsystemStats
	c.providerMu.RLock()
	prov := c.provider
	c.providerMu.RUnlock()
	if prov != nil {
		sub = prov()
	}
	return ControlPlaneInfo{
		Version:      c.version,
		GoVersion:    runtime.Version(),
		OS:           runtime.GOOS,
		Arch:         runtime.GOARCH,
		NumCPU:       runtime.NumCPU(),
		PID:          c.pid,
		StartedAt:    c.startedAt.Unix(),
		UptimeSec:    int64(time.Since(c.startedAt).Seconds()),
		DBDialect:    sub.DBDialect,
		DBSizeBytes:  sub.DBSizeBytes,
		ProxyEnabled: sub.ProxyEnabled,
		DataDir:      sub.DataDir,
	}
}

// IsStreamingPath identifies long-lived SSE or WebSocket paths excluded from API latency percentiles.
func IsStreamingPath(path string) bool {
	return strings.HasSuffix(path, "/stream") ||
		strings.HasSuffix(path, "/ws") ||
		strings.HasSuffix(path, "/terminal") ||
		strings.HasSuffix(path, "/sse")
}

func percentileSorted(sorted []float64, p float64) float64 {
	if len(sorted) == 0 {
		return 0
	}
	idx := int(float64(len(sorted)-1) * p)
	if idx < 0 {
		idx = 0
	}
	if idx >= len(sorted) {
		idx = len(sorted) - 1
	}
	return sorted[idx]
}
