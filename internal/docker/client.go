package docker

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/tinypass/tinypass/internal/netutil"
)

const apiVersion = "v1.45"

var (
	detectRunningInContainer = func() bool {
		_, err := os.Stat("/.dockerenv")
		return err == nil
	}
	detectHostname = os.Hostname
	readProcFile   = os.ReadFile
	hexContainerID = regexp.MustCompile(`(?:/containers/|docker-)([0-9a-f]{64})`)
)

// Client talks directly to the Docker Engine API over Unix socket with zero heavy SDK bloat.
type Client struct {
	socketPath      string
	httpClient      *http.Client
	selfMu          sync.Mutex
	selfContainerID string
}

// NewClient initializes a lightweight Docker Engine REST client.
func NewClient(socketPath string) *Client {
	if socketPath == "" {
		socketPath = "/var/run/docker.sock"
	}
	transport := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", socketPath)
		},
		MaxIdleConns:          16,
		MaxIdleConnsPerHost:   16,
		IdleConnTimeout:       60 * time.Second,
		DisableCompression:    false,
		ResponseHeaderTimeout: 30 * time.Second,
	}
	return &Client{
		socketPath: socketPath,
		httpClient: &http.Client{Transport: transport},
	}
}

type httpRewriteTransport struct {
	target *url.URL
	base   http.RoundTripper
}

func (rt *httpRewriteTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	clone := req.Clone(req.Context())
	clone.URL.Scheme = rt.target.Scheme
	clone.URL.Host = rt.target.Host
	clone.Host = rt.target.Host
	return rt.base.RoundTrip(clone)
}

// NewHTTPClientForTest creates a Docker Client pointed at a mock HTTP server URL for testing.
func NewHTTPClientForTest(rawURL string) *Client {
	u, _ := url.Parse(rawURL)
	return &Client{
		httpClient: &http.Client{
			Transport: &httpRewriteTransport{target: u, base: http.DefaultTransport},
		},
	}
}

func (c *Client) streamClient() *http.Client {
	return &http.Client{
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				var d net.Dialer
				return d.DialContext(ctx, "unix", c.socketPath)
			},
		},
	}
}

func (c *Client) doJSON(ctx context.Context, method, path string, body any, out any) error {
	var bodyReader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		bodyReader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://docker/"+apiVersion+path, bodyReader)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("docker %s %s (%d): %s", method, path, resp.StatusCode, strings.TrimSpace(string(msg)))
	}
	if out != nil && resp.StatusCode != http.StatusNoContent {
		return json.NewDecoder(resp.Body).Decode(out)
	}
	return nil
}

// Ping verifies whether Docker Engine is reachable.
func (c *Client) Ping(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://docker/_ping", nil)
	if err != nil {
		return err
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return fmt.Errorf("docker ping status %d", resp.StatusCode)
	}
	return nil
}

type SystemInfo struct {
	Name          string `json:"Name"`
	ServerVersion string `json:"ServerVersion"`
	Containers    int    `json:"Containers"`
	Running       int    `json:"ContainersRunning"`
	Images        int    `json:"Images"`
	OSType        string `json:"OSType"`
	Architecture  string `json:"Architecture"`
	Swarm         struct {
		NodeID           string `json:"NodeID"`
		NodeAddr         string `json:"NodeAddr"`
		LocalNodeState   string `json:"LocalNodeState"`
		ControlAvailable bool   `json:"ControlAvailable"`
		Cluster          *struct {
			ID string `json:"ID"`
		} `json:"Cluster"`
	} `json:"Swarm"`
}

func (c *Client) Info(ctx context.Context) (*SystemInfo, error) {
	var info SystemInfo
	if err := c.doJSON(ctx, http.MethodGet, "/info", nil, &info); err != nil {
		return nil, err
	}
	return &info, nil
}

// EnsureNetwork creates the managed bridge network if it does not already exist.
func (c *Client) EnsureNetwork(ctx context.Context, name string) error {
	if name == "" {
		return nil
	}
	var existing map[string]any
	if err := c.doJSON(ctx, http.MethodGet, "/networks/"+url.PathEscape(name), nil, &existing); err == nil {
		return nil
	}
	payload := map[string]any{
		"Name":           name,
		"CheckDuplicate": true,
		"Driver":         "bridge",
		"Labels": map[string]string{
			"tinypass.managed": "true",
		},
	}
	return c.doJSON(ctx, http.MethodPost, "/networks/create", payload, nil)
}

