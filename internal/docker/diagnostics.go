package docker

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/tinypass/tinypass/internal/netutil"
)

// DiagnosticRequest is internal to the server/Agent connection. HTTP callers
// select a cluster and optionally a saved mapping, never a dial address.
type DiagnosticRequest struct {
	ServiceName  string             `json:"service_name,omitempty"`
	Targets      []DiagnosticTarget `json:"targets,omitempty"`
	CheckHostNAT bool               `json:"check_host_nat,omitempty"`
	SwarmAddr    string             `json:"swarm_addr,omitempty"`
	WGInterface  string             `json:"wg_interface,omitempty"`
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
	Ports          []SwarmPortConfig `json:"ports,omitempty"`
	Results        []TCPResult       `json:"results,omitempty"`
	HostLocalIPs   []string          `json:"host_local_ips,omitempty"`
	SwarmAddrLocal *bool             `json:"swarm_addr_local,omitempty"`
	WireGuardIP    string            `json:"wireguard_ip,omitempty"`
	WireGuardReady bool              `json:"wireguard_ready,omitempty"`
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
	needSelf := req.CheckHostNAT
	for _, target := range req.Targets {
		if target.Kind == "task" {
			needSelf = true
			break
		}
	}
	if needSelf {
		inspectCtx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
		self, _ = c.InspectSelfContainer(inspectCtx)
		cancel()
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

	var out DiagnosticResult
	if req.CheckHostNAT {
		wg.Go(func() {
			natCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
			defer cancel()
			ips, wgIP, wgReady := c.inspectHostIPsAndWG(natCtx, self, req.WGInterface)
			out.HostLocalIPs = ips
			out.WireGuardIP = wgIP
			out.WireGuardReady = wgReady
			if swIP := netutil.ReachableIP(req.SwarmAddr); swIP != "" && len(ips) > 0 {
				local := slices.Contains(ips, swIP)
				out.SwarmAddrLocal = &local
			}
		})
	}
	wg.Wait()
	out.Results = results
	return out, nil
}

// inspectHostIPsAndWG returns the host's non-loopback IPv4 interface addresses and checks whether
// the WireGuard mesh interface (default tpwg0) is active on the host network namespace.
func (c *Client) inspectHostIPsAndWG(ctx context.Context, self *ContainerInspect, wgIface string) (ips []string, wgIP string, wgReady bool) {
	ifaceName, err := NormalizeWireGuardInterface(wgIface)
	if err != nil {
		ifaceName = DefaultWireGuardInterface
	}
	if !detectRunningInContainer() || (self != nil && strings.EqualFold(strings.TrimSpace(self.HostConfig.NetworkMode), "host")) {
		return inspectLocalNetInterfaces(ifaceName)
	}

	// Running inside a bridge container (e.g. Manager tinypass-agent): use a short-lived host-network
	// probe on the already-local image to inspect the real host NICs.
	probeImage := ""
	if self != nil {
		probeImage = strings.TrimSpace(self.Config.Image)
	}
	if probeImage == "" {
		return inspectLocalNetInterfaces(ifaceName)
	}
	cid, err := c.CreateAndStartContainer(ctx, RunSpec{
		Name:          fmt.Sprintf("tinypass-nat-probe-%d", time.Now().UnixNano()),
		Image:         probeImage,
		Entrypoint:    []string{"/bin/sh"},
		Cmd:           []string{"-c", "ip -4 -o addr show 2>/dev/null || true"},
		NetworkMode:   "host",
		RestartPolicy: "no",
	})
	if err != nil {
		return nil, "", false
	}
	defer func() {
		rmCtx, rmCancel := context.WithTimeout(context.Background(), 3*time.Second)
		_ = c.RemoveContainer(rmCtx, cid, true)
		rmCancel()
	}()
	_, _ = c.WaitContainer(ctx, cid)
	var lines []string
	_ = c.StreamContainerLogs(ctx, cid, 200, false, func(line string) {
		lines = append(lines, line)
	})
	return parseIPAddrShowOutput(strings.Join(lines, "\n"), ifaceName)
}

func inspectLocalNetInterfaces(wgIface string) (ips []string, wgIP string, wgReady bool) {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil, "", false
	}
	seen := map[string]bool{}
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			var ip net.IP
			switch v := a.(type) {
			case *net.IPNet:
				ip = v.IP
			case *net.IPAddr:
				ip = v.IP
			}
			if ip == nil {
				continue
			}
			v4 := ip.To4()
			if v4 == nil {
				continue
			}
			cand := netutil.ReachableIP(v4.String())
			if cand == "" {
				continue
			}
			if !seen[cand] {
				seen[cand] = true
				ips = append(ips, cand)
			}
			if strings.EqualFold(iface.Name, wgIface) && wgIP == "" {
				wgIP = cand
				wgReady = true
			}
		}
	}
	return ips, wgIP, wgReady
}

func parseIPAddrShowOutput(out, wgIface string) (ips []string, wgIP string, wgReady bool) {
	seen := map[string]bool{}
	for _, rawLine := range strings.Split(out, "\n") {
		fields := strings.Fields(strings.TrimSpace(rawLine))
		// Format: "2: eth0 inet 172.26.5.22/20 brd ..."
		if len(fields) < 4 {
			continue
		}
		ifName := strings.TrimSuffix(fields[1], ":")
		if idx := strings.Index(ifName, "@"); idx > 0 {
			ifName = ifName[:idx]
		}
		if strings.EqualFold(ifName, "lo") {
			continue
		}
		inetIdx := slices.Index(fields, "inet")
		if inetIdx < 0 || inetIdx+1 >= len(fields) {
			continue
		}
		rawAddr := fields[inetIdx+1]
		var ipStr string
		if pfx, err := netip.ParsePrefix(rawAddr); err == nil && pfx.Addr().Is4() {
			ipStr = pfx.Addr().String()
		} else {
			ipStr = netutil.ReachableIP(rawAddr)
		}
		ipStr = netutil.ReachableIP(ipStr)
		if ipStr == "" {
			continue
		}
		if !seen[ipStr] {
			seen[ipStr] = true
			ips = append(ips, ipStr)
		}
		if strings.EqualFold(ifName, wgIface) && wgIP == "" {
			wgIP = ipStr
			wgReady = true
		}
	}
	return ips, wgIP, wgReady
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
