package docker

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"sync"

	"github.com/tinypass/tinypass/internal/store"
)

type LogEntry struct {
	Line   string `json:"line"`
	Stream string `json:"stream,omitempty"`
}

func (e *Executor) StreamServiceLogs(ctx context.Context, svc *store.Service, tail int, follow bool, onLine func(string)) error {
	return e.StreamRuntimeLogs(ctx, svc, "", tail, follow, func(entry LogEntry) { onLine(entry.Line) })
}

// StreamRuntimeLogs reads all replicas or a task verified against this service.
// Client-provided identifiers must never select another project's container.
func (e *Executor) StreamRuntimeLogs(ctx context.Context, svc *store.Service, taskID string, tail int, follow bool, emit func(LogEntry)) error {
	if tail <= 0 {
		tail = 200
	}
	if taskID != "" {
		tasks, err := e.ListServiceTasks(ctx, svc)
		if err != nil {
			return err
		}
		for _, task := range tasks {
			if task.ID == taskID {
				if svc.Type == "compose" {
					return e.client.streamDockerLogs(ctx, "containers", task.ContainerID, tail, follow, emit)
				}
				return e.client.streamDockerLogs(ctx, "tasks", task.ID, tail, follow, emit)
			}
		}
		return errors.New("task not found in this service")
	}
	if svc.Type == "compose" {
		stackDir := filepath.Join(e.dataDir, "stacks", svc.ID)
		composeFile := filepath.Join(stackDir, "docker-compose.yml")
		args := []string{"compose", "-p", composeProjectName(svc), "-f", composeFile, "logs", "--no-color", "--timestamps", "--tail", fmt.Sprint(tail)}
		if follow {
			args = append(args, "-f")
		}
		// The CLI emits stdout and stderr on separate goroutines.
		var mu sync.Mutex
		return runStreamedCommand(ctx, stackDir, nil, func(line string) {
			mu.Lock()
			defer mu.Unlock()
			emit(LogEntry{Line: line})
		}, "docker", args...)
	}
	name := ContainerNameForService(svc)
	if _, err := e.client.InspectSwarmService(ctx, name); err == nil {
		return e.client.streamDockerLogs(ctx, "services", name, tail, follow, emit)
	}
	if svc.ContainerID != "" {
		name = svc.ContainerID
	}
	return e.client.streamDockerLogs(ctx, "containers", name, tail, follow, emit)
}

func (c *Client) StreamContainerLogs(ctx context.Context, id string, tail int, follow bool, onLine func(string)) error {
	return c.streamDockerLogs(ctx, "containers", id, tail, follow, func(entry LogEntry) { onLine(entry.Line) })
}

func (c *Client) StreamSwarmServiceLogs(ctx context.Context, id string, tail int, follow bool, onLine func(string)) error {
	return c.streamDockerLogs(ctx, "services", id, tail, follow, func(entry LogEntry) { onLine(entry.Line) })
}

func (c *Client) streamDockerLogs(ctx context.Context, resource, id string, tail int, follow bool, emit func(LogEntry)) error {
	if tail <= 0 {
		tail = 200
	}
	path := fmt.Sprintf("http://docker/%s/%s/%s/logs?stdout=true&stderr=true&timestamps=true&tail=%d&follow=%t",
		apiVersion, resource, url.PathEscape(id), tail, follow)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, path, nil)
	if err != nil {
		return err
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("%s logs (%d): %s", resource, resp.StatusCode, strings.TrimSpace(string(msg)))
	}
	return readDockerLogs(resp.Body, emit)
}

// Swarm, task and container logs can be multiplexed or a raw TTY stream.
func readDockerLogs(r io.Reader, emit func(LogEntry)) error {
	const maxLength = 1 << 20
	br := bufio.NewReaderSize(r, 32*1024)
	// A raw TTY may pause after just one or two bytes and a newline. Only
	// wait for the full header when the first byte could be a stream ID.
	prefix, err := br.Peek(1)
	if err == nil && prefix[0] >= 1 && prefix[0] <= 3 {
		prefix, err = br.Peek(4)
	}
	if err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	if len(prefix) < 4 || prefix[1] != 0 || prefix[2] != 0 || prefix[3] != 0 {
		sc := bufio.NewScanner(br)
		sc.Buffer(make([]byte, 64*1024), maxLength)
		for sc.Scan() {
			emit(LogEntry{Line: sc.Text()})
		}
		return sc.Err()
	}

	var header [8]byte
	for {
		if _, err := io.ReadFull(br, header[:]); err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
		size := binary.BigEndian.Uint32(header[4:])
		if size == 0 {
			continue
		}
		if size > maxLength {
			return fmt.Errorf("docker log frame exceeds %d bytes", maxLength)
		}
		payload := make([]byte, size)
		if _, err := io.ReadFull(br, payload); err != nil {
			return err
		}
		stream := "stdout"
		switch header[0] {
		case 2:
			stream = "stderr"
		case 3:
			return fmt.Errorf("docker logs: %s", strings.TrimSpace(string(payload)))
		}
		for line := range strings.SplitSeq(strings.TrimSuffix(string(payload), "\n"), "\n") {
			emit(LogEntry{Line: strings.TrimSuffix(line, "\r"), Stream: stream})
		}
	}
}