type ContainerSummary struct {
	ID      string            `json:"Id"`
	Names   []string          `json:"Names"`
	Image   string            `json:"Image"`
	State   string            `json:"State"`
	Status  string            `json:"Status"`
	Created int64             `json:"Created"`
	Labels  map[string]string `json:"Labels"`
}

func (c *Client) ListContainers(ctx context.Context, all bool) ([]ContainerSummary, error) {
	path := "/containers/json"
	if all {
		path += "?all=true"
	}
	var list []ContainerSummary
	if err := c.doJSON(ctx, http.MethodGet, path, nil, &list); err != nil {
		return nil, err
	}
	return list, nil
}

type ContainerInspect struct {
	ID           string `json:"Id"`
	Image        string `json:"Image"`
	Name         string `json:"Name"`
	RestartCount int    `json:"RestartCount"`
	State        struct {
		Status    string `json:"Status"`
		StartedAt string `json:"StartedAt"`
		Running   bool   `json:"Running"`
		OOMKilled bool   `json:"OOMKilled"`
		ExitCode  int    `json:"ExitCode"`
		Health    *struct {
			Status string `json:"Status"`
		} `json:"Health"`
	} `json:"State"`
	Config struct {
		Image  string            `json:"Image"`
		Labels map[string]string `json:"Labels"`
	} `json:"Config"`
	HostConfig struct {
		NetworkMode string `json:"NetworkMode"`
	} `json:"HostConfig"`
	NetworkSettings struct {
		IPAddress string `json:"IPAddress"`
		Networks  map[string]struct {
			IPAddress string `json:"IPAddress"`
		} `json:"Networks"`
	} `json:"NetworkSettings"`
}

