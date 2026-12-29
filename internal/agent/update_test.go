package agent

import (
	"strings"
	"testing"

	"github.com/tinypass/tinypass/internal/docker"
)

func TestBuildRecreateScriptPreservesConfig(t *testing.T) {
	var insp docker.ContainerFullInspect
	insp.ID = "0123456789abcdef0123456789abcdef"
	insp.Name = "/tinypass-agent"
	insp.Config.Image = "huayu8/tinypass:old"
	insp.Config.Env = []string{"TINYPASS_MODE=agent", "TINYPASS_NODE_TOKEN=abc'def"}
	insp.Config.Labels = map[string]string{"com.example.role": "agent"}
	insp.HostConfig.RestartPolicy.Name = "unless-stopped"
	insp.HostConfig.NetworkMode = "tinypass-net"
	insp.HostConfig.PortBindings = map[string][]struct {
		HostIP   string `json:"HostIp"`
		HostPort string `json:"HostPort"`
	}{
		"80/tcp":  {{HostPort: "80"}},
		"443/tcp": {{HostIP: "0.0.0.0", HostPort: "443"}},
	}
	insp.Mounts = append(insp.Mounts, struct {
		Type        string `json:"Type"`
		Name        string `json:"Name"`
		Source      string `json:"Source"`
		Destination string `json:"Destination"`
		RW          bool   `json:"RW"`
	}{Type: "bind", Source: "/var/run/docker.sock", Destination: "/var/run/docker.sock", RW: true})
	insp.NetworkSettings.Networks = map[string]struct {
		Aliases []string `json:"Aliases"`
	}{
		"tinypass-net": {Aliases: []string{"tinypass-agent", "0123456789ab"}},
	}

	script := buildRecreateScript(&insp, "tinypass-agent", "huayu8/tinypass:latest", "huayu8/tinypass:old")

	if !strings.Contains(script, "docker rm -f 'tinypass-agent'") {
		t.Fatalf("missing rm command: %s", script)
	}
	if !strings.Contains(script, "'-p' '80:80'") || !strings.Contains(script, "'-p' '443:443'") {
		t.Fatalf("missing published ports: %s", script)
	}
	if !strings.Contains(script, "'-v' '/var/run/docker.sock:/var/run/docker.sock'") {
		t.Fatalf("missing bind mount: %s", script)
	}
	if !strings.Contains(script, "'TINYPASS_NODE_TOKEN=abc'\"'\"'def'") {
		t.Fatalf("env value was not safely single-quoted: %s", script)
	}
	if !strings.Contains(script, "'--network' 'tinypass-net'") {
		t.Fatalf("missing network: %s", script)
	}
	if strings.Contains(script, "'--network-alias' '0123456789ab'") {
		t.Fatalf("container short id should not be kept as alias: %s", script)
	}
	if !strings.Contains(script, "'--label' 'com.example.role=agent'") {
		t.Fatalf("missing label: %s", script)
	}
	if !strings.Contains(script, "'--restart' 'unless-stopped'") {
		t.Fatalf("missing restart policy: %s", script)
	}
	if !strings.Contains(script, "docker run -d") || !strings.Contains(script, "'huayu8/tinypass:latest'") {
		t.Fatalf("missing new image run: %s", script)
	}
	if !strings.Contains(script, "'huayu8/tinypass:old'") {
		t.Fatalf("missing fallback old image run: %s", script)
	}
}
