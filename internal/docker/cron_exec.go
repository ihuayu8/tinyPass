package docker

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"github.com/tinypass/tinypass/internal/store"
)

const maxCronOutputBytes = 64 * 1024

// CronExecRequest describes a scheduled or manual business command execution on a node.
type CronExecRequest struct {
	Mode       string         `json:"mode"` // exec | container
	Service    *store.Service `json:"service,omitempty"`
	Image      string         `json:"image,omitempty"`
	Command    string         `json:"command"`
	TimeoutSec int            `json:"timeout_sec"`
}

// CronExecResult captures exit code, combined stdout/stderr, and duration of a Cron job execution.
type CronExecResult struct {
	ExitCode   int    `json:"exit_code"`
	Output     string `json:"output"`
	Error      string `json:"error,omitempty"`
	DurationMs int64  `json:"duration_ms"`
}

type limitedBuffer struct {
	buf bytes.Buffer
	max int
}

func (l *limitedBuffer) Write(p []byte) (int, error) {
	n := len(p)
	if l.buf.Len() < l.max {
		remain := l.max - l.buf.Len()
		if len(p) > remain {
			p = p[:remain]
		}
		_, _ = l.buf.Write(p)
	}
	return n, nil
}

// RunCronJob executes a cron job either inside a service's primary running container (mode="exec")
// or in an ephemeral Docker container attached to the managed network (mode="container").
func (e *Executor) RunCronJob(ctx context.Context, req CronExecRequest) (*CronExecResult, error) {
	command := strings.TrimSpace(req.Command)
	if command == "" {
		return nil, errors.New("command is required")
	}
	timeout := req.TimeoutSec
	if timeout <= 0 {
		timeout = 300
	}
	if timeout > 3600 {
		timeout = 3600
	}
	mode := strings.ToLower(strings.TrimSpace(req.Mode))
	if mode == "" {
		mode = "exec"
	}

	runCtx, cancel := context.WithTimeout(ctx, time.Duration(timeout)*time.Second)
	defer cancel()

	var args []string
	switch mode {
	case "exec":
		if req.Service == nil {
			return nil, errors.New("service is required for exec cron mode")
		}
		cid, err := e.ResolvePrimaryContainer(runCtx, req.Service, "")
		if err != nil {
			return nil, fmt.Errorf("定位目标服务运行容器失败: %w", err)
		}
		args = []string{"exec", cid, "/bin/sh", "-c", command}

	case "container":
		image := strings.TrimSpace(req.Image)
		if image == "" && req.Service != nil {
			image = strings.TrimSpace(req.Service.Image)
		}
		if image == "" {
			return nil, errors.New("image is required for container cron mode")
		}
		args = []string{"run", "--rm"}
		if e.networkName != "" {
			_ = e.client.EnsureNetwork(runCtx, e.networkName)
			args = append(args, "--network", e.networkName)
		}
		if req.Service != nil && strings.TrimSpace(req.Service.EnvVars) != "" {
			for _, line := range strings.Split(req.Service.EnvVars, "\n") {
				trimmed := strings.TrimSpace(line)
				if trimmed == "" || strings.HasPrefix(trimmed, "#") || !strings.Contains(trimmed, "=") {
					continue
				}
				args = append(args, "-e", trimmed)
			}
		}
		args = append(args, "--entrypoint", "/bin/sh", image, "-c", command)

	default:
		return nil, fmt.Errorf("unsupported cron mode %q", req.Mode)
	}

	start := time.Now()
	cmd := exec.CommandContext(runCtx, "docker", args...)
	out := &limitedBuffer{max: maxCronOutputBytes}
	cmd.Stdout = out
	cmd.Stderr = out

	err := cmd.Run()
	durationMs := time.Since(start).Milliseconds()

	res := &CronExecResult{
		ExitCode:   0,
		Output:     out.buf.String(),
		DurationMs: durationMs,
	}
	if err != nil {
		if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
			res.ExitCode = 124
			res.Error = fmt.Sprintf("执行超时（超过 %d 秒）", timeout)
			return res, nil
		}
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			res.ExitCode = exitErr.ExitCode()
			res.Error = fmt.Sprintf("命令退出码 %d", res.ExitCode)
			return res, nil
		}
		res.ExitCode = 1
		res.Error = err.Error()
		return res, nil
	}
	return res, nil
}