func (c *Client) InspectContainer(ctx context.Context, idOrName string) (*ContainerInspect, error) {
	var out ContainerInspect
	if err := c.doJSON(ctx, http.MethodGet, "/containers/"+url.PathEscape(idOrName)+"/json", nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func isNonAttachableDockerNetwork(name string) bool {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "", "none", "host", "ingress", "docker_gwbridge":
		return true
	default:
		return false
	}
}

// ConnectContainerToNetwork attaches containerID to an existing bridge or attachable overlay network.
func (c *Client) ConnectContainerToNetwork(ctx context.Context, networkIDOrName, containerID string) error {
	networkIDOrName = strings.TrimSpace(networkIDOrName)
	containerID = strings.TrimSpace(containerID)
	if networkIDOrName == "" || containerID == "" {
		return errors.New("network and container ID are required")
	}
	err := c.doJSON(ctx, http.MethodPost, "/networks/"+url.PathEscape(networkIDOrName)+"/connect", map[string]any{
		"Container": containerID,
	}, nil)
	if err != nil {
		msg := strings.ToLower(err.Error())
		if strings.Contains(msg, "already exists in network") || strings.Contains(msg, "already connected") {
			return nil
		}
		return err
	}
	return nil
}

// InspectSelfContainer inspects the Docker container currently running this tinyPass process.
func (c *Client) InspectSelfContainer(ctx context.Context) (*ContainerInspect, error) {
	if !detectRunningInContainer() {
		return nil, errors.New("not running inside a container")
	}

	c.selfMu.Lock()
	cached := c.selfContainerID
	c.selfMu.Unlock()
	if cached != "" {
		if info, err := c.InspectContainer(ctx, cached); err == nil {
			return info, nil
		}
	}

	var candidates []string
	seen := map[string]bool{}
	addCandidate := func(id string) {
		id = strings.TrimSpace(id)
		if id != "" && !seen[id] {
			seen[id] = true
			candidates = append(candidates, id)
		}
	}
	if hn, err := detectHostname(); err == nil {
		addCandidate(hn)
	}
	for _, procPath := range []string{"/proc/self/mountinfo", "/proc/self/cgroup"} {
		if raw, err := readProcFile(procPath); err == nil {
			if m := hexContainerID.FindSubmatch(raw); len(m) == 2 {
				addCandidate(string(m[1]))
			}
		}
	}

	var lastErr error
	for _, cand := range candidates {
		info, err := c.InspectContainer(ctx, cand)
		if err == nil && info != nil && info.ID != "" {
			c.selfMu.Lock()
			c.selfContainerID = info.ID
			c.selfMu.Unlock()
			return info, nil
		}
		lastErr = err
	}
	if lastErr != nil {
		return nil, lastErr
	}
	return nil, errors.New("unable to identify self container")
}

// EnsureSelfConnectedToNetwork attaches this tinyPass container (if running in a non-host container)
// to networkName so the built-in Go reverse proxy can reach target containers on that network.
func (c *Client) EnsureSelfConnectedToNetwork(ctx context.Context, networkName string) error {
	networkName = strings.TrimSpace(networkName)
	if !detectRunningInContainer() || isNonAttachableDockerNetwork(networkName) {
		return nil
	}
	self, err := c.InspectSelfContainer(ctx)
	if err != nil {
		return err
	}
	if strings.EqualFold(self.HostConfig.NetworkMode, "host") {
		return nil
	}
	if _, already := self.NetworkSettings.Networks[networkName]; already {
		return nil
	}
	return c.ConnectContainerToNetwork(ctx, networkName, self.ID)
}

// EnsureSelfConnectedToManagedNetworks attaches this container to any existing attachable
// managed overlay network (<baseNetwork> or <baseNetwork>-overlay) on startup.
func (c *Client) EnsureSelfConnectedToManagedNetworks(ctx context.Context, baseNetwork string) {
	if !detectRunningInContainer() {
		return
	}
	baseNetwork = strings.TrimSpace(baseNetwork)
	if baseNetwork == "" {
		baseNetwork = "tinypass-net"
	}
	if managed := c.ListManagedOverlayNetworks(ctx, baseNetwork); len(managed) > 0 {
		for _, n := range managed {
			target := n.Name
			if n.ID != "" {
				target = n.ID
			}
			_ = c.EnsureSelfConnectedToNetwork(ctx, target)
		}
		return
	}
	for _, cand := range []string{baseNetwork, baseNetwork + "-overlay"} {
		var netInfo struct {
			Driver     string `json:"Driver"`
			Attachable bool   `json:"Attachable"`
		}
		if err := c.doJSON(ctx, http.MethodGet, "/networks/"+url.PathEscape(cand), nil, &netInfo); err == nil {
			if netInfo.Driver == "overlay" && netInfo.Attachable {
				_ = c.EnsureSelfConnectedToNetwork(ctx, cand)
			}
		}
	}
}

// ResolveContainerIP finds the container's IP on the managed network (or any attached network).
func (c *Client) ResolveContainerIP(ctx context.Context, idOrName, networkName string) (string, error) {
	info, err := c.InspectContainer(ctx, idOrName)
	if err != nil {
		return "", err
	}
	if netCfg, ok := info.NetworkSettings.Networks[networkName]; ok && netCfg.IPAddress != "" {
		return netCfg.IPAddress, nil
	}
	for _, netCfg := range info.NetworkSettings.Networks {
		if netCfg.IPAddress != "" {
			return netCfg.IPAddress, nil
		}
	}
	if info.NetworkSettings.IPAddress != "" {
		return info.NetworkSettings.IPAddress, nil
	}
	return "", errors.New("container has no IP address")
}

// ContainerFullInspect captures the subset of container config needed to recreate
// an existing container (used by the remote Agent self-update mechanism).
type ContainerFullInspect struct {
	ID     string `json:"Id"`
	Name   string `json:"Name"`
	State  struct {
		Status  string `json:"Status"`
		Running bool   `json:"Running"`
	} `json:"State"`
	Config struct {
		Image        string              `json:"Image"`
		Env          []string            `json:"Env"`
		Labels       map[string]string   `json:"Labels"`
		User         string              `json:"User"`
		Hostname     string              `json:"Hostname"`
		ExposedPorts map[string]struct{} `json:"ExposedPorts"`
		Cmd          []string            `json:"Cmd"`
		Entrypoint   []string            `json:"Entrypoint"`
		WorkingDir   string              `json:"WorkingDir"`
		Tty          bool                `json:"Tty"`
		OpenStdin    bool                `json:"OpenStdin"`
	} `json:"Config"`
	HostConfig struct {
		AutoRemove      bool     `json:"AutoRemove"`
		PublishAllPorts bool     `json:"PublishAllPorts"`
		Binds           []string `json:"Binds"`
		Mounts          []struct {
			Type     string `json:"Type"`
			Source   string `json:"Source"`
			Target   string `json:"Target"`
			ReadOnly bool   `json:"ReadOnly"`
		} `json:"Mounts"`
		PortBindings map[string][]struct {
			HostIP   string `json:"HostIp"`
			HostPort string `json:"HostPort"`
		} `json:"PortBindings"`
		RestartPolicy struct {
			Name              string `json:"Name"`
			MaximumRetryCount int    `json:"MaximumRetryCount"`
		} `json:"RestartPolicy"`
		NetworkMode       string   `json:"NetworkMode"`
		ExtraHosts        []string `json:"ExtraHosts"`
		Privileged        bool     `json:"Privileged"`
		CapAdd            []string `json:"CapAdd"`
		SecurityOpt       []string `json:"SecurityOpt"`
		Memory            int64    `json:"Memory"`
		MemoryReservation int64    `json:"MemoryReservation"`
		NanoCpus          int64    `json:"NanoCpus"`
		CpuShares         int64    `json:"CpuShares"`
	} `json:"HostConfig"`
	Mounts []struct {
		Type        string `json:"Type"`
		Name        string `json:"Name"`
		Source      string `json:"Source"`
		Destination string `json:"Destination"`
		RW          bool   `json:"RW"`
	} `json:"Mounts"`
	NetworkSettings struct {
		Ports map[string][]struct {
			HostIP   string `json:"HostIp"`
			HostPort string `json:"HostPort"`
		} `json:"Ports"`
		Networks map[string]struct {
			Aliases []string `json:"Aliases"`
		} `json:"Networks"`
	} `json:"NetworkSettings"`
}

// ImageExists reports whether an image reference is already present in the local Docker daemon.
func (c *Client) ImageExists(ctx context.Context, ref string) bool {
	if strings.TrimSpace(ref) == "" {
		return false
	}
	var out map[string]any
	return c.doJSON(ctx, http.MethodGet, "/images/"+url.PathEscape(ref)+"/json", nil, &out) == nil
}

// InspectContainerFull fetches detailed container configuration for recreation.
func (c *Client) InspectContainerFull(ctx context.Context, idOrName string) (*ContainerFullInspect, error) {
	var out ContainerFullInspect
	if err := c.doJSON(ctx, http.MethodGet, "/containers/"+url.PathEscape(idOrName)+"/json", nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// RegistryAuth holds optional credentials for pulling from private container registries.
type RegistryAuth struct {
	Username      string `json:"username"`
	Password      string `json:"password"`
	ServerAddress string `json:"serveraddress"`
}

// PullImage pulls a public Docker image and streams progress messages to logFn.
func (c *Client) PullImage(ctx context.Context, imageRef string, logFn func(string)) error {
	return c.PullImageWithAuth(ctx, imageRef, nil, logFn)
}

// PullImageWithAuth pulls a Docker image using optional X-Registry-Auth credentials.
func (c *Client) PullImageWithAuth(ctx context.Context, imageRef string, auth *RegistryAuth, logFn func(string)) error {
	if imageRef == "" {
		return errors.New("empty image reference")
	}
	reqURL := "http://docker/" + apiVersion + "/images/create?fromImage=" + url.QueryEscape(imageRef)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, reqURL, nil)
	if err != nil {
		return err
	}
	if encoded := EncodeRegistryAuthHeader(auth, imageRef); encoded != "" {
		req.Header.Set("X-Registry-Auth", encoded)
	}
	resp, err := c.streamClient().Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("pull image %s failed (%d): %s", imageRef, resp.StatusCode, strings.TrimSpace(string(msg)))
	}

	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 0, 64*1024), 512*1024)
	for scanner.Scan() {
		var evt struct {
			Status   string `json:"status"`
			ID       string `json:"id"`
			Progress string `json:"progress"`
			Error    string `json:"error"`
		}
		if err := json.Unmarshal(scanner.Bytes(), &evt); err == nil {
			if evt.Error != "" {
				return errors.New(evt.Error)
			}
			if logFn != nil && evt.Status != "" {
				line := evt.Status
				if evt.ID != "" {
					line = evt.ID + ": " + line
				}
				if evt.Progress != "" {
					line += " " + evt.Progress
				}
				logFn(line)
			}
		}
	}
	return scanner.Err()
}

