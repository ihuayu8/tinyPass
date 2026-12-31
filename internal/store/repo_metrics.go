package store

import (
	"context"
	"database/sql"
	"time"
)

// ---- Host Metrics ----

func (s *Store) InsertHostMetric(ctx context.Context, m HostMetric) error {
	if m.Granularity == "" {
		m.Granularity = "1m"
	}
	_, err := s.exec(ctx,
		`INSERT INTO host_metrics (
			node_id, ts_sec, granularity, cpu_pct, cpu_user, cpu_sys, cpu_iowait,
			load1, load5, load15, mem_used_bytes, mem_total_bytes, mem_pct, swap_pct,
			disk_used_bytes, disk_total_bytes, disk_pct, net_rx_bps, net_tx_bps, disk_read_bps, disk_write_bps
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(node_id, granularity, ts_sec) DO UPDATE SET
			cpu_pct = excluded.cpu_pct, mem_pct = excluded.mem_pct, disk_pct = excluded.disk_pct,
			net_rx_bps = excluded.net_rx_bps, net_tx_bps = excluded.net_tx_bps`,
		m.NodeID, m.Timestamp, m.Granularity, m.CPUPct, m.CPUUser, m.CPUSys, m.CPUIOWait,
		m.Load1, m.Load5, m.Load15, int64(m.MemUsedBytes), int64(m.MemTotalBytes), m.MemPct, m.SwapPct,
		int64(m.DiskUsedBytes), int64(m.DiskTotalBytes), m.DiskPct, m.NetRxBps, m.NetTxBps, m.DiskReadBps, m.DiskWriteBps,
	)
	return err
}

func (s *Store) QueryHostMetrics(ctx context.Context, nodeID, granularity string, fromSec, toSec int64) ([]HostMetric, error) {
	if granularity == "" {
		granularity = "1m"
	}
	rows, err := s.query(ctx,
		`SELECT node_id, ts_sec, granularity, cpu_pct, cpu_user, cpu_sys, cpu_iowait,
		        load1, load5, load15, mem_used_bytes, mem_total_bytes, mem_pct, swap_pct,
		        disk_used_bytes, disk_total_bytes, disk_pct, net_rx_bps, net_tx_bps, disk_read_bps, disk_write_bps
		   FROM host_metrics
		  WHERE node_id = ? AND granularity = ? AND ts_sec >= ? AND ts_sec <= ?
		  ORDER BY ts_sec ASC`,
		nodeID, granularity, fromSec, toSec,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]HostMetric, 0)
	for rows.Next() {
		var m HostMetric
		var memUsed, memTotal, diskUsed, diskTotal int64
		if err := rows.Scan(
			&m.NodeID, &m.Timestamp, &m.Granularity, &m.CPUPct, &m.CPUUser, &m.CPUSys, &m.CPUIOWait,
			&m.Load1, &m.Load5, &m.Load15, &memUsed, &memTotal, &m.MemPct, &m.SwapPct,
			&diskUsed, &diskTotal, &m.DiskPct, &m.NetRxBps, &m.NetTxBps, &m.DiskReadBps, &m.DiskWriteBps,
		); err != nil {
			return nil, err
		}
		m.MemUsedBytes = uint64(memUsed)
		m.MemTotalBytes = uint64(memTotal)
		m.DiskUsedBytes = uint64(diskUsed)
		m.DiskTotalBytes = uint64(diskTotal)
		out = append(out, m)
	}
	return out, rows.Err()
}

// ---- Container Metrics ----

