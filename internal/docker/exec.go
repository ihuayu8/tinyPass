package docker

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"

	"github.com/tinypass/tinypass/internal/store"
)

// PTYSession wraps a hijacked Docker exec interactive TTY stream.
type PTYSession struct {
	ExecID string
	Conn   net.Conn
	Reader *bufio.Reader
	client *Client
}

func (p *PTYSession) Write(b []byte) (int, error) {
	return p.Conn.Write(b)
}

func (p *PTYSession) Read(b []byte) (int, error) {
	return p.Reader.Read(b)
}

func (p *PTYSession) Resize(ctx context.Context, rows, cols int) error {
	if rows <= 0 || cols <= 0 {
		return nil
	}
	path := fmt.Sprintf("/exec/%s/resize?h=%d&w=%d", url.PathEscape(p.ExecID), rows, cols)
	return p.client.doJSON(ctx, http.MethodPost, path, nil, nil)
}

func (p *PTYSession) Close() error {
	if p.Conn != nil {
		return p.Conn.Close()
	}
	return nil
}

// StartExecPTY creates a TTY exec session inside a running container and hijacks the raw TCP stream.
func (c *Client) StartExecPTY(ctx context.Context, containerIDOrName, shell string) (*PTYSession, error) {
	if shell == "" {
		shell = "/bin/sh"
	}
	// Whitelist safe shell paths to prevent command injection
	switch shell {
	case "/bin/sh", "/bin/bash", "/bin/ash", "/bin/zsh", "sh", "bash":
	default:
		shell = "/bin/sh"
	}

	var created struct {
		ID string `json:"Id"`
	}
	createBody := map[string]any{
		"AttachStdin":  true,
		"AttachStdout": true,
		"AttachStderr": true,
		"Tty":          true,
		"Cmd":          []string{shell},
		"Env":          []string{"TERM=xterm-256color"},
	}
	if err := c.doJSON(ctx, http.MethodPost, "/containers/"+url.PathEscape(containerIDOrName)+"/exec", createBody, &created); err != nil {
		return nil, fmt.Errorf("create exec: %w", err)
	}

	var dialer net.Dialer
	conn, err := dialer.DialContext(ctx, "unix", c.socketPath)
	if err != nil {
		return nil, fmt.Errorf("dial docker socket: %w", err)
	}

	startPayload, _ := json.Marshal(map[string]any{
		"Detach": false,
		"Tty":    true,
	})
	req, err := http.NewRequest(http.MethodPost, "http://docker/"+apiVersion+"/exec/"+url.PathEscape(created.ID)+"/start", bytes.NewReader(startPayload))
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", "tcp")
	req.ContentLength = int64(len(startPayload))

	if err := req.Write(conn); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("write exec upgrade: %w", err)
	}

	br := bufio.NewReaderSize(conn, 32*1024)
	resp, err := http.ReadResponse(br, req)
	if err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("read exec upgrade response: %w", err)
	}
	if resp.StatusCode != http.StatusSwitchingProtocols && resp.StatusCode != http.StatusOK {
		_ = conn.Close()
		return nil, fmt.Errorf("exec start failed: %s", resp.Status)
	}

	return &PTYSession{
		ExecID: created.ID,
		Conn:   conn,
		Reader: br,
		client: c,
	}, nil
}

// ResolvePrimaryContainer returns an active running container ID for a Swarm Service or Compose stack.
func (e *Executor) ResolvePrimaryContainer(ctx context.Context, svc *store.Service, subService string) (string, error) {
	if svc.Type == "compose" {
		proj := composeProjectName(svc)
		list, err := e.client.ListContainers(ctx, false)
		if err != nil {
			return "", err
		}
		for _, c := range list {
			if c.Labels["com.docker.compose.project"] != proj {
				continue
			}
			if subService != "" && c.Labels["com.docker.compose.service"] != subService {
				continue
			}
			return c.ID, nil
		}
		return "", fmt.Errorf("no running compose container found")
	}

	// First check active Docker Swarm Service tasks
	swarmName := ContainerNameForService(svc)
	if tasks, err := e.client.ListSwarmServiceTasks(ctx, swarmName); err == nil {
		for _, t := range tasks {
			if t.DesiredState == "running" && t.State == "running" && t.ContainerID != "" {
				return t.ContainerID, nil
			}
		}
	}

	// Fallback to legacy standalone container
	if svc.ContainerID != "" {
		if info, err := e.client.InspectContainer(ctx, svc.ContainerID); err == nil && info.State.Running {
			return info.ID, nil
		}
	}
	return "", fmt.Errorf("no running Swarm replica task found for %s", strings.TrimPrefix(swarmName, "/"))
}
