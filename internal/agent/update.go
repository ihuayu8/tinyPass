package agent

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/tinypass/tinypass/internal/docker"
)

// updateSelf pulls the target image and launches a short-lived helper container
// (with the Docker socket mounted) that removes the current agent container and
// recreates it with the exact same configuration but the new image. The old
// image is kept as a fallback if creating the new container fails.
func (r *Runner) updateSelf(ctx context.Context, image string, logf func(string)) error {
	image = strings.TrimSpace(image)
	if image == "" {
		return errors.New("target agent image is empty")
	}
	hostname, err := os.Hostname()
	if err != nil || hostname == "" {
		return errors.New("cannot determine local container id")
	}
	client := r.exec.Client()
	inspect, err := client.InspectContainerFull(ctx, hostname)
	if err != nil {
		return fmt.Errorf("inspect current agent container: %w", err)
	}
	oldImage := inspect.Config.Image
	name := strings.TrimPrefix(inspect.Name, "/")
	if name == "" {
		return errors.New("cannot determine current container name")
	}

	if logf != nil {
		logf("Pulling image " + image + " ...")
	}
	if err := client.PullImage(ctx, image, logf); err != nil {
		return fmt.Errorf("pull image %s: %w", image, err)
	}

	script := buildRecreateScript(inspect, name, image, oldImage)
	updaterName := fmt.Sprintf("tinypass-agent-updater-%d", time.Now().Unix())
	socket := r.cfg.DockerSocket
	if socket == "" {
		socket = "/var/run/docker.sock"
	}
	_, err = client.CreateAndStartContainer(ctx, docker.RunSpec{
		Name:          updaterName,
		Image:         image,
		Entrypoint:    []string{"/bin/sh"},
		Cmd:           []string{"-c", script},
		Binds:         []string{socket + ":/var/run/docker.sock"},
		RestartPolicy: "no",
		AutoRemove:    true,
	})
	if err != nil {
		return fmt.Errorf("start updater container: %w", err)
	}
	if logf != nil {
		logf("Updater started. Container will be recreated with " + image + " in a few seconds.")
	}
	return nil
}

func shQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'"'"'`) + "'"
}

func quoteArgs(args []string) string {
	parts := make([]string, 0, len(args))
	for _, a := range args {
		parts = append(parts, shQuote(a))
	}
	return strings.Join(parts, " ")
}

