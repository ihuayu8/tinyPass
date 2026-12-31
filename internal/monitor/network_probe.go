package monitor

import (
	"context"
	"math"
	"net"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/tinypass/tinypass/internal/store"
)

// LatencyTarget describes a built-in network latency probe line (CT / CU / CM / BGP).
type LatencyTarget struct {
	Key     string `json:"key"`
	LabelZH string `json:"label_zh"`
	LabelEN string `json:"label_en"`
	Host    string `json:"host"`
	Color   string `json:"color"`
}

// DefaultLatencyTargets returns the four standard carrier & BGP probe endpoints.
func DefaultLatencyTargets() []LatencyTarget {
	return []LatencyTarget{
		{Key: "ct", LabelZH: "电信", LabelEN: "Telecom (CT)", Host: "gd-ct-dualstack.ip.zstaticcdn.com", Color: "#38bdf8"},
		{Key: "cu", LabelZH: "联通", LabelEN: "Unicom (CU)", Host: "gd-cu-dualstack.ip.zstaticcdn.com", Color: "#f59e0b"},
		{Key: "cm", LabelZH: "移动", LabelEN: "Mobile (CM)", Host: "gd-cm-dualstack.ip.zstaticcdn.com", Color: "#10b981"},
		{Key: "bgp", LabelZH: "BGP", LabelEN: "BGP", Host: "lf3-ips.zstaticcdn.com", Color: "#a78bfa"},
	}
}

// LatencyLineStat summarizes one probe line over a selected time window.
type LatencyLineStat struct {
	Key        string  `json:"key"`
	LabelZH    string  `json:"label_zh"`
	LabelEN    string  `json:"label_en"`
	Host       string  `json:"host"`
	Color      string  `json:"color"`
	CurrentMs  float64 `json:"current_ms"`  // >0 valid ms, -1 timeout/loss, 0 unmeasured
	AvgMs      float64 `json:"avg_ms"`
	MinMs      float64 `json:"min_ms"`
	MaxMs      float64 `json:"max_ms"`
	JitterMs   float64 `json:"jitter_ms"`   // mean absolute difference between consecutive valid samples
	LossPct    float64 `json:"loss_pct"`    // 0..100
	Samples    int     `json:"samples"`     // total measured samples (>0 or -1)
	FailCount  int     `json:"fail_count"`
}

// LatencySnapshot holds the most recent probe result and rolling loss for all 4 lines.
type LatencySnapshot struct {
	CTMs    float64
	CUMs    float64
	CMMs    float64
	BGPMs   float64
	CTLoss  float64
	CULoss  float64
	CMLoss  float64
	BGPLoss float64
}

const (
	latencyProbeInterval = 15 * time.Second
	latencyProbeTimeout  = 3 * time.Second
	latencyDNSRefresh    = 5 * time.Minute
	latencyLossWindow    = 20
)

type cachedDNS struct {
	ips       []string
	expiresAt time.Time
}

type targetProbeState struct {
	latestMs float64
	history  []bool // true = ok, false = failed/timeout
}

type latencyProber struct {
	targets  []LatencyTarget
	interval time.Duration
	probeFn  func(ctx context.Context, host string) (float64, bool)

	mu         sync.Mutex
	probing    bool
	lastProbe  time.Time
	states     map[string]*targetProbeState
	dnsCache   map[string]cachedDNS
	dnsCacheMu sync.Mutex
}

func newLatencyProber() *latencyProber {
	p := &latencyProber{
		targets:  DefaultLatencyTargets(),
		interval: latencyProbeInterval,
		states:   make(map[string]*targetProbeState, 4),
		dnsCache: make(map[string]cachedDNS, 4),
	}
	for _, t := range p.targets {
		p.states[t.Key] = &targetProbeState{}
	}
	p.probeFn = p.tcpPingHost
	return p
}

