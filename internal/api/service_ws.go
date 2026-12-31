package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"time"

	"github.com/coder/websocket"
	"github.com/go-chi/chi/v5"

	"github.com/tinypass/tinypass/internal/auth"
	"github.com/tinypass/tinypass/internal/docker"
	"github.com/tinypass/tinypass/internal/monitor"
	"github.com/tinypass/tinypass/internal/store"
)

type serviceTasksPayload struct {
	SwarmServiceName   string             `json:"swarm_service_name"`
	InternalDNSAliases []string           `json:"internal_dns_aliases"`
	Replicas           int                `json:"replicas"`
	Tasks              []docker.SwarmTask `json:"tasks"`
	TaskLogsSupported  bool               `json:"task_logs_supported"`
}

type serviceWSMsg struct {
	Type            string                 `json:"type"` // snapshot | service | deployments | tasks | metrics | pong
	Service         *store.Service         `json:"service,omitempty"`
	Deployments     []store.Deployment     `json:"deployments,omitempty"`
	TasksData       *serviceTasksPayload   `json:"tasks_data,omitempty"`
	ContainerMetric *store.ContainerMetric `json:"container_metric,omitempty"`
	AppMetric       *store.AppMetric       `json:"app_metric,omitempty"`
}

func aggregateServiceContainerMetrics(list []store.ContainerMetric, serviceID string) *store.ContainerMetric {
	var matching []store.ContainerMetric
	for _, c := range list {
		if c.ServiceID == serviceID {
			matching = append(matching, c)
		}
	}
	if len(matching) == 0 {
		return nil
	}
	var running []store.ContainerMetric
	for _, c := range matching {
		if c.Status == "running" {
			running = append(running, c)
		}
	}
	chosen := matching
	if len(running) > 0 {
		chosen = running
	}
	if len(chosen) == 1 {
		cp := chosen[0]
		return &cp
	}
	base := chosen[0]
	var cpu, netRx, netTx, blkR, blkW float64
	var mem, memLimit, pids uint64
	var restarts int
	for _, c := range chosen {
		cpu += c.CPUPct
		mem += c.MemBytes
		memLimit += c.MemLimitBytes
		netRx += c.NetRxBps
		netTx += c.NetTxBps
		blkR += c.BlockReadBps
		blkW += c.BlockWriteBps
		pids += c.PIDs
		restarts += c.RestartCount
	}
	base.CPUPct = math.Round(cpu*100) / 100
	base.MemBytes = mem
	base.MemLimitBytes = memLimit
	if memLimit > 0 {
		base.MemPct = math.Round((float64(mem)/float64(memLimit))*10000) / 100
	}
	base.NetRxBps = math.Round(netRx*100) / 100
	base.NetTxBps = math.Round(netTx*100) / 100
	base.BlockReadBps = math.Round(blkR*100) / 100
	base.BlockWriteBps = math.Round(blkW*100) / 100
	base.PIDs = pids
	base.RestartCount = restarts
	return &base
}

func extractServiceAppMetric(snap monitor.LiveSnapshot, serviceID string) *store.AppMetric {
	for _, am := range snap.Apps {
		if am.ServiceID == serviceID {
			cp := am
			return &cp
		}
	}
	return nil
}

func (s *Server) buildServiceTasksPayload(ctx context.Context, sv *store.Service) *serviceTasksPayload {
	tCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	tasks, err := s.hub.ListServiceTasks(tCtx, sv)
	if err != nil || tasks == nil {
		tasks = []docker.SwarmTask{}
	}
	s.populateTaskDetails(sv, tasks)
	if sv.Status == "error" && sv.Type != "compose" {
		for _, t := range tasks {
			if t.DesiredState == "running" && t.State == "running" && t.ContainerID != "" {
				if uerr := s.store.UpdateServiceRuntime(ctx, sv.ID, "running", sv.ContainerID, ""); uerr == nil {
					sv.Status = "running"
					go func(nodeID string) {
						sCtx, sCancel := context.WithTimeout(context.Background(), 8*time.Second)
						defer sCancel()
						_ = s.hub.SyncNodeRoutes(sCtx, nodeID)
					}(sv.NodeID)
				}
				break
			}
		}
	}
	return &serviceTasksPayload{
		SwarmServiceName:   docker.ContainerNameForService(sv),
		InternalDNSAliases: docker.InternalDNSAliasesForService(sv),
		Replicas:           sv.Replicas,
		Tasks:              tasks,
		TaskLogsSupported:  s.hub.SupportsTaskLogs(sv.NodeID),
	}
}

func (s *Server) loadServiceForLiveWS(ctx context.Context, serviceID string) (*store.Service, error) {
	sv, err := s.store.GetServiceByID(ctx, serviceID)
	if err != nil {
		return nil, err
	}
	domains, _ := s.store.ListDomainsByService(ctx, sv.ID)
	sv.Domains = domains
	sv.GitToken = ""
	sv.GitSSHKey = ""
	return sv, nil
}