// buildRecreateScript constructs a POSIX shell script that recreates the agent
// container using the same env/ports/mounts/labels/network but a new image.
func buildRecreateScript(inspect *docker.ContainerFullInspect, name, newImage, oldImage string) string {
	flags := []string{"--name", name}

	if rp := inspect.HostConfig.RestartPolicy; rp.Name != "" && rp.Name != "no" {
		policy := rp.Name
		if rp.Name == "on-failure" && rp.MaximumRetryCount > 0 {
			policy += ":" + strconv.Itoa(rp.MaximumRetryCount)
		}
		flags = append(flags, "--restart", policy)
	}
	if inspect.Config.User != "" {
		flags = append(flags, "--user", inspect.Config.User)
	}
	for _, env := range inspect.Config.Env {
		if env == "" {
			continue
		}
		flags = append(flags, "-e", env)
	}

	// Ports
	portKeys := make([]string, 0, len(inspect.HostConfig.PortBindings))
	for k := range inspect.HostConfig.PortBindings {
		portKeys = append(portKeys, k)
	}
	sort.Strings(portKeys)
	for _, key := range portKeys {
		containerPort, proto := key, "tcp"
		if idx := strings.Index(key, "/"); idx >= 0 {
			containerPort = key[:idx]
			proto = key[idx+1:]
		}
		for _, binding := range inspect.HostConfig.PortBindings[key] {
			var pub string
			hostIP := binding.HostIP
			if hostIP == "0.0.0.0" || hostIP == "::" {
				hostIP = ""
			}
			switch {
			case binding.HostPort != "" && hostIP != "":
				pub = hostIP + ":" + binding.HostPort + ":" + containerPort
			case binding.HostPort != "":
				pub = binding.HostPort + ":" + containerPort
			default:
				pub = containerPort
			}
			if proto != "" && proto != "tcp" {
				pub += "/" + proto
			}
			flags = append(flags, "-p", pub)
		}
	}

	// Mounts (bind mounts and named volumes)
	if len(inspect.Mounts) > 0 {
		for _, m := range inspect.Mounts {
			switch m.Type {
			case "tmpfs":
				flags = append(flags, "--tmpfs", m.Destination)
				continue
			case "volume":
				src := m.Name
				if src == "" {
					src = m.Source
				}
				vol := src + ":" + m.Destination
				if !m.RW {
					vol += ":ro"
				}
				flags = append(flags, "-v", vol)
			default:
				if m.Source == "" || m.Destination == "" {
					continue
				}
				vol := m.Source + ":" + m.Destination
				if !m.RW {
					vol += ":ro"
				}
				flags = append(flags, "-v", vol)
			}
		}
	} else {
		for _, b := range inspect.HostConfig.Binds {
			flags = append(flags, "-v", b)
		}
	}

	// Labels
	labelKeys := make([]string, 0, len(inspect.Config.Labels))
	for k := range inspect.Config.Labels {
		labelKeys = append(labelKeys, k)
	}
	sort.Strings(labelKeys)
	for _, k := range labelKeys {
		flags = append(flags, "--label", k+"="+inspect.Config.Labels[k])
	}

	// Network and aliases
	mode := inspect.HostConfig.NetworkMode
	if mode != "" && mode != "default" && mode != "bridge" {
		flags = append(flags, "--network", mode)
		if netCfg, ok := inspect.NetworkSettings.Networks[mode]; ok {
			shortID := inspect.ID
			if len(shortID) > 12 {
				shortID = shortID[:12]
			}
			for _, alias := range netCfg.Aliases {
				if alias == "" || alias == inspect.ID || alias == shortID {
					continue
				}
				flags = append(flags, "--network-alias", alias)
			}
		}
	}
	for _, host := range inspect.HostConfig.ExtraHosts {
		if host != "" {
			flags = append(flags, "--add-host", host)
		}
	}
	if inspect.HostConfig.Privileged {
		flags = append(flags, "--privileged")
	}
	for _, capAdd := range inspect.HostConfig.CapAdd {
		if capAdd != "" {
			flags = append(flags, "--cap-add", capAdd)
		}
	}
	for _, opt := range inspect.HostConfig.SecurityOpt {
		if opt != "" {
			flags = append(flags, "--security-opt", opt)
		}
	}
	if inspect.HostConfig.Memory > 0 {
		flags = append(flags, "--memory", strconv.FormatInt(inspect.HostConfig.Memory, 10))
	}
	if inspect.HostConfig.NanoCpus > 0 {
		flags = append(flags, "--cpus", fmt.Sprintf("%.3f", float64(inspect.HostConfig.NanoCpus)/1e9))
	}

	args := quoteArgs(flags)
	newCmd := "docker run -d " + args + " " + shQuote(newImage)
	oldCmd := "docker run -d " + args + " " + shQuote(oldImage)

	// Collect any extra user-attached networks (e.g. Swarm overlay networks attached at runtime)
	var extraNets []string
	for netName := range inspect.NetworkSettings.Networks {
		if netName == "" || netName == mode || netName == "bridge" || netName == "default" || netName == "host" || netName == "none" || netName == "ingress" || netName == "docker_gwbridge" {
			continue
		}
		extraNets = append(extraNets, netName)
	}
	sort.Strings(extraNets)

	var b strings.Builder
	b.WriteString("set -e\n")
	b.WriteString("sleep 3\n")
	b.WriteString("docker rm -f " + shQuote(name) + " >/dev/null 2>&1 || true\n")
	b.WriteString("if ! " + newCmd + " >/dev/null 2>&1; then\n")
	b.WriteString("  " + oldCmd + " >/dev/null 2>&1 || true\n")
	b.WriteString("fi\n")
	for _, netName := range extraNets {
		b.WriteString("docker network connect " + shQuote(netName) + " " + shQuote(name) + " >/dev/null 2>&1 || true\n")
	}
	return b.String()
}
