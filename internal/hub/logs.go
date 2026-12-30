package hub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/tinypass/tinypass/internal/docker"
	"github.com/tinypass/tinypass/internal/store"
)

type logSubscription struct {
	batches chan LogBatchPayload
	failed  chan error
}

func (ac *agentConn) receiveLogBatch(env Envelope) {
	v, ok := ac.logStreams.Load(env.RequestID)
	if !ok {
		return
	}
	sub := v.(*logSubscription)
	var batch LogBatchPayload
	err := json.Unmarshal(env.Payload, &batch)
	if err == nil {
		select {
		case sub.batches <- batch:
			return
		default:
			// Don't let one slow browser block all Agent traffic.
			err = errors.New("log stream buffer full")
		}
	}
	select {
	case sub.failed <- err:
	default:
	}
}

func (h *Hub) SupportsTaskLogs(nodeID string) bool {
	if nodeID == "" || nodeID == h.localNodeID {
		return true
	}
	h.mu.RLock()
	ac := h.agents[nodeID]
	h.mu.RUnlock()
	return ac != nil && ac.advertisesCapabilities() && ac.checkCommandSupport(MsgFollowLogs) == nil
}

func (h *Hub) FollowServiceLogs(ctx context.Context, svc *store.Service, taskID string, tail int, emit func(docker.LogEntry)) error {
	if svc.NodeID == "" || svc.NodeID == h.localNodeID {
		return h.localExec.StreamRuntimeLogs(ctx, svc, taskID, tail, true, emit)
	}
	h.mu.RLock()
	ac := h.agents[svc.NodeID]
	h.mu.RUnlock()
	if ac == nil {
		return fmt.Errorf("remote node %s is offline", svc.NodeID)
	}
	if !ac.advertisesCapabilities() || ac.checkCommandSupport(MsgFollowLogs) != nil {
		if taskID != "" {
			return ac.unsupportedErr(MsgFollowLogs)
		}
		return h.pollServiceLogs(ctx, svc, tail, emit)
	}
	payload, err := json.Marshal(FetchLogsPayload{Service: *svc, TaskID: taskID, Tail: tail})
	if err != nil {
		return err
	}
	id := store.NewID()
	sub := &logSubscription{batches: make(chan LogBatchPayload, 32), failed: make(chan error, 1)}
	ac.logStreams.Store(id, sub)
	defer ac.logStreams.Delete(id)
	if err := ac.send(ctx, Envelope{Type: MsgFollowLogs, RequestID: id, Payload: payload}); err != nil {
		return err
	}
	defer func() {
		stopCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = ac.send(stopCtx, Envelope{Type: MsgStopLogs, RequestID: id})
	}()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ac.closed:
			return fmt.Errorf("remote node %s disconnected", ac.displayName())
		case err := <-sub.failed:
			return err
		case batch := <-sub.batches:
			for _, entry := range batch.Entries {
				emit(entry)
			}
			if batch.Error != "" {
				return errors.New(batch.Error)
			}
			if batch.Done {
				return nil
			}
		}
	}
}

// Older Agents can only return the tail. Keep a single SSE session open,
// forwarding the part after the overlap without collapsing repeated messages.
func (h *Hub) pollServiceLogs(ctx context.Context, svc *store.Service, tail int, emit func(docker.LogEntry)) error {
	var previous []string
	for {
		fetchCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
		var lines []string
		err := h.StreamServiceLogs(fetchCtx, svc, tail, false, func(line string) {
			lines = append(lines, line)
		})
		cancel()
		if err != nil {
			return err
		}
		for _, line := range newLogLines(previous, lines) {
			emit(docker.LogEntry{Line: line})
		}
		previous = lines
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
}

func newLogLines(previous, current []string) []string {
	for overlap := min(len(previous), len(current)); overlap > 0; overlap-- {
		if slices.Equal(previous[len(previous)-overlap:], current[:overlap]) {
			return current[overlap:]
		}
	}
	return current
}
