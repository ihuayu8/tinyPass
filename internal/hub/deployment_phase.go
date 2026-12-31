package hub

type deploymentPhaseSink struct {
	nodeID   string
	agent    *agentConn
	callback func(string)
	rank     int
}

func phaseRank(phase string) int {
	switch phase {
	case "prepare":
		return 1
	case "build":
		return 2
	case "deploy":
		return 3
	case "healthcheck":
		return 4
	}
	return 0
}
func (h *Hub) consumeDeploymentPhase(ac *agentConn, p DeployLogPayload) {
	rank := phaseRank(p.Phase)
	if ac == nil || rank == 0 {
		return
	}
	h.mu.Lock()
	sink := h.phaseSink[p.DeploymentID]
	if sink == nil || sink.nodeID != ac.nodeID || sink.agent != ac || h.agents[ac.nodeID] != ac || rank <= sink.rank {
		h.mu.Unlock()
		return
	}
	sink.rank = rank
	cb := sink.callback
	h.mu.Unlock()
	if cb != nil {
		cb(p.Phase)
	}
}