// handleServiceLiveWS upgrades to a real-time WebSocket stream pushing live service state,
// Swarm replica tasks, deployment history, and container/app metrics without client polling.
func (s *Server) handleServiceLiveWS(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFromContext(r.Context())
	serviceID := chi.URLParam(r, "id")
	sv, err := s.loadServiceForLiveWS(r.Context(), serviceID)
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "service not found")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !s.auth.CanReadProject(r.Context(), u, sv.ProjectID) {
		writeErr(w, http.StatusForbidden, "forbidden")
		return
	}

	wsConn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		InsecureSkipVerify: true,
	})
	if err != nil {
		return
	}
	defer wsConn.Close(websocket.StatusNormalClosure, "")

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()

	refreshCh := make(chan struct{}, 2)
	pongCh := make(chan struct{}, 2)

	// Read client commands (refresh / ping) and detect client disconnect immediately.
	go func() {
		defer cancel()
		for {
			_, data, rerr := wsConn.Read(ctx)
			if rerr != nil {
				return
			}
			var cmd struct {
				Type string `json:"type"`
			}
			if json.Unmarshal(data, &cmd) != nil {
				continue
			}
			switch cmd.Type {
			case "refresh":
				select {
				case refreshCh <- struct{}{}:
				default:
				}
			case "ping":
				select {
				case pongCh <- struct{}{}:
				default:
				}
			}
		}
	}()

	writeMsg := func(msg serviceWSMsg) error {
		raw, merr := json.Marshal(msg)
		if merr != nil {
			return merr
		}
		wCtx, wCancel := context.WithTimeout(ctx, 8*time.Second)
		defer wCancel()
		return wsConn.Write(wCtx, websocket.MessageText, raw)
	}

	// Subscribe to real-time monitoring snapshots before sending the initial snapshot.
	var monCh chan monitor.LiveSnapshot
	if s.monitor != nil {
		var unsub func()
		monCh, unsub = s.monitor.Subscribe()
		defer unsub()
	}

	var lastSvcJSON, lastDepsJSON, lastTasksJSON []byte
	sendSnapshot := func() error {
		curSvc, serr := s.loadServiceForLiveWS(ctx, serviceID)
		if serr != nil {
			return serr
		}
		deps, _ := s.store.ListDeployments(ctx, serviceID, 30)
		if deps == nil {
			deps = []store.Deployment{}
		}
		tasksData := s.buildServiceTasksPayload(ctx, curSvc)
		var cm *store.ContainerMetric
		var am *store.AppMetric
		if s.monitor != nil {
			snap := s.monitor.Snapshot()
			cm = aggregateServiceContainerMetrics(snap.Containers, serviceID)
			am = extractServiceAppMetric(snap, serviceID)
		}
		lastSvcJSON, _ = json.Marshal(curSvc)
		lastDepsJSON, _ = json.Marshal(deps)
		lastTasksJSON, _ = json.Marshal(tasksData)
		return writeMsg(serviceWSMsg{
			Type:            "snapshot",
			Service:         curSvc,
			Deployments:     deps,
			TasksData:       tasksData,
			ContainerMetric: cm,
			AppMetric:       am,
		})
	}

	if err := sendSnapshot(); err != nil {
		return
	}

	stateTicker := time.NewTicker(2 * time.Second)
	pingTicker := time.NewTicker(20 * time.Second)
	defer stateTicker.Stop()
	defer pingTicker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-pongCh:
			if writeMsg(serviceWSMsg{Type: "pong"}) != nil {
				return
			}
		case <-refreshCh:
			if sendSnapshot() != nil {
				return
			}
		case snap, ok := <-monCh:
			if !ok {
				monCh = nil
				continue
			}
			cm := aggregateServiceContainerMetrics(snap.Containers, serviceID)
			am := extractServiceAppMetric(snap, serviceID)
			if cm != nil || am != nil {
				if writeMsg(serviceWSMsg{
					Type:            "metrics",
					ContainerMetric: cm,
					AppMetric:       am,
				}) != nil {
					return
				}
			}
		case <-stateTicker.C:
			curSvc, serr := s.loadServiceForLiveWS(ctx, serviceID)
			if serr != nil {
				if errors.Is(serr, store.ErrNotFound) {
					return
				}
				continue
			}
			tasksData := s.buildServiceTasksPayload(ctx, curSvc)
			deps, _ := s.store.ListDeployments(ctx, serviceID, 30)
			if deps == nil {
				deps = []store.Deployment{}
			}

			if raw, _ := json.Marshal(curSvc); !bytes.Equal(raw, lastSvcJSON) {
				lastSvcJSON = raw
				if writeMsg(serviceWSMsg{Type: "service", Service: curSvc}) != nil {
					return
				}
			}
			if raw, _ := json.Marshal(deps); !bytes.Equal(raw, lastDepsJSON) {
				lastDepsJSON = raw
				if writeMsg(serviceWSMsg{Type: "deployments", Deployments: deps}) != nil {
					return
				}
			}
			if raw, _ := json.Marshal(tasksData); !bytes.Equal(raw, lastTasksJSON) {
				lastTasksJSON = raw
				if writeMsg(serviceWSMsg{Type: "tasks", TasksData: tasksData}) != nil {
					return
				}
			}
		case <-pingTicker.C:
			pCtx, pCancel := context.WithTimeout(ctx, 5*time.Second)
			perr := wsConn.Ping(pCtx)
			pCancel()
			if perr != nil {
				return
			}
		}
	}
}
