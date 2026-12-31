package hub

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestDeploymentPhaseOnlyTrustedOwnerTypedEvent(t *testing.T) {
	owner := &agentConn{nodeID: "owner"}
	other := &agentConn{nodeID: "other"}
	stale := &agentConn{nodeID: "owner"}
	var phases, logs []string
	h := &Hub{
		agents:    map[string]*agentConn{"owner": owner, "other": other},
		phaseSink: map[string]*deploymentPhaseSink{"d": {nodeID: "owner", agent: owner, callback: func(s string) { phases = append(phases, s) }}},
		logSink:   map[string]func(string){"d": func(s string) { logs = append(logs, s) }},
	}
	send := func(ac *agentConn, p DeployLogPayload) {
		data, _ := json.Marshal(p)
		h.handleAgentMessage(ac, Envelope{Type: MsgDeployLog, Payload: data})
	}
	send(owner, DeployLogPayload{DeploymentID: "d", Line: "phase=healthcheck"})
	send(other, DeployLogPayload{DeploymentID: "d", Phase: "healthcheck"})
	send(stale, DeployLogPayload{DeploymentID: "d", Phase: "healthcheck"})
	send(owner, DeployLogPayload{DeploymentID: "d", Phase: "arbitrary"})
	send(owner, DeployLogPayload{DeploymentID: "d", Phase: "prepare"})
	send(owner, DeployLogPayload{DeploymentID: "d", Phase: "build"})
	send(owner, DeployLogPayload{DeploymentID: "d", Phase: "prepare"})
	send(owner, DeployLogPayload{DeploymentID: "d", Phase: "deploy"})
	send(owner, DeployLogPayload{DeploymentID: "d", Phase: "healthcheck"})
	if !reflect.DeepEqual(phases, []string{"prepare", "build", "deploy", "healthcheck"}) {
		t.Fatalf("bad phases: %v", phases)
	}
	if !reflect.DeepEqual(logs, []string{"phase=healthcheck"}) {
		t.Fatalf("bad logs: %v", logs)
	}
}