// maybeTriggerAsync starts a non-blocking probe cycle if enough time has elapsed.
func (p *latencyProber) maybeTriggerAsync() {
	now := time.Now()
	p.mu.Lock()
	if p.probing || (!p.lastProbe.IsZero() && now.Sub(p.lastProbe) < p.interval) {
		p.mu.Unlock()
		return
	}
	p.probing = true
	p.mu.Unlock()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()
		p.probeOnce(ctx)
	}()
}

// probeOnce probes all configured targets concurrently and records their results.
func (p *latencyProber) probeOnce(ctx context.Context) {
	type probeRes struct {
		key string
		ms  float64
		ok  bool
	}
	results := make([]probeRes, len(p.targets))
	var wg sync.WaitGroup
	for i, t := range p.targets {
		wg.Add(1)
		go func(idx int, target LatencyTarget) {
			defer wg.Done()
			tCtx, cancel := context.WithTimeout(ctx, latencyProbeTimeout)
			defer cancel()
			ms, ok := p.probeFn(tCtx, target.Host)
			results[idx] = probeRes{key: target.Key, ms: ms, ok: ok}
		}(i, t)
	}
	wg.Wait()

	p.mu.Lock()
	defer p.mu.Unlock()
	p.lastProbe = time.Now()
	p.probing = false
	for _, r := range results {
		st, exists := p.states[r.key]
		if !exists {
			st = &targetProbeState{}
			p.states[r.key] = st
		}
		if r.ok && r.ms > 0 {
			st.latestMs = round2(r.ms)
		} else {
			st.latestMs = -1
		}
		st.history = append(st.history, r.ok)
		if len(st.history) > latencyLossWindow {
			st.history = st.history[len(st.history)-latencyLossWindow:]
		}
	}
}

func (p *latencyProber) snapshot() LatencySnapshot {
	p.mu.Lock()
	defer p.mu.Unlock()
	get := func(key string) (float64, float64) {
		st := p.states[key]
		if st == nil || len(st.history) == 0 {
			return 0, 0
		}
		fails := 0
		for _, ok := range st.history {
			if !ok {
				fails++
			}
		}
		loss := round2(float64(fails) / float64(len(st.history)) * 100.0)
		return st.latestMs, loss
	}
	ctMs, ctLoss := get("ct")
	cuMs, cuLoss := get("cu")
	cmMs, cmLoss := get("cm")
	bgpMs, bgpLoss := get("bgp")
	return LatencySnapshot{
		CTMs:    ctMs,
		CUMs:    cuMs,
		CMMs:    cmMs,
		BGPMs:   bgpMs,
		CTLoss:  ctLoss,
		CULoss:  cuLoss,
		CMLoss:  cmLoss,
		BGPLoss: bgpLoss,
	}
}

func (p *latencyProber) resolveHostIPs(ctx context.Context, host string) ([]string, error) {
	now := time.Now()
	p.dnsCacheMu.Lock()
	if entry, ok := p.dnsCache[host]; ok && now.Before(entry.expiresAt) && len(entry.ips) > 0 {
		ips := append([]string(nil), entry.ips...)
		p.dnsCacheMu.Unlock()
		return ips, nil
	}
	p.dnsCacheMu.Unlock()

	if ip := net.ParseIP(host); ip != nil {
		return []string{ip.String()}, nil
	}

	dCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	addrs, err := net.DefaultResolver.LookupIPAddr(dCtx, host)
	if err != nil || len(addrs) == 0 {
		return nil, err
	}
	// Prefer IPv4 addresses first for stable RTT comparison, keeping IPv6 as fallback.
	var v4, v6 []string
	seen := make(map[string]bool, len(addrs))
	for _, a := range addrs {
		s := a.IP.String()
		if seen[s] {
			continue
		}
		seen[s] = true
		if a.IP.To4() != nil {
			v4 = append(v4, s)
		} else {
			v6 = append(v6, s)
		}
	}
	ips := append(v4, v6...)
	p.dnsCacheMu.Lock()
	p.dnsCache[host] = cachedDNS{ips: ips, expiresAt: now.Add(latencyDNSRefresh)}
	p.dnsCacheMu.Unlock()
	return ips, nil
}

