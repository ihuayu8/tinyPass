package docker

import (
	"context"
	"errors"
	"net"
	"runtime"
	"strconv"
	"sync"
	"syscall"
	"time"

	"github.com/tinypass/tinypass/internal/netutil"
)

// DiagnosticRequest is internal to the server/Agent connection. HTTP callers
// select a cluster and optionally a saved mapping, never a dial address.
type DiagnosticRequest struct {
	ServiceName string             `json:"service_name,omitempty"`
	Targets     []DiagnosticTarget `json:"targets,omitempty"`
}

type DiagnosticTarget struct {
	Kind    string `json:"kind"`
	IP      string `json:"ip"`
	Port    int    `json:"port"`
	Network string `json:"network,omitempty"`
}

type TCPResult struct {
	Status    string  `json:"status"`
	LatencyMS float64 `json:"latency_ms"`
}

type DiagnosticResult struct {
	Ports   []SwarmPortConfig `json:"ports,omitempty"`
	Results []TCPResult       `json:"results,omitempty"`
}

// NetworkDiagnostics reads effective endpoints or makes a bounded batch of
// TCP handshakes. It never attaches the Agent to a network or sends app data.
func (c *Client) NetworkDiagnostics(ctx context.Context, req DiagnosticRequest) (DiagnosticResult, error) {
	if req.ServiceName != "" {
		info, err := c.InspectSwarmService(ctx, req.ServiceName)
		if err != nil {
			return DiagnosticResult{}, err
		}
		return DiagnosticResult{Ports: info.Endpoint.Ports}, nil
	}
	if len(req.Targets) > 64 {
		return DiagnosticResult{}, errors.New("too many connectivity checks")
	}
	var self *ContainerInspect
	for _, target := range req.Targets {
		if target.Kind == "task" {
			inspectCtx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
			self, _ = c.InspectSelfContainer(inspectCtx)
			cancel()
			break
		}
	}

	results := make([]TCPResult, len(req.Targets))
	var wg sync.WaitGroup
	slots := make(chan struct{}, 12)
	for i, target := range req.Targets {
		if target.Kind == "task" && (self == nil || self.NetworkSettings.Networks[target.Network].IPAddress == "") {
			results[i].Status = "no_network"
			continue
		}
		slots <- struct{}{}
		wg.Go(func() {
			defer func() { <-slots }()
			results[i] = CheckTCP(ctx, target)
		})
	}
	wg.Wait()
	return DiagnosticResult{Results: results}, nil
}

func CheckTCP(ctx context.Context, target DiagnosticTarget) TCPResult {
	ip := netutil.ReachableIP(target.IP)
	if ip == "" || target.Port < 1 || target.Port > 65535 {
		return TCPResult{Status: "invalid"}
	}
	switch target.Kind {
	case "public":
		if netutil.PublicIP(ip) == "" {
			return TCPResult{Status: "invalid"}
		}
	case "gossip":
		if target.Port != 7946 {
			return TCPResult{Status: "invalid"}
		}
	case "manager", "published", "task":
	default:
		return TCPResult{Status: "invalid"}
	}
	return dialDiagnosticTCP(ctx, net.JoinHostPort(ip, strconv.Itoa(target.Port)))
}

func dialDiagnosticTCP(ctx context.Context, address string) TCPResult {
	start := time.Now()
	d := net.Dialer{Timeout: 2 * time.Second}
	conn, err := d.DialContext(ctx, "tcp", address)
	result := TCPResult{LatencyMS: float64(time.Since(start).Microseconds()) / 1000}
	var ne net.Error
	switch {
	case err == nil:
		result.Status = "ok"
		_ = conn.Close()
	// Winsock uses WSA codes instead of Go's POSIX compatibility constants.
	case errors.Is(err, syscall.ECONNREFUSED), runtime.GOOS == "windows" && errors.Is(err, syscall.Errno(10061)):
		result.Status = "refused"
	case errors.Is(err, syscall.ENETUNREACH), errors.Is(err, syscall.EHOSTUNREACH),
		runtime.GOOS == "windows" && (errors.Is(err, syscall.Errno(10051)) || errors.Is(err, syscall.Errno(10065))):
		result.Status = "unreachable"
	case errors.Is(err, context.Canceled):
		result.Status = "cancelled"
	case errors.As(err, &ne) && ne.Timeout():
		result.Status = "timeout"
	default:
		result.Status = "error"
	}
	return result
}