type RunSpec struct {
	Name          string
	Image         string
	Env           []string
	Entrypoint    []string
	Cmd           []string
	Labels        map[string]string
	Binds         []string
	PortBindings  map[string][]map[string]string // "80/tcp": [{"HostPort":"8080"}]
	ExposedPorts  map[string]struct{}
	Network       string
	NetworkMode   string // e.g. "host"
	NetworkAlias  string
	CapAdd        []string
	CPULimit      float64 // cores, e.g. 0.5 or 2
	MemLimitBytes int64
	RestartPolicy string
	AutoRemove    bool
}

// CreateAndStartContainer creates, attaches to network, and starts a container.
func (c *Client) CreateAndStartContainer(ctx context.Context, spec RunSpec) (string, error) {
	if spec.Network != "" {
		_ = c.EnsureNetwork(ctx, spec.Network)
	}
	restartName := spec.RestartPolicy
	if restartName == "" {
		restartName = "unless-stopped"
	}
	hostCfg := map[string]any{
		"Binds": spec.Binds,
		"RestartPolicy": map[string]any{
			"Name": restartName,
		},
	}
	if spec.AutoRemove {
		hostCfg["AutoRemove"] = true
	}
	if spec.NetworkMode != "" {
		hostCfg["NetworkMode"] = spec.NetworkMode
	}
	if len(spec.CapAdd) > 0 {
		hostCfg["CapAdd"] = spec.CapAdd
	}
	if len(spec.PortBindings) > 0 {
		hostCfg["PortBindings"] = spec.PortBindings
	}
	if spec.CPULimit > 0 {
		hostCfg["NanoCpus"] = int64(spec.CPULimit * 1e9)
	}
	if spec.MemLimitBytes > 0 {
		hostCfg["Memory"] = spec.MemLimitBytes
	}

	payload := map[string]any{
		"Image":        spec.Image,
		"Env":          spec.Env,
		"Labels":       spec.Labels,
		"ExposedPorts": spec.ExposedPorts,
		"HostConfig":   hostCfg,
	}
	if len(spec.Entrypoint) > 0 {
		payload["Entrypoint"] = spec.Entrypoint
	}
	if len(spec.Cmd) > 0 {
		payload["Cmd"] = spec.Cmd
	}
	if spec.Network != "" {
		aliases := []string{spec.Name}
		if spec.NetworkAlias != "" && spec.NetworkAlias != spec.Name {
			aliases = append(aliases, spec.NetworkAlias)
		}
		payload["NetworkingConfig"] = map[string]any{
			"EndpointsConfig": map[string]any{
				spec.Network: map[string]any{
					"Aliases": aliases,
				},
			},
		}
	}

	var created struct {
		ID string `json:"Id"`
	}
	createPath := "/containers/create"
	if spec.Name != "" {
		createPath += "?name=" + url.QueryEscape(spec.Name)
	}
	if err := c.doJSON(ctx, http.MethodPost, createPath, payload, &created); err != nil {
		return "", err
	}
	if err := c.StartContainer(ctx, created.ID); err != nil {
		_ = c.RemoveContainer(ctx, created.ID, true)
		return "", err
	}
	return created.ID, nil
}

