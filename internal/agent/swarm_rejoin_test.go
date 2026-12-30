package agent

import (
	"strings"
	"testing"

	"github.com/tinypass/tinypass/internal/docker"
)

func TestBuildSwarmRejoinScript(t *testing.T) {
	script, err := buildSwarmRejoinScript(docker.SwarmActionRequest{
		Action:        "rejoin",
		JoinToken:     "SWMTKN-1-abc123",
		RemoteAddrs:   []string{"10.200.0.1:2377"},
		AdvertiseAddr: "10.200.0.2",
		DataPathAddr:  "10.200.0.2",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	for _, want := range []string{
		"docker swarm leave --force",
		"docker swarm join",
		"--token 'SWMTKN-1-abc123'",
		"--listen-addr '0.0.0.0:2377'",
		"--advertise-addr '10.200.0.2'",
		"--data-path-addr '10.200.0.2'",
		"'10.200.0.1:2377'",
		"for i in 1 2 3; do",
	} {
		if !strings.Contains(script, want) {
			t.Fatalf("expected script to contain %q, got:\n%s", want, script)
		}
	}

	if _, err := buildSwarmRejoinScript(docker.SwarmActionRequest{Action: "rejoin"}); err == nil {
		t.Fatal("expected error when join_token/remote_addrs are missing")
	}
}