func (s *Store) InsertContainerMetric(ctx context.Context, m ContainerMetric) error {
	if m.Granularity == "" {
		m.Granularity = "1m"
	}
	_, err := s.exec(ctx,
		`INSERT INTO container_metrics (
			node_id, service_id, container_id, container_name, ts_sec, granularity,
			cpu_pct, mem_bytes, mem_limit_bytes, mem_pct, net_rx_bps, net_tx_bps,
			block_read_bps, block_write_bps, pids, status, restart_count
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(node_id, container_id, granularity, ts_sec) DO UPDATE SET
			service_id = CASE WHEN excluded.service_id != '' THEN excluded.service_id ELSE container_metrics.service_id END,
			cpu_pct = excluded.cpu_pct, mem_bytes = excluded.mem_bytes, mem_limit_bytes = excluded.mem_limit_bytes,
			mem_pct = excluded.mem_pct, net_rx_bps = excluded.net_rx_bps, net_tx_bps = excluded.net_tx_bps,
			block_read_bps = excluded.block_read_bps, block_write_bps = excluded.block_write_bps,
			pids = excluded.pids, status = excluded.status, restart_count = excluded.restart_count`,
		m.NodeID, m.ServiceID, m.ContainerID, m.ContainerName, m.Timestamp, m.Granularity,
		m.CPUPct, int64(m.MemBytes), int64(m.MemLimitBytes), m.MemPct, m.NetRxBps, m.NetTxBps,
		m.BlockReadBps, m.BlockWriteBps, int64(m.PIDs), m.Status, m.RestartCount,
	)
	return err
}

func (s *Store) QueryContainerMetrics(ctx context.Context, serviceID, containerID, granularity string, fromSec, toSec int64) ([]ContainerMetric, error) {
	if granularity == "" {
		granularity = "1m"
	}
	var (
		rows *sql.Rows
		err  error
	)
	if serviceID != "" {
		rows, err = s.query(ctx,
			`SELECT node_id, service_id, container_id, container_name, ts_sec, granularity,
			        cpu_pct, mem_bytes, mem_limit_bytes, mem_pct, net_rx_bps, net_tx_bps,
			        block_read_bps, block_write_bps, pids, status, restart_count
			   FROM container_metrics
			  WHERE service_id = ? AND granularity = ? AND ts_sec >= ? AND ts_sec <= ?
			  ORDER BY ts_sec ASC`, serviceID, granularity, fromSec, toSec,
		)
	} else {
		rows, err = s.query(ctx,
			`SELECT node_id, service_id, container_id, container_name, ts_sec, granularity,
			        cpu_pct, mem_bytes, mem_limit_bytes, mem_pct, net_rx_bps, net_tx_bps,
			        block_read_bps, block_write_bps, pids, status, restart_count
			   FROM container_metrics
			  WHERE container_id = ? AND granularity = ? AND ts_sec >= ? AND ts_sec <= ?
			  ORDER BY ts_sec ASC`, containerID, granularity, fromSec, toSec,
		)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]ContainerMetric, 0)
	for rows.Next() {
		var m ContainerMetric
		var mem, memLim, pids int64
		if err := rows.Scan(
			&m.NodeID, &m.ServiceID, &m.ContainerID, &m.ContainerName, &m.Timestamp, &m.Granularity,
			&m.CPUPct, &mem, &memLim, &m.MemPct, &m.NetRxBps, &m.NetTxBps,
			&m.BlockReadBps, &m.BlockWriteBps, &pids, &m.Status, &m.RestartCount,
		); err != nil {
			return nil, err
		}
		m.MemBytes = uint64(mem)
		m.MemLimitBytes = uint64(memLim)
		m.PIDs = uint64(pids)
		out = append(out, m)
	}
	return out, rows.Err()
}

// ---- Application (L7) Metrics ----

func (s *Store) InsertAppMetric(ctx context.Context, m AppMetric) error {
	if m.Granularity == "" {
		m.Granularity = "1m"
	}
	_, err := s.exec(ctx,
		`INSERT INTO app_metrics (
			service_id, domain_id, node_id, host, ts_sec, granularity,
			req_count, rps, status_2xx, status_3xx, status_4xx, status_5xx,
			latency_avg_ms, latency_p50_ms, latency_p95_ms, latency_p99_ms, bytes_in, bytes_out, active_conns
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(domain_id, granularity, ts_sec) DO UPDATE SET
			req_count = excluded.req_count, rps = excluded.rps, status_5xx = excluded.status_5xx,
			latency_p95_ms = excluded.latency_p95_ms, latency_p99_ms = excluded.latency_p99_ms`,
		m.ServiceID, m.DomainID, m.NodeID, m.Host, m.Timestamp, m.Granularity,
		m.ReqCount, m.RPS, m.Status2xx, m.Status3xx, m.Status4xx, m.Status5xx,
		m.LatencyAvgMs, m.LatencyP50Ms, m.LatencyP95Ms, m.LatencyP99Ms, m.BytesIn, m.BytesOut, m.ActiveConns,
	)
	return err
}