func (c *Client) StartContainer(ctx context.Context, idOrName string) error {
	return c.doJSON(ctx, http.MethodPost, "/containers/"+url.PathEscape(idOrName)+"/start", nil, nil)
}

func (c *Client) StopContainer(ctx context.Context, idOrName string, timeoutSec int) error {
	if timeoutSec <= 0 {
		timeoutSec = 10
	}
	return c.doJSON(ctx, http.MethodPost, fmt.Sprintf("/containers/%s/stop?t=%d", url.PathEscape(idOrName), timeoutSec), nil, nil)
}

func (c *Client) RestartContainer(ctx context.Context, idOrName string, timeoutSec int) error {
	if timeoutSec <= 0 {
		timeoutSec = 10
	}
	return c.doJSON(ctx, http.MethodPost, fmt.Sprintf("/containers/%s/restart?t=%d", url.PathEscape(idOrName), timeoutSec), nil, nil)
}

func (c *Client) RemoveContainer(ctx context.Context, idOrName string, force bool) error {
	q := ""
	if force {
		q = "?force=true"
	}
	return c.doJSON(ctx, http.MethodDelete, "/containers/"+url.PathEscape(idOrName)+q, nil, nil)
}

// WaitContainer blocks until a container exits or ctx expires and returns its exit status code.
func (c *Client) WaitContainer(ctx context.Context, idOrName string) (int, error) {
	var res struct {
		StatusCode int `json:"StatusCode"`
	}
	if err := c.doJSON(ctx, http.MethodPost, "/containers/"+url.PathEscape(idOrName)+"/wait", nil, &res); err != nil {
		return -1, err
	}
	return res.StatusCode, nil
}

