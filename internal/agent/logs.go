package agent

import (
	"context"
	"encoding/json"
	"time"

	"github.com/tinypass/tinypass/internal/docker"
	"github.com/tinypass/tinypass/internal/hub"
)

func (r *Runner) followLogs(ctx context.Context, req hub.Envelope, send func(hub.Envelope) error) {
	sendBatch := func(batch hub.LogBatchPayload) error {
		raw, err := json.Marshal(batch)
		if err != nil {
			return err
		}
		return send(hub.Envelope{Type: hub.MsgLogBatch, RequestID: req.RequestID, Payload: raw})
	}
	var p hub.FetchLogsPayload
	if err := json.Unmarshal(req.Payload, &p); err != nil {
		_ = sendBatch(hub.LogBatchPayload{Done: true, Error: err.Error()})
		return
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	entries := make(chan docker.LogEntry, 16)
	var streamErr error
	go func() {
		defer close(entries)
		streamErr = r.exec.StreamRuntimeLogs(ctx, &p.Service, p.TaskID, p.Tail, true, func(entry docker.LogEntry) {
			select {
			case entries <- entry:
			case <-ctx.Done():
			}
		})
	}()

	// Bound both latency and frame size on the shared Agent WebSocket.
	ticker := time.NewTicker(80 * time.Millisecond)
	defer ticker.Stop()
	var batch hub.LogBatchPayload
	size := 0
	for {
		select {
		case <-ctx.Done():
			return
		case entry, ok := <-entries:
			if !ok {
				if ctx.Err() == nil {
					batch.Done = true
					if streamErr != nil {
						batch.Error = streamErr.Error()
					}
					_ = sendBatch(batch)
				}
				return
			}
			batch.Entries = append(batch.Entries, entry)
			size += len(entry.Line)
			if size < 64*1024 && len(batch.Entries) < 128 {
				continue
			}
		case <-ticker.C:
			if len(batch.Entries) == 0 {
				continue
			}
		}
		if sendBatch(batch) != nil {
			return
		}
		batch = hub.LogBatchPayload{}
		size = 0
	}
}
