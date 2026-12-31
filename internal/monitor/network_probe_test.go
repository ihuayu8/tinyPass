package monitor

import (
	"context"
	"testing"
	"time"

	"github.com/tinypass/tinypass/internal/crypto"
	"github.com/tinypass/tinypass/internal/hub"
	"github.com/tinypass/tinypass/internal/store"
)

func TestDefaultLatencyTargets(t *testing.T) {
	targets := DefaultLatencyTargets()
	if len(targets) != 4 {
		t.Fatalf("expected 4 default latency targets, got %d", len(targets))
	}
	want := map[string]string{
		"ct":  "gd-ct-dualstack.ip.zstaticcdn.com",
		"cu":  "gd-cu-dualstack.ip.zstaticcdn.com",
		"cm":  "gd-cm-dualstack.ip.zstaticcdn.com",
		"bgp": "lf3-ips.zstaticcdn.com",
	}
	for _, tgt := range targets {
		if want[tgt.Key] != tgt.Host {
			t.Fatalf("target %q expected host %q, got %q", tgt.Key, want[tgt.Key], tgt.Host)
		}
	}
}

func TestLatencyProberSlidingWindowAndStats(t *testing.T) {
	p := newLatencyProber()
	round := 0
	p.probeFn = func(ctx context.Context, host string) (float64, bool) {
		switch host {
		case "gd-ct-dualstack.ip.zstaticcdn.com":
			if round == 1 {
				return 20.0, true
			}
			return 30.0, true
		case "gd-cu-dualstack.ip.zstaticcdn.com":
			if round == 1 {
				return -1, false
			}
			return 42.5, true
		case "gd-cm-dualstack.ip.zstaticcdn.com":
			return -1, false
		default:
			return 18.2, true
		}
	}

	round = 1
	p.probeOnce(context.Background())
	snap1 := p.snapshot()
	if snap1.CTMs != 20.0 || snap1.CTLoss != 0 {
		t.Fatalf("round 1 CT mismatch: %+v", snap1)
	}
	if snap1.CUMs != -1 || snap1.CULoss != 100 {
		t.Fatalf("round 1 CU expected timeout & 100%% loss: %+v", snap1)
	}

	round = 2
	p.probeOnce(context.Background())
	snap2 := p.snapshot()
	if snap2.CTMs != 30.0 || snap2.CTLoss != 0 {
		t.Fatalf("round 2 CT mismatch: %+v", snap2)
	}
	if snap2.CUMs != 42.5 || snap2.CULoss != 50 {
		t.Fatalf("round 2 CU expected 42.5ms & 50%% loss: %+v", snap2)
	}
	if snap2.CMMs != -1 || snap2.CMLoss != 100 {
		t.Fatalf("round 2 CM expected -1 & 100%% loss: %+v", snap2)
	}
	if snap2.BGPMs != 18.2 || snap2.BGPLoss != 0 {
		t.Fatalf("round 2 BGP mismatch: %+v", snap2)
	}

	pts := []store.HostMetric{
		{Timestamp: 100, LatencyCTMs: 20, LatencyCUMs: -1, LatencyCULoss: 100, LatencyCMMs: -1, LatencyCMLoss: 100, LatencyBGPMs: 16},
		{Timestamp: 160, LatencyCTMs: 30, LatencyCUMs: 42.5, LatencyCULoss: 50, LatencyCMMs: -1, LatencyCMLoss: 100, LatencyBGPMs: 20},
	}
	stats := ComputeLatencyStats(pts, &pts[1])
	byKey := map[string]LatencyLineStat{}
	for _, s := range stats {
		byKey[s.Key] = s
	}
	if byKey["ct"].AvgMs != 25 || byKey["ct"].MinMs != 20 || byKey["ct"].MaxMs != 30 || byKey["ct"].JitterMs != 10 {
		t.Fatalf("unexpected CT stats: %+v", byKey["ct"])
	}
	if byKey["cu"].AvgMs != 42.5 || byKey["cu"].FailCount != 1 || byKey["cu"].LossPct < 50 {
		t.Fatalf("unexpected CU stats: %+v", byKey["cu"])
	}
	if byKey["cm"].CurrentMs != -1 || byKey["cm"].AvgMs != 0 || byKey["cm"].LossPct != 100 {
		t.Fatalf("unexpected CM stats: %+v", byKey["cm"])
	}
}

func TestIsVirtualOrLoopbackNIC(t *testing.T) {
	virtuals := []string{"lo", "lo0", "docker0", "docker_gwbridge", "veth1a2b3c", "br-9876543", "flannel.1", "cni0", "cali12345"}
	for _, n := range virtuals {
		if !isVirtualOrLoopbackNIC(n) {
			t.Fatalf("expected %q to be treated as virtual/loopback NIC", n)
		}
	}
	physicals := []string{"eth0", "ens3", "enp1s0", "eno1", "bond0", "wg0", "Ethernet", "Wi-Fi"}
	for _, n := range physicals {
		if isVirtualOrLoopbackNIC(n) {
			t.Fatalf("expected %q to be treated as physical/active NIC", n)
		}
	}
}