func (s *Store) QueryAppMetrics(ctx context.Context, serviceID, granularity string, fromSec, toSec int64) ([]AppMetric, error) {
	if granularity == "" {
		granularity = "1m"
	}
	var (
		rows *sql.Rows
		err  error
	)
	if serviceID != "" {
		rows, err = s.query(ctx,
			`SELECT service_id, domain_id, node_id, host, ts_sec, granularity,
			        req_count, rps, status_2xx, status_3xx, status_4xx, status_5xx,
			        latency_avg_ms, latency_p50_ms, latency_p95_ms, latency_p99_ms, bytes_in, bytes_out, active_conns
			   FROM app_metrics
			  WHERE service_id = ? AND granularity = ? AND ts_sec >= ? AND ts_sec <= ?
			  ORDER BY ts_sec ASC`, serviceID, granularity, fromSec, toSec,
		)
	} else {
		rows, err = s.query(ctx,
			`SELECT service_id, domain_id, node_id, host, ts_sec, granularity,
			        req_count, rps, status_2xx, status_3xx, status_4xx, status_5xx,
			        latency_avg_ms, latency_p50_ms, latency_p95_ms, latency_p99_ms, bytes_in, bytes_out, active_conns
			   FROM app_metrics
			  WHERE granularity = ? AND ts_sec >= ? AND ts_sec <= ?
			  ORDER BY ts_sec ASC`, granularity, fromSec, toSec,
		)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]AppMetric, 0)
	for rows.Next() {
		var m AppMetric
		if err := rows.Scan(
			&m.ServiceID, &m.DomainID, &m.NodeID, &m.Host, &m.Timestamp, &m.Granularity,
			&m.ReqCount, &m.RPS, &m.Status2xx, &m.Status3xx, &m.Status4xx, &m.Status5xx,
			&m.LatencyAvgMs, &m.LatencyP50Ms, &m.LatencyP95Ms, &m.LatencyP99Ms, &m.BytesIn, &m.BytesOut, &m.ActiveConns,
		); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// ---- Uptime Checks ----

func (s *Store) InsertUptimeCheck(ctx context.Context, u UptimeCheck) error {
	_, err := s.exec(ctx,
		`INSERT INTO uptime_checks (service_id, domain_id, ts_sec, ok, status_code, latency_ms, error_msg)
		 VALUES (?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(domain_id, ts_sec) DO UPDATE SET ok = excluded.ok, status_code = excluded.status_code, latency_ms = excluded.latency_ms`,
		u.ServiceID, u.DomainID, u.Timestamp, u.OK, u.StatusCode, u.LatencyMs, u.ErrorMsg,
	)
	return err
}

func (s *Store) QueryUptimeChecks(ctx context.Context, serviceID string, limit int) ([]UptimeCheck, error) {
	if limit <= 0 || limit > 200 {
		limit = 60
	}
	var (
		rows *sql.Rows
		err  error
	)
	if serviceID != "" {
		rows, err = s.query(ctx,
			`SELECT u.service_id, u.domain_id, COALESCE(d.host, ''), u.ts_sec, u.ok, u.status_code, u.latency_ms, u.error_msg
			   FROM uptime_checks u LEFT JOIN domains d ON d.id = u.domain_id
			  WHERE u.service_id = ? ORDER BY u.ts_sec DESC LIMIT ?`, serviceID, limit,
		)
	} else {
		rows, err = s.query(ctx,
			`SELECT u.service_id, u.domain_id, COALESCE(d.host, ''), u.ts_sec, u.ok, u.status_code, u.latency_ms, u.error_msg
			   FROM uptime_checks u LEFT JOIN domains d ON d.id = u.domain_id
			  ORDER BY u.ts_sec DESC LIMIT ?`, limit,
		)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]UptimeCheck, 0)
	for rows.Next() {
		var u UptimeCheck
		if err := rows.Scan(&u.ServiceID, &u.DomainID, &u.Host, &u.Timestamp, &u.OK, &u.StatusCode, &u.LatencyMs, &u.ErrorMsg); err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// RollupMetrics aggregates finer granularity metrics into coarser buckets (e.g., 1m -> 5m, 5m -> 1h).
func (s *Store) RollupMetrics(ctx context.Context, srcGran, dstGran string, bucketSec int64, lookbackSec int64) {
	now := time.Now().Unix()
	from := now - lookbackSec
	bucket := (now / bucketSec) * bucketSec

	// Host rollup
	rows, err := s.query(ctx,
		`SELECT node_id, AVG(cpu_pct), AVG(cpu_user), AVG(cpu_sys), AVG(cpu_iowait),
		        AVG(load1), AVG(load5), AVG(load15), CAST(AVG(mem_used_bytes) AS BIGINT), MAX(mem_total_bytes),
		        AVG(mem_pct), AVG(swap_pct), CAST(AVG(disk_used_bytes) AS BIGINT), MAX(disk_total_bytes),
		        AVG(disk_pct), AVG(net_rx_bps), AVG(net_tx_bps), AVG(disk_read_bps), AVG(disk_write_bps)
		   FROM host_metrics WHERE granularity = ? AND ts_sec >= ? GROUP BY node_id`,
		srcGran, from,
	)
	if err == nil {
		var list []HostMetric
		for rows.Next() {
			var m HostMetric
			var mu, mt, du, dt int64
			if err := rows.Scan(&m.NodeID, &m.CPUPct, &m.CPUUser, &m.CPUSys, &m.CPUIOWait,
				&m.Load1, &m.Load5, &m.Load15, &mu, &mt, &m.MemPct, &m.SwapPct,
				&du, &dt, &m.DiskPct, &m.NetRxBps, &m.NetTxBps, &m.DiskReadBps, &m.DiskWriteBps); err == nil {
				m.Timestamp = bucket
				m.Granularity = dstGran
				m.MemUsedBytes = uint64(mu)
				m.MemTotalBytes = uint64(mt)
				m.DiskUsedBytes = uint64(du)
				m.DiskTotalBytes = uint64(dt)
				list = append(list, m)
			}
		}
		rows.Close()
		for _, m := range list {
			_ = s.InsertHostMetric(ctx, m)
		}
	}

	// Container rollup (includes CPU, Memory, Network Rx/Tx, and Block I/O Read/Write!)
	cRows, err := s.query(ctx,
		`SELECT node_id, MAX(service_id), container_id, MAX(container_name),
		        AVG(cpu_pct), CAST(AVG(mem_bytes) AS BIGINT), MAX(mem_limit_bytes), AVG(mem_pct),
		        AVG(net_rx_bps), AVG(net_tx_bps), AVG(block_read_bps), AVG(block_write_bps),
		        CAST(AVG(pids) AS BIGINT), MAX(status), MAX(restart_count)
		   FROM container_metrics WHERE granularity = ? AND ts_sec >= ? GROUP BY node_id, container_id`,
		srcGran, from,
	)
	if err == nil {
		var list []ContainerMetric
		for cRows.Next() {
			var m ContainerMetric
			var mb, ml, pids int64
			if err := cRows.Scan(&m.NodeID, &m.ServiceID, &m.ContainerID, &m.ContainerName,
				&m.CPUPct, &mb, &ml, &m.MemPct,
				&m.NetRxBps, &m.NetTxBps, &m.BlockReadBps, &m.BlockWriteBps,
				&pids, &m.Status, &m.RestartCount); err == nil {
				m.Timestamp = bucket
				m.Granularity = dstGran
				m.MemBytes = uint64(mb)
				m.MemLimitBytes = uint64(ml)
				m.PIDs = uint64(pids)
				list = append(list, m)
			}
		}
		cRows.Close()
		for _, m := range list {
			_ = s.InsertContainerMetric(ctx, m)
		}
	}

	// App rollup
	aRows, err := s.query(ctx,
		`SELECT service_id, domain_id, node_id, MAX(host), SUM(req_count), AVG(rps),
		        SUM(status_2xx), SUM(status_3xx), SUM(status_4xx), SUM(status_5xx),
		        AVG(latency_avg_ms), AVG(latency_p50_ms), MAX(latency_p95_ms), MAX(latency_p99_ms),
		        SUM(bytes_in), SUM(bytes_out), MAX(active_conns)
		   FROM app_metrics WHERE granularity = ? AND ts_sec >= ? GROUP BY service_id, domain_id, node_id`,
		srcGran, from,
	)
	if err == nil {
		var list []AppMetric
		for aRows.Next() {
			var m AppMetric
			if err := aRows.Scan(&m.ServiceID, &m.DomainID, &m.NodeID, &m.Host, &m.ReqCount, &m.RPS,
				&m.Status2xx, &m.Status3xx, &m.Status4xx, &m.Status5xx,
				&m.LatencyAvgMs, &m.LatencyP50Ms, &m.LatencyP95Ms, &m.LatencyP99Ms,
				&m.BytesIn, &m.BytesOut, &m.ActiveConns); err == nil {
				m.Timestamp = bucket
				m.Granularity = dstGran
				list = append(list, m)
			}
		}
		aRows.Close()
		for _, m := range list {
			_ = s.InsertAppMetric(ctx, m)
		}
	}
}

func (s *Store) PruneOldMetrics(ctx context.Context, retentionDays int) {
	if retentionDays < 1 {
		retentionDays = 7
	}
	now := time.Now().Unix()
	retSec := int64(retentionDays) * 24 * 3600
	// Keep 1m up to min(2 days, retention), 5m & 1h up to configured retentionDays (default 7d)
	cut1m := now - minInt64(2*24*3600, retSec)
	cutCoarse := now - retSec

	_, _ = s.exec(ctx, `DELETE FROM host_metrics WHERE (granularity = '1m' AND ts_sec < ?) OR (granularity IN ('5m', '1h') AND ts_sec < ?)`, cut1m, cutCoarse)
	_, _ = s.exec(ctx, `DELETE FROM container_metrics WHERE (granularity = '1m' AND ts_sec < ?) OR (granularity IN ('5m', '1h') AND ts_sec < ?)`, cut1m, cutCoarse)
	_, _ = s.exec(ctx, `DELETE FROM app_metrics WHERE (granularity = '1m' AND ts_sec < ?) OR (granularity IN ('5m', '1h') AND ts_sec < ?)`, cut1m, cutCoarse)
	_, _ = s.exec(ctx, `DELETE FROM uptime_checks WHERE ts_sec < ?`, cutCoarse)
}

func minInt64(a, b int64) int64 {
	if a < b {
		return a
	}
	return b
}

// ---- Alerts ----

func (s *Store) CreateAlertRule(ctx context.Context, r *AlertRule) error {
	if r.ID == "" {
		r.ID = NewID()
	}
	if r.Operator == "" {
		r.Operator = "gt"
	}
	if r.CooldownSec <= 0 {
		r.CooldownSec = 300
	}
	if r.ChannelType == "" {
		r.ChannelType = "webhook"
	}
	r.CreatedAt = time.Now().Unix()
	urlEnc, err := s.encrypt(r.WebhookURL)
	if err != nil {
		return err
	}
	_, err = s.exec(ctx,
		`INSERT INTO alert_rules (id, name, scope, target_id, metric_type, operator, threshold, duration_sec, cooldown_sec, channel_id, channel_type, webhook_url_enc, enabled, last_fired_at, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		r.ID, r.Name, r.Scope, r.TargetID, r.MetricType, r.Operator, r.Threshold, r.DurationSec, r.CooldownSec, r.ChannelID, r.ChannelType, urlEnc, r.Enabled, r.LastFiredAt, r.CreatedAt,
	)
	return err
}

func (s *Store) ListAlertRules(ctx context.Context) ([]AlertRule, error) {
	rows, err := s.query(ctx,
		`SELECT id, name, scope, target_id, metric_type, operator, threshold, duration_sec, cooldown_sec, channel_id, channel_type, webhook_url_enc, enabled, last_fired_at, created_at
		   FROM alert_rules ORDER BY created_at DESC`,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]AlertRule, 0)
	for rows.Next() {
		var r AlertRule
		var urlEnc string
		if err := rows.Scan(&r.ID, &r.Name, &r.Scope, &r.TargetID, &r.MetricType, &r.Operator, &r.Threshold, &r.DurationSec, &r.CooldownSec, &r.ChannelID, &r.ChannelType, &urlEnc, &r.Enabled, &r.LastFiredAt, &r.CreatedAt); err != nil {
			return nil, err
		}
		r.WebhookURL = s.decrypt(urlEnc)
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) UpdateAlertRule(ctx context.Context, r *AlertRule) error {
	if r.Operator == "" {
		r.Operator = "gt"
	}
	if r.CooldownSec <= 0 {
		r.CooldownSec = 300
	}
	if r.ChannelType == "" {
		r.ChannelType = "webhook"
	}
	urlEnc, err := s.encrypt(r.WebhookURL)
	if err != nil {
		return err
	}
	_, err = s.exec(ctx,
		`UPDATE alert_rules SET name = ?, scope = ?, target_id = ?, metric_type = ?, operator = ?, threshold = ?, cooldown_sec = ?, channel_id = ?, channel_type = ?, webhook_url_enc = ?, enabled = ? WHERE id = ?`,
		r.Name, r.Scope, r.TargetID, r.MetricType, r.Operator, r.Threshold, r.CooldownSec, r.ChannelID, r.ChannelType, urlEnc, r.Enabled, r.ID,
	)
	return err
}

func (s *Store) UpdateAlertRuleEnabled(ctx context.Context, id string, enabled bool) error {
	_, err := s.exec(ctx, `UPDATE alert_rules SET enabled = ? WHERE id = ?`, enabled, id)
	return err
}

func (s *Store) MarkAlertRuleFired(ctx context.Context, id string, ts int64) error {
	_, err := s.exec(ctx, `UPDATE alert_rules SET last_fired_at = ? WHERE id = ?`, ts, id)
	return err
}

func (s *Store) DeleteAlertRule(ctx context.Context, id string) error {
	_, err := s.exec(ctx, `DELETE FROM alert_rules WHERE id = ?`, id)
	return err
}

func (s *Store) RecordAlertEvent(ctx context.Context, e *AlertEvent) error {
	if e.ID == "" {
		e.ID = NewID()
	}
	if e.CreatedAt == 0 {
		e.CreatedAt = time.Now().Unix()
	}
	_, err := s.exec(ctx,
		`INSERT INTO alert_events (id, rule_id, rule_name, scope, target_id, severity, state, message, value, created_at, resolved_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		e.ID, e.RuleID, e.RuleName, e.Scope, e.TargetID, e.Severity, e.State, e.Message, e.Value, e.CreatedAt, e.ResolvedAt,
	)
	return err
}

func (s *Store) ListAlertEvents(ctx context.Context, limit int) ([]AlertEvent, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := s.query(ctx,
		`SELECT id, rule_id, rule_name, scope, target_id, severity, state, message, value, created_at, resolved_at
		   FROM alert_events ORDER BY created_at DESC LIMIT ?`, limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]AlertEvent, 0)
	for rows.Next() {
		var e AlertEvent
		if err := rows.Scan(&e.ID, &e.RuleID, &e.RuleName, &e.Scope, &e.TargetID, &e.Severity, &e.State, &e.Message, &e.Value, &e.CreatedAt, &e.ResolvedAt); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}