// DetectHostPrivateIP returns the host machine's RFC1918/private LAN IPv4 address.
// When tinyPass runs on the host network or natively on the host, it uses netutil.DetectLocalIP directly.
// When running inside a Docker bridge container (e.g. tinypass-agent), it runs a short-lived
// host-network probe container using the already-local image so it discovers the real host VPC/LAN IP
// instead of the container's Docker bridge address (172.17.x.x / 172.18.x.x).
func (c *Client) DetectHostPrivateIP(ctx context.Context, fallbackImage string) string {
	if envIP := netutil.PrivateIP(os.Getenv("TINYPASS_HOST_PRIVATE_IP")); envIP != "" {
		return envIP
	}
	localIP := netutil.PrivateIP(netutil.DetectLocalIP())

	self, err := c.InspectSelfContainer(ctx)
	if err != nil || self == nil {
		// Not running inside a Docker container (native binary on host).
		return localIP
	}
	if strings.EqualFold(strings.TrimSpace(self.HostConfig.NetworkMode), "host") {
		return localIP
	}

	probeImage := strings.TrimSpace(self.Config.Image)
	if probeImage == "" {
		probeImage = strings.TrimSpace(fallbackImage)
	}
	if probeImage == "" {
		return localIP
	}

	probeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cid, err := c.CreateAndStartContainer(probeCtx, RunSpec{
		Name:          fmt.Sprintf("tinypass-ip-probe-%d", time.Now().UnixNano()),
		Image:         probeImage,
		Entrypoint:    []string{"/bin/sh"},
		Cmd:           []string{"-c", `ip -4 route get 1.1.1.1 2>/dev/null | sed -n 's/.*src \([0-9.]*\).*/\1/p'`},
		NetworkMode:   "host",
		RestartPolicy: "no",
	})
	if err != nil {
		return localIP
	}
	defer func() {
		rmCtx, rmCancel := context.WithTimeout(context.Background(), 3*time.Second)
		_ = c.RemoveContainer(rmCtx, cid, true)
		rmCancel()
	}()

	_, _ = c.WaitContainer(probeCtx, cid)
	var detected string
	_ = c.StreamContainerLogs(probeCtx, cid, 5, false, func(line string) {
		if detected != "" {
			return
		}
		if ip := netutil.PrivateIP(strings.TrimSpace(line)); ip != "" {
			detected = ip
		}
	})
	if detected != "" {
		return detected
	}
	return localIP
}