func TestBillingCycleBoundsAndCountedTraffic(t *testing.T) {
	loc := time.UTC
	now := time.Date(2026, 5, 10, 12, 0, 0, 0, loc)
	start, end, rem := BillingCycleBounds(now, 15)
	wantStart := time.Date(2026, 4, 15, 0, 0, 0, 0, loc).Unix()
	wantEnd := time.Date(2026, 5, 15, 0, 0, 0, 0, loc).Unix()
	if start != wantStart || end != wantEnd || rem != 5 {
		t.Fatalf("reset=15 on May 10: got start=%d end=%d rem=%d (want %d %d 5)", start, end, rem, wantStart, wantEnd)
	}

	if got := CountedTrafficBytes(300, 700, "both"); got != 1000 {
		t.Fatalf("both: got %d", got)
	}
	if got := CountedTrafficBytes(300, 700, "tx"); got != 700 {
		t.Fatalf("tx: got %d", got)
	}
	if got := CountedTrafficBytes(300, 700, "rx"); got != 300 {
		t.Fatalf("rx: got %d", got)
	}
	if got := CountedTrafficBytes(300, 700, "max"); got != 700 {
		t.Fatalf("max: got %d", got)
	}
}

func TestServiceTrafficAccountingRebootLegacyAndRollup(t *testing.T) {
	cipher, err := crypto.NewCipher("test-master-secret-key-32-chars-ok")
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open("", t.TempDir(), cipher)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	svc := NewService(st, "node-1", nil, nil, "test", nil)
	ctx := context.Background()
	now := time.Now().Unix()
	hourTS := (now / 3600) * 3600

	// 1. Raw counter samples including a reboot counter reset
	svc.IngestNodeBatch("node-1", hub.MetricsBatchPayload{
		Host: &store.HostMetric{NodeID: "node-1", Timestamp: now - 20, NetRxBytes: 1000, NetTxBytes: 2000, NetRxBps: 100, NetTxBps: 200},
	})
	svc.IngestNodeBatch("node-1", hub.MetricsBatchPayload{
		Host: &store.HostMetric{NodeID: "node-1", Timestamp: now - 15, NetRxBytes: 6000, NetTxBytes: 10000, NetRxBps: 1000, NetTxBps: 1600},
	})
	// Reboot reset: counters drop below previous values
	svc.IngestNodeBatch("node-1", hub.MetricsBatchPayload{
		Host: &store.HostMetric{NodeID: "node-1", Timestamp: now - 10, NetRxBytes: 500, NetTxBytes: 800, NetRxBps: 100, NetTxBps: 160},
	})

	// Before flush, pending buckets should reflect 5000+500=5500 rx and 8000+800=8800 tx
	pending := svc.PendingTrafficBuckets("node-1")
	if len(pending) != 1 || pending[0].RxBytes != 5500 || pending[0].TxBytes != 8800 || pending[0].PeakRxBps != 1000 || pending[0].PeakTxBps != 1600 {
		t.Fatalf("unexpected pending traffic before flush: %+v", pending)
	}

	// Flush to DB and verify persistence
	svc.FlushPendingTraffic(ctx)
	if len(svc.PendingTrafficBuckets("node-1")) != 0 {
		t.Fatalf("expected empty pending traffic after flush")
	}
	dbBuckets, err := st.QueryHostTrafficHourly(ctx, "node-1", hourTS-3600, hourTS+3600)
	if err != nil || len(dbBuckets) != 1 {
		t.Fatalf("query traffic hourly: err=%v buckets=%+v", err, dbBuckets)
	}
	if dbBuckets[0].RxBytes != 5500 || dbBuckets[0].TxBytes != 8800 {
		t.Fatalf("unexpected DB traffic bucket: %+v", dbBuckets[0])
	}

	// 2. Legacy agent without raw cumulative counters integrates live bps * dt
	svc.IngestNodeBatch("legacy-node", hub.MetricsBatchPayload{
		Host: &store.HostMetric{NodeID: "legacy-node", Timestamp: now - 10, NetRxBps: 500, NetTxBps: 1000},
	})
	svc.IngestNodeBatch("legacy-node", hub.MetricsBatchPayload{
		Host: &store.HostMetric{NodeID: "legacy-node", Timestamp: now - 5, NetRxBps: 500, NetTxBps: 1000},
	})
	legacyPending := svc.PendingTrafficBuckets("legacy-node")
	if len(legacyPending) != 1 || legacyPending[0].RxBytes != 2500 || legacyPending[0].TxBytes != 5000 {
		t.Fatalf("expected legacy bps integration 2500/5000, got %+v", legacyPending)
	}

	// 3. Verify host_metrics rollup preserves positive latency averages and -1 timeout without mixing 0/-1
	_ = st.InsertHostMetric(ctx, store.HostMetric{
		NodeID: "node-1", Timestamp: now - 120, Granularity: "1m",
		LatencyCTMs: 20, LatencyCUMs: -1, LatencyCMMs: -1, LatencyBGPMs: 0,
	})
	_ = st.InsertHostMetric(ctx, store.HostMetric{
		NodeID: "node-1", Timestamp: now - 60, Granularity: "1m",
		LatencyCTMs: 40, LatencyCUMs: 50, LatencyCMMs: -1, LatencyBGPMs: 0,
	})
	st.RollupMetrics(ctx, "1m", "5m", 300, 600)
	rolled, err := st.QueryHostMetrics(ctx, "node-1", "5m", now-600, now+600)
	if err != nil || len(rolled) != 1 {
		t.Fatalf("expected 1 rolled 5m metric, err=%v got=%+v", err, rolled)
	}
	if rolled[0].LatencyCTMs != 30 || rolled[0].LatencyCUMs != 50 || rolled[0].LatencyCMMs != -1 || rolled[0].LatencyBGPMs != 0 {
		t.Fatalf("unexpected rolled latencies: ct=%v cu=%v cm=%v bgp=%v",
			rolled[0].LatencyCTMs, rolled[0].LatencyCUMs, rolled[0].LatencyCMMs, rolled[0].LatencyBGPMs)
	}
}