// tcpPingHost measures pure TCP 3-way handshake RTT to a resolved IP (excluding DNS lookup time).
// Works without raw-socket/root privileges inside Docker containers across Linux, macOS, and Windows.
func (p *latencyProber) tcpPingHost(ctx context.Context, host string) (float64, bool) {
	ips, err := p.resolveHostIPs(ctx, host)
	if err != nil || len(ips) == 0 {
		return -1, false
	}
	targetIP := ips[0]
	dialer := &net.Dialer{Timeout: 2500 * time.Millisecond}
	for _, port := range []string{"443", "80"} {
		start := time.Now()
		conn, dialErr := dialer.DialContext(ctx, "tcp", net.JoinHostPort(targetIP, port))
		if dialErr == nil {
			ms := float64(time.Since(start).Microseconds()) / 1000.0
			_ = conn.Close()
			if ms < 0.01 {
				ms = 0.01
			}
			return ms, true
		}
		// Only try port 80 when port 443 explicitly refused; on timeout skip to avoid doubling delay.
		if !strings.Contains(strings.ToLower(dialErr.Error()), "refused") {
			break
		}
	}
	// Invalidate DNS cache on failure so the next probe re-resolves fresh CDN edge IPs.
	p.dnsCacheMu.Lock()
	delete(p.dnsCache, host)
	p.dnsCacheMu.Unlock()
	return -1, false
}

// ComputeLatencyStats calculates per-carrier RTT statistics (current/avg/min/max/jitter/loss)
// across a host time-series and optional latest live metric.
func ComputeLatencyStats(points []store.HostMetric, latest *store.HostMetric) []LatencyLineStat {
	targets := DefaultLatencyTargets()
	out := make([]LatencyLineStat, 0, len(targets))

	extract := func(m store.HostMetric, key string) (float64, float64) {
		switch key {
		case "ct":
			return m.LatencyCTMs, m.LatencyCTLoss
		case "cu":
			return m.LatencyCUMs, m.LatencyCULoss
		case "cm":
			return m.LatencyCMMs, m.LatencyCMLoss
		case "bgp":
			return m.LatencyBGPMs, m.LatencyBGPLoss
		default:
			return 0, 0
		}
	}

	for _, t := range targets {
		stat := LatencyLineStat{
			Key:     t.Key,
			LabelZH: t.LabelZH,
			LabelEN: t.LabelEN,
			Host:    t.Host,
			Color:   t.Color,
		}
		var (
			validSum   float64
			validCount int
			minMs      float64
			maxMs      float64
			prevValid  float64
			hasPrev    bool
			jitterSum  float64
			jitterN    int
			lossSum    float64
			lossN      int
		)

		for _, pt := range points {
			ms, loss := extract(pt, t.Key)
			if ms == 0 && loss == 0 {
				continue
			}
			stat.Samples++
			stat.CurrentMs = ms
			if ms > 0 {
				validSum += ms
				validCount++
				if minMs == 0 || ms < minMs {
					minMs = ms
				}
				if ms > maxMs {
					maxMs = ms
				}
				if hasPrev {
					jitterSum += math.Abs(ms - prevValid)
					jitterN++
				}
				prevValid = ms
				hasPrev = true
			} else if ms < 0 {
				stat.FailCount++
			}
			lossSum += loss
			lossN++
		}

		if latest != nil {
			ms, loss := extract(*latest, t.Key)
			if ms != 0 || loss != 0 {
				stat.CurrentMs = ms
				if stat.Samples == 0 {
					stat.Samples = 1
					if ms > 0 {
						validSum = ms
						validCount = 1
						minMs = ms
						maxMs = ms
					} else if ms < 0 {
						stat.FailCount = 1
					}
				}
				// Prefer latest rolling loss when live sample has it; otherwise blend with window average.
				if lossN == 0 {
					stat.LossPct = round2(loss)
				}
			}
		}

		if validCount > 0 {
			stat.AvgMs = round2(validSum / float64(validCount))
			stat.MinMs = round2(minMs)
			stat.MaxMs = round2(maxMs)
		}
		if jitterN > 0 {
			stat.JitterMs = round2(jitterSum / float64(jitterN))
		}
		if lossN > 0 {
			avgLoss := lossSum / float64(lossN)
			if stat.FailCount > 0 && stat.Samples > 0 {
				failRatio := float64(stat.FailCount) / float64(stat.Samples) * 100.0
				if failRatio > avgLoss {
					avgLoss = failRatio
				}
			}
			stat.LossPct = round2(avgLoss)
		}
		out = append(out, stat)
	}
	return out
}