// RawStats matches Docker's /containers/{id}/stats?stream=false&one-shot=true payload.
type RawStats struct {
	CPUStats struct {
		CPUUsage struct {
			TotalUsage  uint64   `json:"total_usage"`
			PercpuUsage []uint64 `json:"percpu_usage"`
		} `json:"cpu_usage"`
		SystemCPUUsage uint64 `json:"system_cpu_usage"`
		OnlineCPUs     uint64 `json:"online_cpus"`
	} `json:"cpu_stats"`
	PreCPUStats struct {
		CPUUsage struct {
			TotalUsage uint64 `json:"total_usage"`
		} `json:"cpu_usage"`
		SystemCPUUsage uint64 `json:"system_cpu_usage"`
	} `json:"precpu_stats"`
	MemoryStats struct {
		Usage uint64            `json:"usage"`
		Limit uint64            `json:"limit"`
		Stats map[string]uint64 `json:"stats"`
	} `json:"memory_stats"`
	Networks map[string]struct {
		RxBytes uint64 `json:"rx_bytes"`
		TxBytes uint64 `json:"tx_bytes"`
	} `json:"networks"`
	BlkioStats struct {
		IoServiceBytesRecursive []struct {
			Op    string `json:"op"`
			Value uint64 `json:"value"`
		} `json:"io_service_bytes_recursive"`
	} `json:"blkio_stats"`
	PidsStats struct {
		Current uint64 `json:"current"`
	} `json:"pids_stats"`
}

// ContainerStatsSnapshot contains normalized single-sample container metrics.
type ContainerStatsSnapshot struct {
	CPUPct         float64
	TotalCPUUsage  uint64
	SystemCPUUsage uint64
	OnlineCPUs     uint64
	MemBytes       uint64
	MemLimitBytes  uint64
	MemPct         float64
	NetRxBytes     uint64
	NetTxBytes     uint64
	BlockRead      uint64
	BlockWrite     uint64
	PIDs           uint64
}

func (c *Client) ContainerStats(ctx context.Context, idOrName string) (*ContainerStatsSnapshot, error) {
	var raw RawStats
	// Use one-shot=true so Docker returns immediately (~3ms) instead of blocking ~1s per container.
	// NodeCollector computes exact CPU% from TotalCPUUsage/SystemCPUUsage deltas across 5s ticks,
	// while still honoring PreCPUStats when present.
	if err := c.doJSON(ctx, http.MethodGet, "/containers/"+url.PathEscape(idOrName)+"/stats?stream=false&one-shot=true", nil, &raw); err != nil {
		return nil, err
	}
	onlineCPUs := raw.CPUStats.OnlineCPUs
	if onlineCPUs == 0 {
		onlineCPUs = uint64(len(raw.CPUStats.CPUUsage.PercpuUsage))
	}
	if onlineCPUs == 0 {
		onlineCPUs = uint64(runtime.NumCPU())
	}
	if onlineCPUs == 0 {
		onlineCPUs = 1
	}

	snap := &ContainerStatsSnapshot{
		TotalCPUUsage:  raw.CPUStats.CPUUsage.TotalUsage,
		SystemCPUUsage: raw.CPUStats.SystemCPUUsage,
		OnlineCPUs:     onlineCPUs,
		MemLimitBytes:  raw.MemoryStats.Limit,
		PIDs:           raw.PidsStats.Current,
	}

	// CPU % calculation when PreCPUStats is populated by the daemon
	if raw.PreCPUStats.SystemCPUUsage > 0 && raw.CPUStats.SystemCPUUsage > raw.PreCPUStats.SystemCPUUsage &&
		raw.CPUStats.CPUUsage.TotalUsage >= raw.PreCPUStats.CPUUsage.TotalUsage {
		cpuDelta := float64(raw.CPUStats.CPUUsage.TotalUsage - raw.PreCPUStats.CPUUsage.TotalUsage)
		sysDelta := float64(raw.CPUStats.SystemCPUUsage - raw.PreCPUStats.SystemCPUUsage)
		if sysDelta > 0 && cpuDelta > 0 {
			snap.CPUPct = (cpuDelta / sysDelta) * float64(onlineCPUs) * 100.0
		}
	}

	// Working set memory (subtract inactive_file / cache)
	cache := raw.MemoryStats.Stats["inactive_file"]
	if cache == 0 {
		cache = raw.MemoryStats.Stats["cache"]
	}
	if raw.MemoryStats.Usage > cache {
		snap.MemBytes = raw.MemoryStats.Usage - cache
	} else {
		snap.MemBytes = raw.MemoryStats.Usage
	}
	if snap.MemLimitBytes > 0 {
		snap.MemPct = float64(snap.MemBytes) / float64(snap.MemLimitBytes) * 100.0
	}

	for _, n := range raw.Networks {
		snap.NetRxBytes += n.RxBytes
		snap.NetTxBytes += n.TxBytes
	}
	for _, b := range raw.BlkioStats.IoServiceBytesRecursive {
		switch strings.ToLower(b.Op) {
		case "read":
			snap.BlockRead += b.Value
		case "write":
			snap.BlockWrite += b.Value
		}
	}
	return snap, nil
}

