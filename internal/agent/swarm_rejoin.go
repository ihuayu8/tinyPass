package agent

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/tinypass/tinypass/internal/docker"
)

// autoInitSwarmIfNeeded automatically initializes Docker Swarm on first Agent startup
// using either the host's public IPv4 ("public") or host LAN/VPC private IPv4 ("private")
// when TINYPASS_SWARM_MODE is configured and this node is not yet in any Swarm.
func (r *Runner) autoInitSwarmIfNeeded(ctx context.Context, mode string) {
	mode = strings.ToLower(strings.TrimSpace(mode))
	if mode != "public" && mode != "private" {
		return
	}
	client := r.exec.Client()
	info, err := client.InspectSwarmCluster(ctx)
	if err != nil {
		r.logger.Warn("auto-init swarm inspect failed", "mode", mode, "err", err)
		return
	}
	if strings.EqualFold(info.LocalNodeState, "active") {
		return
	}

	sysInfo, pubIP, dockerAvail := r.collector.CollectSystemInfo(ctx)
	if !dockerAvail {
		return
	}

	var adv string
	if mode == "public" {
		adv = strings.TrimSpace(sysInfo.PublicIP)
		if adv == "" {
			adv = strings.TrimSpace(pubIP)
		}
	} else {
		adv = strings.TrimSpace(sysInfo.PrivateIP)
	}
	if adv == "" {
		r.logger.Warn("auto-init swarm skipped: could not detect target advertise IP", "mode", mode)
		return
	}
	if err := client.InitSwarmWithOptions(ctx, adv, "0.0.0.0:2377", false); err != nil {
		r.logger.Warn("auto-init swarm failed", "mode", mode, "advertise_addr", adv, "err", err)
		return
	}
	r.logger.Info("auto-initialized Docker Swarm cluster", "mode", mode, "advertise_addr", adv)
}

// buildSwarmRejoinScript builds a POSIX shell script executed by a short-lived standalone
// helper container so even a Swarm-managed tinypass-node-agent can atomically leave the old
// Swarm (which kills tinypass-node-agent itself) and immediately join the rebuilt Swarm.
func buildSwarmRejoinScript(req docker.SwarmActionRequest) (string, error) {
	token := strings.TrimSpace(req.JoinToken)
	if token == "" {
		return "", errors.New("join_token is required for swarm rejoin")
	}
	var remote string
	for _, a := range req.RemoteAddrs {
		if s := strings.TrimSpace(a); s != "" {
			remote = s
			break
		}
	}
	if remote == "" {
		return "", errors.New("remote_addr is required for swarm rejoin")
	}
	listen := strings.TrimSpace(req.ListenAddr)
	if listen == "" {
		listen = "0.0.0.0:2377"
	}
	args := []string{
		"docker", "swarm", "join",
		"--token", shQuote(token),
		"--listen-addr", shQuote(listen),
	}
	if adv := strings.TrimSpace(req.AdvertiseAddr); adv != "" {
		args = append(args, "--advertise-addr", shQuote(adv))
	}
	if dp := strings.TrimSpace(req.DataPathAddr); dp != "" {
		args = append(args, "--data-path-addr", shQuote(dp))
	}
	args = append(args, shQuote(remote))
	joinCmd := strings.Join(args, " ")

	return strings.Join([]string{
		"sleep 1",
		"docker swarm leave --force >/dev/null 2>&1 || true",
		"sleep 1",
		"for i in 1 2 3; do",
		"  " + joinCmd + " && exit 0",
		"  sleep 2",
		"done",
		"exit 1",
	}, "\n"), nil
}

// rejoinSwarmViaHelper launches an ephemeral standalone container mounting /var/run/docker.sock
// to leave the old Swarm and join the new Swarm after the RPC response has been flushed.
func (r *Runner) rejoinSwarmViaHelper(ctx context.Context, req docker.SwarmActionRequest) error {
	script, err := buildSwarmRejoinScript(req)
	if err != nil {
		return err
	}
	client := r.exec.Client()
	helperImage := strings.TrimSpace(r.cfg.AgentImage)
	if self, serr := client.InspectSelfContainer(ctx); serr == nil && self != nil && strings.TrimSpace(self.Config.Image) != "" {
		helperImage = strings.TrimSpace(self.Config.Image)
	}
	if helperImage == "" {
		helperImage = "huayu8/tinypass:latest"
	}
	socket := r.cfg.DockerSocket
	if socket == "" {
		socket = "/var/run/docker.sock"
	}
	helperName := fmt.Sprintf("tinypass-swarm-rejoin-%d", time.Now().UnixNano())
	_, err = client.CreateAndStartContainer(ctx, docker.RunSpec{
		Name:          helperName,
		Image:         helperImage,
		Entrypoint:    []string{"/bin/sh"},
		Cmd:           []string{"-c", script},
		Binds:         []string{socket + ":/var/run/docker.sock"},
		RestartPolicy: "no",
		AutoRemove:    true,
	})
	if err != nil {
		return fmt.Errorf("start swarm rejoin helper container: %w", err)
	}
	return nil
}
