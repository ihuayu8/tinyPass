package config

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Mode determines whether tinyPass runs as control plane or remote node agent.
type Mode string

const (
	ModeServer Mode = "server"
	ModeAgent  Mode = "agent"
)

// Config holds all runtime settings for tinyPass.
type Config struct {
	Mode Mode

	DataDir      string
	DBDSN        string // empty or sqlite://... or postgres://...
	SecretKey    string
	PanelAddr    string
	HTTPAddr     string
	HTTPSAddr    string
	EnableProxy  bool
	ACMEEmail    string
	ACMEStaging  bool
	DockerSocket string
	NetworkName  string
	BuildWorkers int
	PublicURL    string
	AgentImage   string

	// Agent-specific settings
	ServerURL     string
	NodeToken     string
	NodeName      string
	SwarmMode     string // public | private | "" (optional auto-init on first startup)
	SwarmMember   bool
	ClusterNodeID string
	EdgeUpstreams []string
}

// Load parses environment variables and ensures persistent directories & secret key exist.
func Load() (*Config, error) {
	mode := Mode(strings.ToLower(getEnv("TINYPASS_MODE", "server")))
	if mode != ModeServer && mode != ModeAgent {
		return nil, fmt.Errorf("invalid TINYPASS_MODE %q: must be 'server' or 'agent'", mode)
	}

	dataDir := getEnv("TINYPASS_DATA_DIR", defaultDataDir())
	if err := ensureDirs(dataDir); err != nil {
		return nil, fmt.Errorf("prepare data dir %s: %w", dataDir, err)
	}

	secretKey := os.Getenv("TINYPASS_SECRET_KEY")
	if secretKey == "" && mode == ModeServer {
		var err error
		secretKey, err = loadOrCreateSecretKey(filepath.Join(dataDir, ".secret_key"))
		if err != nil {
			return nil, fmt.Errorf("load secret key: %w", err)
		}
	}

	hostname, _ := os.Hostname()
	if hostname == "" {
		hostname = "local-node"
	}

	cfg := &Config{
		Mode:         mode,
		DataDir:      dataDir,
		DBDSN:        strings.TrimSpace(os.Getenv("TINYPASS_DB_DSN")),
		SecretKey:    secretKey,
		PanelAddr:    getEnv("TINYPASS_PANEL_ADDR", ":8080"),
		HTTPAddr:     getEnv("TINYPASS_HTTP_ADDR", ":80"),
		HTTPSAddr:    getEnv("TINYPASS_HTTPS_ADDR", ":443"),
		EnableProxy:  getEnvBool("TINYPASS_ENABLE_PROXY", true),
		ACMEEmail:    strings.TrimSpace(os.Getenv("TINYPASS_ACME_EMAIL")),
		ACMEStaging:  getEnvBool("TINYPASS_ACME_STAGING", false),
		DockerSocket: getEnv("TINYPASS_DOCKER_SOCKET", "/var/run/docker.sock"),
		NetworkName:  getEnv("TINYPASS_NETWORK", "tinypass-net"),
		BuildWorkers: getEnvInt("TINYPASS_BUILD_WORKERS", 1),
		PublicURL:    strings.TrimRight(strings.TrimSpace(os.Getenv("TINYPASS_PUBLIC_URL")), "/"),
		AgentImage:   getEnv("TINYPASS_AGENT_IMAGE", "huayu8/tinypass:latest"),
		ServerURL:     strings.TrimRight(strings.TrimSpace(os.Getenv("TINYPASS_SERVER_URL")), "/"),
		NodeToken:     strings.TrimSpace(os.Getenv("TINYPASS_NODE_TOKEN")),
		NodeName:      getEnv("TINYPASS_NODE_NAME", hostname),
		SwarmMode:     normalizeSwarmMode(os.Getenv("TINYPASS_SWARM_MODE")),
		SwarmMember:   getEnvBool("TINYPASS_SWARM_MEMBER", false),
		ClusterNodeID: strings.TrimSpace(os.Getenv("TINYPASS_CLUSTER_NODE_ID")),
		EdgeUpstreams: parseCSVEnv("TINYPASS_EDGE_UPSTREAMS"),
	}

	if cfg.BuildWorkers < 1 {
		cfg.BuildWorkers = 1
	}

	return cfg, nil
}

func defaultDataDir() string {
	const systemDir = "/var/lib/tinypass"
	if err := os.MkdirAll(systemDir, 0o755); err == nil {
		return systemDir
	}
	return "./data"
}

func ensureDirs(base string) error {
	subdirs := []string{
		base,
		filepath.Join(base, "stacks"),
		filepath.Join(base, "builds"),
		filepath.Join(base, "logs", "deployments"),
		filepath.Join(base, "certs"),
	}
	for _, d := range subdirs {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return err
		}
	}
	return nil
}

func loadOrCreateSecretKey(path string) (string, error) {
	// Apply pending control-plane restore secret key atomically on startup before opening the store.
	pendingPath := path + ".pending_restore"
	if raw, err := os.ReadFile(pendingPath); err == nil {
		if k := strings.TrimSpace(string(raw)); len(k) >= 32 {
			if werr := os.WriteFile(path, []byte(k+"\n"), 0o600); werr == nil {
				_ = os.Remove(pendingPath)
			}
		}
	}
	if raw, err := os.ReadFile(path); err == nil {
		k := strings.TrimSpace(string(raw))
		if len(k) >= 32 {
			return k, nil
		}
	}
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	key := hex.EncodeToString(buf)
	if err := os.WriteFile(path, []byte(key+"\n"), 0o600); err != nil {
		return "", err
	}
	return key, nil
}

func getEnv(k, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(k)); v != "" {
		return v
	}
	return fallback
}

func getEnvBool(k string, fallback bool) bool {
	v := strings.TrimSpace(os.Getenv(k))
	if v == "" {
		return fallback
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		return fallback
	}
	return b
}

func getEnvInt(k string, fallback int) int {
	v := strings.TrimSpace(os.Getenv(k))
	if v == "" {
		return fallback
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return fallback
	}
	return n
}

func parseCSVEnv(k string) []string {
	raw := strings.TrimSpace(os.Getenv(k))
	if raw == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if v := strings.TrimSpace(p); v != "" {
			out = append(out, v)
		}
	}
	return out
}

func normalizeSwarmMode(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "public":
		return "public"
	case "private":
		return "private"
	default:
		return ""
	}
}