type PruneOptions struct {
	PruneContainers     bool `json:"prune_containers"`
	PruneImages         bool `json:"prune_images"`
	IncludeUnusedImages bool `json:"include_unused_images"` // false = dangling only, true = all unused images
	PruneBuildCache     bool `json:"prune_build_cache"`
	UntilHours          int  `json:"until_hours,omitempty"` // e.g. 24 => filters.until=["24h"]
}

type PruneResult struct {
	ContainersDeleted int    `json:"containers_deleted"`
	ImagesDeleted     int    `json:"images_deleted"`
	BuildCacheReclaim uint64 `json:"build_cache_reclaimed,omitempty"`
	SpaceReclaimed    uint64 `json:"space_reclaimed"`
}

func (c *Client) SystemPrune(ctx context.Context) (*PruneResult, error) {
	return c.SystemPruneWithOptions(ctx, PruneOptions{
		PruneContainers: true,
		PruneImages:     true,
	})
}

func buildPruneFilterQuery(filters map[string][]string) string {
	if len(filters) == 0 {
		return ""
	}
	raw, err := json.Marshal(filters)
	if err != nil {
		return ""
	}
	return "?filters=" + url.QueryEscape(string(raw))
}

func (c *Client) SystemPruneWithOptions(ctx context.Context, opts PruneOptions) (*PruneResult, error) {
	res := &PruneResult{}
	untilVal := ""
	if opts.UntilHours > 0 {
		untilVal = fmt.Sprintf("%dh", opts.UntilHours)
	}

	if opts.PruneContainers {
		cFilters := map[string][]string{}
		if untilVal != "" {
			cFilters["until"] = []string{untilVal}
		}
		var cPrune struct {
			ContainersDeleted []string `json:"ContainersDeleted"`
			SpaceReclaimed    uint64   `json:"SpaceReclaimed"`
		}
		if err := c.doJSON(ctx, http.MethodPost, "/containers/prune"+buildPruneFilterQuery(cFilters), nil, &cPrune); err == nil {
			res.ContainersDeleted = len(cPrune.ContainersDeleted)
			res.SpaceReclaimed += cPrune.SpaceReclaimed
		}
	}

	if opts.PruneImages {
		iFilters := map[string][]string{}
		if opts.IncludeUnusedImages {
			iFilters["dangling"] = []string{"false"}
		} else {
			iFilters["dangling"] = []string{"true"}
		}
		if untilVal != "" {
			iFilters["until"] = []string{untilVal}
		}
		var iPrune struct {
			ImagesDeleted  []any  `json:"ImagesDeleted"`
			SpaceReclaimed uint64 `json:"SpaceReclaimed"`
		}
		if err := c.doJSON(ctx, http.MethodPost, "/images/prune"+buildPruneFilterQuery(iFilters), nil, &iPrune); err == nil {
			res.ImagesDeleted = len(iPrune.ImagesDeleted)
			res.SpaceReclaimed += iPrune.SpaceReclaimed
		}
	}

	if opts.PruneBuildCache {
		bFilters := map[string][]string{}
		if untilVal != "" {
			bFilters["until"] = []string{untilVal}
		}
		var bPrune struct {
			SpaceReclaimed uint64 `json:"SpaceReclaimed"`
		}
		if err := c.doJSON(ctx, http.MethodPost, "/build/prune"+buildPruneFilterQuery(bFilters), nil, &bPrune); err == nil {
			res.BuildCacheReclaim = bPrune.SpaceReclaimed
			res.SpaceReclaimed += bPrune.SpaceReclaimed
		}
	}

	return res, nil
}