// isVirtualOrLoopbackNIC returns true for loopback and container/bridge virtual interfaces
// that would double-count host traffic when aggregated with the primary NIC.
func isVirtualOrLoopbackNIC(name string) bool {
	n := strings.ToLower(strings.TrimSpace(name))
	if n == "" || n == "lo" || strings.HasPrefix(n, "lo0") || strings.Contains(n, "loopback") {
		return true
	}
	virtualPrefixes := []string{
		"veth", "docker", "br-", "cni", "flannel", "cali", "virbr",
		"kube", "tunl", "dummy", "ip6tnl", "sit", "gre", "erspan",
		"ifb", "teql", "nlmon", "vxlan", "podman", "lxcbr", "incusbr",
	}
	for _, p := range virtualPrefixes {
		if strings.HasPrefix(n, p) {
			return true
		}
	}
	return false
}

// BillingCycleBounds computes the current monthly billing cycle [startUnix, endUnix)
// for a reset day in 1..28 and returns remaining whole days until reset.
func BillingCycleBounds(now time.Time, resetDay int) (startUnix, endUnix int64, daysRemaining int) {
	if resetDay < 1 || resetDay > 28 {
		resetDay = 1
	}
	loc := now.Location()
	y, m, d := now.Date()
	var start, end time.Time
	if d >= resetDay {
		start = time.Date(y, m, resetDay, 0, 0, 0, 0, loc)
		end = start.AddDate(0, 1, 0)
	} else {
		start = time.Date(y, m, resetDay, 0, 0, 0, 0, loc).AddDate(0, -1, 0)
		end = time.Date(y, m, resetDay, 0, 0, 0, 0, loc)
	}
	rem := int(math.Ceil(end.Sub(now).Hours() / 24.0))
	if rem < 0 {
		rem = 0
	}
	return start.Unix(), end.Unix(), rem
}

// CountedTrafficBytes returns the billable traffic bytes based on the configured direction mode.
func CountedTrafficBytes(rx, tx uint64, direction string) uint64 {
	switch direction {
	case "tx":
		return tx
	case "rx":
		return rx
	case "max":
		if tx > rx {
			return tx
		}
		return rx
	default:
		return rx + tx
	}
}

// MergeTrafficBuckets combines persisted DB hourly buckets with unflushed in-memory deltas.
func MergeTrafficBuckets(dbBuckets, pending []store.HostTrafficBucket, fromSec, toSec int64) []store.HostTrafficBucket {
	byHour := make(map[int64]store.HostTrafficBucket, len(dbBuckets)+len(pending))
	for _, b := range dbBuckets {
		if b.HourTS < fromSec || b.HourTS > toSec {
			continue
		}
		byHour[b.HourTS] = b
	}
	for _, p := range pending {
		if p.HourTS < fromSec || p.HourTS > toSec {
			continue
		}
		cur, ok := byHour[p.HourTS]
		if !ok {
			byHour[p.HourTS] = p
			continue
		}
		cur.RxBytes += p.RxBytes
		cur.TxBytes += p.TxBytes
		if p.PeakRxBps > cur.PeakRxBps {
			cur.PeakRxBps = p.PeakRxBps
		}
		if p.PeakTxBps > cur.PeakTxBps {
			cur.PeakTxBps = p.PeakTxBps
		}
		byHour[p.HourTS] = cur
	}
	out := make([]store.HostTrafficBucket, 0, len(byHour))
	for _, b := range byHour {
		out = append(out, b)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].HourTS < out[j].HourTS })
	return out
}
