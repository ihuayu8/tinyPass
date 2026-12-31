package docker

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/tinypass/tinypass/internal/netutil"
)

const (
	DefaultWireGuardContainerName = "tinypass-wg-mesh"
	DefaultWireGuardInterface     = "tpwg0"
	DefaultWireGuardPort          = 51820
	// DefaultWireGuardMTU uses 1360 instead of 1420 so outer WireGuard UDP frames (<=1420B IPv4 / 1440B IPv6)
	// safely clear PPPoE (1492), cloud VPC/NAT underlay tunnels (1452-1472), and force the host kernel to
	// fragment Docker Swarm's 1400B gossip packets locally rather than suffering silent PMTUD blackholes.
	DefaultWireGuardMTU           = 1360
	MinWireGuardMTU               = 1280
	MaxWireGuardMTU               = 1500
	DefaultWireGuardSubnet        = "10.200.0.0/24"
	wgReadyMarker                 = "TINYPASS_WG_READY"
	wgBootOKMarker                = "TINYPASS_WG_BOOT_OK"
	wgBootUnitName                = "tinypass-wg-mesh.service"
	wgBootLabelKey                = "tinypass.wg.boot_persistent"
)

var (
	validWGIfaceRE  = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,15}$`)
	pingTimeMSRE    = regexp.MustCompile(`time=([0-9]+(?:\.[0-9]+)?)\s*ms`)
	linkMTURE       = regexp.MustCompile(`\bmtu\s+(\d+)\b`)
	validIPv4LineRE = regexp.MustCompile(`\binet\s+(\d+\.\d+\.\d+\.\d+(?:/\d+)?)`)
)

// WireGuardPeerSpec describes one remote WireGuard peer in a cluster mesh.
type WireGuardPeerSpec struct {
	Hostname            string `json:"hostname,omitempty"`
	PublicKey           string `json:"public_key"`
	PresharedKey        string `json:"preshared_key,omitempty"`
	Endpoint            string `json:"endpoint,omitempty"`   // e.g. "13.239.97.149:51820"
	AllowedIPs          string `json:"allowed_ips"`          // e.g. "10.200.0.2/32"
	PersistentKeepalive int    `json:"persistent_keepalive"` // default 25s for NAT traversal
}

// WireGuardSetupRequest is sent from Control Plane to an Agent to manage the node's WireGuard mesh interface.
type WireGuardSetupRequest struct {
	Action        string              `json:"action"` // up | down | status
	InterfaceName string              `json:"interface_name,omitempty"`
	AddressCIDR   string              `json:"address_cidr,omitempty"` // e.g. "10.200.0.1/24"
	ListenPort    int                 `json:"listen_port,omitempty"`
	MTU           int                 `json:"mtu,omitempty"`
	PrivateKey    string              `json:"private_key,omitempty"`
	Peers         []WireGuardPeerSpec `json:"peers,omitempty"`
	VerifyPeers   []string            `json:"verify_peers,omitempty"` // optional peer WireGuard IPs to ICMP ping
}

// WireGuardPeerStatus captures live WireGuard peer handshake, transfer, and optional ping/MTU verification state.
type WireGuardPeerStatus struct {
	PublicKey         string  `json:"public_key"`
	Endpoint          string  `json:"endpoint,omitempty"`
	AllowedIPs        string  `json:"allowed_ips,omitempty"`
	PeerIP            string  `json:"peer_ip,omitempty"`
	LatestHandshake   int64   `json:"latest_handshake"`
	RxBytes           uint64  `json:"rx_bytes"`
	TxBytes           uint64  `json:"tx_bytes"`
	HandshakeRecent   bool    `json:"handshake_recent"`
	PingOK            bool    `json:"ping_ok"`
	PingLatencyMS     float64 `json:"ping_latency_ms,omitempty"`
	MTUProbeSupported bool    `json:"mtu_probe_supported,omitempty"`
	MTUProbeSize      int     `json:"mtu_probe_size,omitempty"`
	MTUProbeOK        bool    `json:"mtu_probe_ok,omitempty"`
	EffectiveMTU      int     `json:"effective_mtu,omitempty"`
}

// RecommendSafeWireGuardMTU computes a safe persistent WireGuard interface MTU from an observed
// effective path MTU (total IPv4 packet size that passes DF ping -M do). Leaves headroom for
// cloud/carrier path variance and Swarm gossip/VXLAN while staying within [1280, DefaultWireGuardMTU].
func RecommendSafeWireGuardMTU(configuredMTU, minEffectiveMTU int) int {
	if minEffectiveMTU <= 0 {
		if configuredMTU > DefaultWireGuardMTU {
			return DefaultWireGuardMTU
		}
		if configuredMTU >= MinWireGuardMTU {
			return configuredMTU
		}
		return DefaultWireGuardMTU
	}
	// Reserve 24-32 bytes of headroom below observed PMTU (e.g. 1392 -> 1360) and align down to 8 bytes.
	target := minEffectiveMTU - 24
	if minEffectiveMTU >= 1392 {
		target = DefaultWireGuardMTU
	} else {
		target = (target / 8) * 8
	}
	if target > DefaultWireGuardMTU {
		target = DefaultWireGuardMTU
	}
	if target < MinWireGuardMTU {
		target = MinWireGuardMTU
	}
	if configuredMTU > 0 && target >= configuredMTU && configuredMTU > MinWireGuardMTU {
		target = configuredMTU - 20
		target = (target / 8) * 8
		if target < MinWireGuardMTU {
			target = MinWireGuardMTU
		}
	}
	return target
}

// WireGuardNodeStatus reports the live WireGuard container and interface state on a single host.
type WireGuardNodeStatus struct {
	Active           bool                  `json:"active"`
	ContainerRunning bool                  `json:"container_running"`
	BootPersistent   bool                  `json:"boot_persistent,omitempty"`
	InterfaceName    string                `json:"interface_name"`
	AddressCIDR      string                `json:"address_cidr,omitempty"`
	IP               string                `json:"ip,omitempty"`
	PublicKey        string                `json:"public_key,omitempty"`
	ListenPort       int                   `json:"listen_port,omitempty"`
	MTU              int                   `json:"mtu,omitempty"`
	Peers            []WireGuardPeerStatus `json:"peers,omitempty"`
	Error            string                `json:"error,omitempty"`
}

// GenerateWireGuardKeyPair creates a WireGuard-compatible Curve25519 keypair (base64 encoded).
func GenerateWireGuardKeyPair() (privateKeyB64 string, publicKeyB64 string, err error) {
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", "", fmt.Errorf("generate random wireguard key: %w", err)
	}
	// Standard WireGuard/Curve25519 clamping matching `wg genkey`.
	raw[0] &= 248
	raw[31] = (raw[31] & 127) | 64
	priv, err := ecdh.X25519().NewPrivateKey(raw[:])
	if err != nil {
		return "", "", fmt.Errorf("derive x25519 key: %w", err)
	}
	return base64.StdEncoding.EncodeToString(raw[:]), base64.StdEncoding.EncodeToString(priv.PublicKey().Bytes()), nil
}

// DeriveWireGuardPublicKey derives the base64 WireGuard public key from a base64 private key.
func DeriveWireGuardPublicKey(privateKeyB64 string) (string, error) {
	raw, err := decodeWireGuardKey(privateKeyB64)
	if err != nil {
		return "", err
	}
	priv, err := ecdh.X25519().NewPrivateKey(raw)
	if err != nil {
		return "", fmt.Errorf("invalid wireguard private key: %w", err)
	}
	return base64.StdEncoding.EncodeToString(priv.PublicKey().Bytes()), nil
}

// GenerateWireGuardPresharedKey creates a 32-byte random base64 WireGuard preshared key.
func GenerateWireGuardPresharedKey() (string, error) {
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(raw[:]), nil
}

func decodeWireGuardKey(keyB64 string) ([]byte, error) {
	keyB64 = strings.TrimSpace(keyB64)
	raw, err := base64.StdEncoding.DecodeString(keyB64)
	if err != nil || len(raw) != 32 {
		return nil, errors.New("invalid wireguard key (expected 32-byte base64)")
	}
	return raw, nil
}

// ValidateWireGuardKey checks that keyB64 is a valid 32-byte base64 WireGuard key.
func ValidateWireGuardKey(keyB64 string) error {
	_, err := decodeWireGuardKey(keyB64)
	return err
}

// NormalizeWireGuardInterface validates and normalizes a Linux WireGuard interface name.
func NormalizeWireGuardInterface(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return DefaultWireGuardInterface, nil
	}
	if !validWGIfaceRE.MatchString(name) {
		return "", fmt.Errorf("invalid wireguard interface name %q", name)
	}
	return name, nil
}

func validateWireGuardEndpoint(ep string) (string, error) {
	ep = strings.TrimSpace(ep)
	if ep == "" {
		return "", nil
	}
	host, portStr, err := net.SplitHostPort(ep)
	if err != nil {
		return "", fmt.Errorf("invalid wireguard endpoint %q", ep)
	}
	ip := netutil.ReachableIP(host)
	if ip == "" {
		return "", fmt.Errorf("invalid wireguard endpoint IP %q", host)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port < 1 || port > 65535 {
		return "", fmt.Errorf("invalid wireguard endpoint port %q", portStr)
	}
	return net.JoinHostPort(ip, strconv.Itoa(port)), nil
}

func validateAllowedIPs(raw string) (string, error) {
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		pfx, err := netip.ParsePrefix(p)
		if err != nil {
			return "", fmt.Errorf("invalid allowed_ips prefix %q", p)
		}
		out = append(out, pfx.String())
	}
	if len(out) == 0 {
		return "", errors.New("allowed_ips is required")
	}
	return strings.Join(out, ", "), nil
}

// RenderWireGuardConf renders a `wg syncconf`-compatible WireGuard configuration (no wg-quick extensions).
func RenderWireGuardConf(req WireGuardSetupRequest) (string, error) {
	if err := ValidateWireGuardKey(req.PrivateKey); err != nil {
		return "", fmt.Errorf("private_key: %w", err)
	}
	port := req.ListenPort
	if port == 0 {
		port = DefaultWireGuardPort
	}
	if port < 1 || port > 65535 {
		return "", fmt.Errorf("invalid listen_port %d", port)
	}
	var b strings.Builder
	b.WriteString("[Interface]\n")
	b.WriteString("PrivateKey = " + strings.TrimSpace(req.PrivateKey) + "\n")
	b.WriteString(fmt.Sprintf("ListenPort = %d\n", port))

	for i, peer := range req.Peers {
		if err := ValidateWireGuardKey(peer.PublicKey); err != nil {
			return "", fmt.Errorf("peer[%d] public_key: %w", i, err)
		}
		allowed, err := validateAllowedIPs(peer.AllowedIPs)
		if err != nil {
			return "", fmt.Errorf("peer[%d] allowed_ips: %w", i, err)
		}
		ep, err := validateWireGuardEndpoint(peer.Endpoint)
		if err != nil {
			return "", fmt.Errorf("peer[%d] endpoint: %w", i, err)
		}
		ka := peer.PersistentKeepalive
		if ka <= 0 {
			ka = 25
		}
		if ka > 300 {
			ka = 300
		}
		b.WriteString("\n[Peer]\n")
		b.WriteString("PublicKey = " + strings.TrimSpace(peer.PublicKey) + "\n")
		if strings.TrimSpace(peer.PresharedKey) != "" {
			if err := ValidateWireGuardKey(peer.PresharedKey); err != nil {
				return "", fmt.Errorf("peer[%d] preshared_key: %w", i, err)
			}
			b.WriteString("PresharedKey = " + strings.TrimSpace(peer.PresharedKey) + "\n")
		}
		if ep != "" {
			b.WriteString("Endpoint = " + ep + "\n")
		}
		b.WriteString("AllowedIPs = " + allowed + "\n")
		b.WriteString(fmt.Sprintf("PersistentKeepalive = %d\n", ka))
	}
	return b.String(), nil
}

// BuildWireGuardContainerScript builds the idempotent POSIX /bin/sh watchdog script executed inside
// the persistent host-network `tinypass-wg-mesh` container.
func BuildWireGuardContainerScript(req WireGuardSetupRequest) (string, error) {
	iface, err := NormalizeWireGuardInterface(req.InterfaceName)
	if err != nil {
		return "", err
	}
	pfx, err := netip.ParsePrefix(strings.TrimSpace(req.AddressCIDR))
	if err != nil || !pfx.Addr().Is4() {
		return "", fmt.Errorf("invalid IPv4 address_cidr %q", req.AddressCIDR)
	}
	mtu := req.MTU
	if mtu == 0 {
		mtu = DefaultWireGuardMTU
	}
	if mtu < 1280 || mtu > 1500 {
		return "", fmt.Errorf("invalid mtu %d (expected 1280-1500)", mtu)
	}
	conf, err := RenderWireGuardConf(req)
	if err != nil {
		return "", err
	}
	confB64 := base64.StdEncoding.EncodeToString([]byte(conf))

	var peerIPs []string
	seenPeer := map[string]bool{}
	for _, p := range req.Peers {
		for _, part := range strings.Split(p.AllowedIPs, ",") {
			if pp, perr := netip.ParsePrefix(strings.TrimSpace(part)); perr == nil && pp.Addr().Is4() {
				ip := pp.Addr().String()
				if !seenPeer[ip] {
					seenPeer[ip] = true
					peerIPs = append(peerIPs, ip)
				}
			}
		}
	}

	var b strings.Builder
	b.WriteString("set -eu\n")
	b.WriteString("umask 077\n")
	b.WriteString("trap 'exit 0' TERM INT\n")
	b.WriteString("command -v wg >/dev/null 2>&1 || { echo 'ERROR: wireguard-tools (wg) not found in image; please update Agent image' >&2; exit 1; }\n")
	b.WriteString("command -v ip >/dev/null 2>&1 || { echo 'ERROR: iproute2 (ip) not found in image; please update Agent image' >&2; exit 1; }\n")
	b.WriteString(fmt.Sprintf("IFACE='%s'\n", iface))
	b.WriteString(fmt.Sprintf("ADDR='%s'\n", pfx.String()))
	b.WriteString(fmt.Sprintf("MTU='%d'\n", mtu))
	b.WriteString("CFG='/tmp/tinypass-wg.conf'\n")
	b.WriteString(fmt.Sprintf("printf '%%s' '%s' | base64 -d > \"$CFG\"\n", confB64))
	b.WriteString("chmod 600 \"$CFG\"\n")
	b.WriteString(`apply_wg() {
  if ! ip link show dev "$IFACE" >/dev/null 2>&1; then
    ip link add dev "$IFACE" type wireguard
  fi
  wg syncconf "$IFACE" "$CFG"
  CUR_IPS=$(ip -4 -o addr show dev "$IFACE" 2>/dev/null | awk '{print $4}' | tr '\n' ' ' | sed 's/[[:space:]]*$//')
  if [ "$CUR_IPS" != "$ADDR" ]; then
    ip -4 addr flush dev "$IFACE" 2>/dev/null || true
    ip addr add "$ADDR" dev "$IFACE"
  fi
  ip link set dev "$IFACE" mtu "$MTU" up
}
apply_wg
echo "` + wgReadyMarker + `"
`)
	if len(peerIPs) > 0 {
		b.WriteString("for p in " + strings.Join(peerIPs, " ") + "; do ping -c 1 -W 1 \"$p\" >/dev/null 2>&1 & done\n")
	}
	b.WriteString(`while true; do
  sleep 30 &
  wait $! || true
  CUR_LINK=$(ip -o link show dev "$IFACE" 2>/dev/null || true)
  CUR_IP=$(ip -4 -o addr show dev "$IFACE" 2>/dev/null | awk '{print $4}' | tr '\n' ' ' | sed 's/[[:space:]]*$//')
  CUR_PORT=$(wg show "$IFACE" listen-port 2>/dev/null || true)
  CUR_MTU=$(printf '%s' "$CUR_LINK" | sed -n 's/.* mtu \([0-9][0-9]*\).*/\1/p')
  case "$CUR_LINK" in
    *UP*) LINK_UP=1 ;;
    *) LINK_UP=0 ;;
  esac
  if [ "$LINK_UP" != "1" ] || [ "$CUR_IP" != "$ADDR" ] || [ "$CUR_MTU" != "$MTU" ] || [ -z "$CUR_PORT" ] || [ "$CUR_PORT" = "0" ]; then
    apply_wg || true
  fi
done
`)
	return b.String(), nil
}

// BuildWireGuardBootUnitFiles renders the host-side WireGuard config, pre-Docker interface setup script,
// and systemd oneshot unit ordered strictly Before=docker.service so that on host reboot the WireGuard
// interface and mesh IP already exist before dockerd initializes Docker Swarm.
func BuildWireGuardBootUnitFiles(req WireGuardSetupRequest) (confContent, upScript, unitContent string, err error) {
	iface, err := NormalizeWireGuardInterface(req.InterfaceName)
	if err != nil {
		return "", "", "", err
	}
	pfx, err := netip.ParsePrefix(strings.TrimSpace(req.AddressCIDR))
	if err != nil || !pfx.Addr().Is4() {
		return "", "", "", fmt.Errorf("invalid IPv4 address_cidr %q", req.AddressCIDR)
	}
	mtu := req.MTU
	if mtu == 0 {
		mtu = DefaultWireGuardMTU
	}
	if mtu < 1280 || mtu > 1500 {
		return "", "", "", fmt.Errorf("invalid mtu %d (expected 1280-1500)", mtu)
	}
	confContent, err = RenderWireGuardConf(req)
	if err != nil {
		return "", "", "", err
	}

	var up strings.Builder
	up.WriteString("#!/bin/sh\n")
	up.WriteString("set -eu\n")
	up.WriteString(fmt.Sprintf("IFACE='%s'\n", iface))
	up.WriteString(fmt.Sprintf("ADDR='%s'\n", pfx.String()))
	up.WriteString(fmt.Sprintf("MTU='%d'\n", mtu))
	up.WriteString(fmt.Sprintf("CFG='/etc/tinypass/wg/%s.conf'\n", iface))
	up.WriteString("modprobe wireguard >/dev/null 2>&1 || true\n")
	up.WriteString(`if ! ip link show dev "$IFACE" >/dev/null 2>&1; then
  ip link add dev "$IFACE" type wireguard
fi
CUR_IPS=$(ip -4 -o addr show dev "$IFACE" 2>/dev/null | awk '{print $4}' | tr '\n' ' ' | sed 's/[[:space:]]*$//')
if [ "$CUR_IPS" != "$ADDR" ]; then
  ip -4 addr flush dev "$IFACE" 2>/dev/null || true
  ip addr add "$ADDR" dev "$IFACE"
fi
ip link set dev "$IFACE" mtu "$MTU" up
if command -v wg >/dev/null 2>&1 && [ -f "$CFG" ]; then
  wg syncconf "$IFACE" "$CFG" || true
fi
`)

	unitContent = fmt.Sprintf(`[Unit]
Description=tinyPass WireGuard Mesh Pre-Docker Interface Setup (%s)
After=network-online.target
Wants=network-online.target
Before=docker.service containerd.service

[Service]
Type=oneshot
RemainAfterExit=yes
ExecStart=/etc/tinypass/wg/%s-up.sh

[Install]
WantedBy=multi-user.target docker.service
`, iface, iface)

	return confContent, up.String(), unitContent, nil
}

// installWireGuardBootUnit best-effort writes and enables tinypass-wg-mesh.service on systemd Linux hosts
// so the WireGuard interface and mesh IP are brought up before dockerd starts on reboot.
func (c *Client) installWireGuardBootUnit(ctx context.Context, img string, req WireGuardSetupRequest) bool {
	iface, err := NormalizeWireGuardInterface(req.InterfaceName)
	if err != nil {
		return false
	}
	confContent, upScript, unitContent, err := BuildWireGuardBootUnitFiles(req)
	if err != nil {
		return false
	}
	confB64 := base64.StdEncoding.EncodeToString([]byte(confContent))
	upB64 := base64.StdEncoding.EncodeToString([]byte(upScript))
	unitB64 := base64.StdEncoding.EncodeToString([]byte(unitContent))

	installScript := fmt.Sprintf(`set -eu
umask 077
if [ ! -d /host-etc/systemd/system ]; then
  exit 0
fi
mkdir -p /host-etc/tinypass/wg
chmod 700 /host-etc/tinypass/wg
printf '%%s' '%s' | base64 -d > '/host-etc/tinypass/wg/%s.conf'
chmod 600 '/host-etc/tinypass/wg/%s.conf'
printf '%%s' '%s' | base64 -d > '/host-etc/tinypass/wg/%s-up.sh'
chmod 700 '/host-etc/tinypass/wg/%s-up.sh'
umask 022
printf '%%s' '%s' | base64 -d > '/host-etc/systemd/system/%s'
chmod 644 '/host-etc/systemd/system/%s'
mkdir -p /host-etc/systemd/system/multi-user.target.wants /host-etc/systemd/system/docker.service.wants
ln -sf '/etc/systemd/system/%s' '/host-etc/systemd/system/multi-user.target.wants/%s'
ln -sf '/etc/systemd/system/%s' '/host-etc/systemd/system/docker.service.wants/%s'
echo '%s'
`, confB64, iface, iface, upB64, iface, iface, unitB64, wgBootUnitName, wgBootUnitName, wgBootUnitName, wgBootUnitName, wgBootUnitName, wgBootUnitName, wgBootOKMarker)

	bCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	cid, err := c.CreateAndStartContainer(bCtx, RunSpec{
		Name:          fmt.Sprintf("tinypass-wg-boot-%d", time.Now().UnixNano()),
		Image:         img,
		Entrypoint:    []string{"/bin/sh"},
		Cmd:           []string{"-c", installScript},
		Binds:         []string{"/etc:/host-etc"},
		RestartPolicy: "no",
	})
	if err != nil {
		return false
	}
	defer func() {
		rmCtx, rmCancel := context.WithTimeout(context.Background(), 3*time.Second)
		_ = c.RemoveContainer(rmCtx, cid, true)
		rmCancel()
	}()
	_, _ = c.WaitContainer(bCtx, cid)
	ok := false
	_ = c.StreamContainerLogs(bCtx, cid, 20, false, func(line string) {
		if strings.Contains(line, wgBootOKMarker) {
			ok = true
		}
	})
	return ok
}

func (c *Client) removeWireGuardBootUnit(ctx context.Context, img, iface string) {
	iface, err := NormalizeWireGuardInterface(iface)
	if err != nil {
		return
	}
	cleanupScript := fmt.Sprintf(`set -eu
rm -f '/host-etc/systemd/system/multi-user.target.wants/%s' \
      '/host-etc/systemd/system/docker.service.wants/%s' \
      '/host-etc/systemd/system/%s' \
      '/host-etc/tinypass/wg/%s.conf' \
      '/host-etc/tinypass/wg/%s-up.sh' 2>/dev/null || true
`, wgBootUnitName, wgBootUnitName, wgBootUnitName, iface, iface)

	bCtx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	cid, err := c.CreateAndStartContainer(bCtx, RunSpec{
		Name:          fmt.Sprintf("tinypass-wg-boot-rm-%d", time.Now().UnixNano()),
		Image:         img,
		Entrypoint:    []string{"/bin/sh"},
		Cmd:           []string{"-c", cleanupScript},
		Binds:         []string{"/etc:/host-etc"},
		RestartPolicy: "no",
	})
	if err != nil {
		return
	}
	defer func() {
		rmCtx, rmCancel := context.WithTimeout(context.Background(), 3*time.Second)
		_ = c.RemoveContainer(rmCtx, cid, true)
		rmCancel()
	}()
	_, _ = c.WaitContainer(bCtx, cid)
}

// BuildManualWireGuardCommand produces a single copy-pasteable `docker run` fallback command for
// hosts whose tinyPass Agent is offline or outdated.
func BuildManualWireGuardCommand(image string, req WireGuardSetupRequest) (string, error) {
	image = strings.TrimSpace(image)
	if image == "" {
		image = "huayu8/tinypass:latest"
	}
	script, err := BuildWireGuardContainerScript(req)
	if err != nil {
		return "", err
	}
	iface, err := NormalizeWireGuardInterface(req.InterfaceName)
	if err != nil {
		return "", err
	}
	scriptB64 := base64.StdEncoding.EncodeToString([]byte(script))
	return fmt.Sprintf(
		"docker rm -f %s >/dev/null 2>&1 || true; docker run -d --name %s --network host --cap-add NET_ADMIN --cap-add SYS_MODULE --restart unless-stopped -l tinypass.managed=true -l tinypass.internal=wg-mesh -l tinypass.wg.interface=%s --entrypoint /bin/sh %s -c 'printf %%s %s | base64 -d | sh'",
		DefaultWireGuardContainerName,
		DefaultWireGuardContainerName,
		iface,
		image,
		scriptB64,
	), nil
}

func (c *Client) resolveWireGuardImage(ctx context.Context, fallbackImage string) string {
	if self, err := c.InspectSelfContainer(ctx); err == nil && self != nil && strings.TrimSpace(self.Config.Image) != "" {
		return strings.TrimSpace(self.Config.Image)
	}
	if img := strings.TrimSpace(fallbackImage); img != "" {
		return img
	}
	return "huayu8/tinypass:latest"
}

// ApplyWireGuardMesh idempotently deploys or zero-downtime updates the standalone persistent
// `tinypass-wg-mesh` container on this host and verifies the kernel WireGuard interface is up.
func (c *Client) ApplyWireGuardMesh(ctx context.Context, fallbackImage string, req WireGuardSetupRequest) (*WireGuardNodeStatus, error) {
	iface, err := NormalizeWireGuardInterface(req.InterfaceName)
	if err != nil {
		return nil, err
	}
	req.InterfaceName = iface
	script, err := BuildWireGuardContainerScript(req)
	if err != nil {
		return nil, err
	}
	img := c.resolveWireGuardImage(ctx, fallbackImage)

	// Best-effort install a host systemd pre-Docker oneshot unit so on reboot tpwg0 and its IPv4
	// address are created strictly Before=docker.service (preventing Docker Swarm from booting before
	// the WireGuard interface exists and falling back to 127.0.0.1 / dropping workers).
	bootPersistent := c.installWireGuardBootUnit(ctx, img, req)

	// Recreate container cleanly without tearing down tpwg0 so active Swarm/VXLAN links stay uninterrupted.
	_ = c.StopContainer(ctx, DefaultWireGuardContainerName, 2)
	_ = c.RemoveContainer(ctx, DefaultWireGuardContainerName, true)

	mtuVal := req.MTU
	if mtuVal == 0 {
		mtuVal = DefaultWireGuardMTU
	}
	labels := map[string]string{
		"tinypass.managed":      "true",
		"tinypass.internal":     "wg-mesh",
		"tinypass.wg.interface": iface,
		"tinypass.wg.mtu":       strconv.Itoa(mtuVal),
	}
	if bootPersistent {
		labels[wgBootLabelKey] = "true"
	}

	spec := RunSpec{
		Name:          DefaultWireGuardContainerName,
		Image:         img,
		Entrypoint:    []string{"/bin/sh"},
		Cmd:           []string{"-c", script},
		NetworkMode:   "host",
		CapAdd:        []string{"NET_ADMIN", "SYS_MODULE"},
		RestartPolicy: "unless-stopped",
		Labels:        labels,
	}
	cid, err := c.CreateAndStartContainer(ctx, spec)
	if err != nil {
		// Retry with NET_ADMIN alone on stricter container runtimes that disallow SYS_MODULE.
		spec.CapAdd = []string{"NET_ADMIN"}
		cid, err = c.CreateAndStartContainer(ctx, spec)
		if err != nil {
			return nil, fmt.Errorf("start %s container: %w", DefaultWireGuardContainerName, err)
		}
	}

	// Wait up to 6s for TINYPASS_WG_READY marker or detect early startup failure with exact stderr.
	deadline := time.Now().Add(6 * time.Second)
	ready := false
	for time.Now().Before(deadline) {
		var lines []string
		_ = c.StreamContainerLogs(ctx, cid, 40, false, func(line string) {
			lines = append(lines, strings.TrimSpace(line))
		})
		for _, ln := range lines {
			if strings.Contains(ln, wgReadyMarker) {
				ready = true
				break
			}
		}
		if ready {
			break
		}
		if info, ierr := c.InspectContainer(ctx, cid); ierr == nil && info != nil && !info.State.Running {
			errMsg := strings.Join(lines, " | ")
			_ = c.RemoveContainer(ctx, cid, true)
			return nil, formatWireGuardStartupError(errMsg)
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(250 * time.Millisecond):
		}
	}
	if !ready {
		var lines []string
		_ = c.StreamContainerLogs(ctx, cid, 40, false, func(line string) {
			lines = append(lines, strings.TrimSpace(line))
		})
		return nil, formatWireGuardStartupError("timed out waiting for WireGuard interface startup: " + strings.Join(lines, " | "))
	}

	return c.InspectWireGuardStatus(ctx, iface, req.VerifyPeers)
}

func formatWireGuardStartupError(raw string) error {
	low := strings.ToLower(raw)
	switch {
	case strings.Contains(low, "not found in image"):
		return fmt.Errorf("当前节点 Agent 镜像未内置 wireguard-tools，请先执行「一键更新版本」升级所有节点 Agent（%s）", raw)
	case strings.Contains(low, "operation not supported"):
		return fmt.Errorf("宿主机内核不支持 WireGuard（需要 Linux 5.6+ 或已安装 wireguard 内核模块）：%s", raw)
	case strings.Contains(low, "address already in use"):
		return fmt.Errorf("WireGuard UDP 监听端口已被占用，请更换监听端口后重试：%s", raw)
	case strings.Contains(low, "operation not permitted"):
		return fmt.Errorf("Docker 拒绝赋予 NET_ADMIN 权限，无法创建 WireGuard 虚拟网卡：%s", raw)
	default:
		if strings.TrimSpace(raw) == "" {
			return errors.New("WireGuard 容器启动失败且无输出")
		}
		return fmt.Errorf("WireGuard 启动失败: %s", raw)
	}
}

// TeardownWireGuardMesh deletes the host WireGuard interface, removes the `tinypass-wg-mesh` container,
// and cleans up any host systemd pre-Docker boot unit installed for it.
func (c *Client) TeardownWireGuardMesh(ctx context.Context, fallbackImage, ifaceName string) error {
	iface, err := NormalizeWireGuardInterface(ifaceName)
	if err != nil {
		return err
	}
	img := c.resolveWireGuardImage(ctx, fallbackImage)
	c.removeWireGuardBootUnit(ctx, img, iface)

	deleted := false
	if info, ierr := c.InspectContainer(ctx, DefaultWireGuardContainerName); ierr == nil && info != nil && info.State.Running {
		if _, _, eerr := c.ExecCommandOutput(ctx, info.ID, []string{"/bin/sh", "-c", fmt.Sprintf("ip link del dev '%s' 2>/dev/null || true", iface)}); eerr == nil {
			deleted = true
		}
	}
	_ = c.StopContainer(ctx, DefaultWireGuardContainerName, 2)
	_ = c.RemoveContainer(ctx, DefaultWireGuardContainerName, true)

	if !deleted {
		pCtx, cancel := context.WithTimeout(ctx, 6*time.Second)
		defer cancel()
		cid, cerr := c.CreateAndStartContainer(pCtx, RunSpec{
			Name:          fmt.Sprintf("tinypass-wg-down-%d", time.Now().UnixNano()),
			Image:         img,
			Entrypoint:    []string{"/bin/sh"},
			Cmd:           []string{"-c", fmt.Sprintf("ip link del dev '%s' 2>/dev/null || true", iface)},
			NetworkMode:   "host",
			CapAdd:        []string{"NET_ADMIN"},
			RestartPolicy: "no",
		})
		if cerr == nil {
			_, _ = c.WaitContainer(pCtx, cid)
			_ = c.RemoveContainer(pCtx, cid, true)
		}
	}
	return nil
}

// InspectWireGuardStatus queries live WireGuard interface state, peer handshakes, traffic counters,
// and optional parallel ICMP ping RTTs to verifyPeers from inside `tinypass-wg-mesh`.
func (c *Client) InspectWireGuardStatus(ctx context.Context, ifaceName string, verifyPeers []string) (*WireGuardNodeStatus, error) {
	iface, err := NormalizeWireGuardInterface(ifaceName)
	if err != nil {
		return nil, err
	}
	status := &WireGuardNodeStatus{InterfaceName: iface}
	info, err := c.InspectContainer(ctx, DefaultWireGuardContainerName)
	if err != nil || info == nil || !info.State.Running {
		return status, nil
	}
	status.ContainerRunning = true
	if info.Config.Labels != nil && info.Config.Labels[wgBootLabelKey] == "true" {
		status.BootPersistent = true
	}

	// Filter verifyPeers strictly to valid IPv4 addresses to keep shell command completely safe.
	var cleanPeers []string
	seen := map[string]bool{}
	for _, raw := range verifyPeers {
		if ip := netutil.ReachableIP(raw); ip != "" && !strings.Contains(ip, ":") && !seen[ip] {
			seen[ip] = true
			cleanPeers = append(cleanPeers, ip)
		}
	}

	var script strings.Builder
	script.WriteString(fmt.Sprintf("echo '===ADDR==='; ip -4 -o addr show dev '%s' 2>/dev/null || true\n", iface))
	script.WriteString(fmt.Sprintf("echo '===LINK==='; ip -o link show dev '%s' 2>/dev/null || true\n", iface))
	script.WriteString(fmt.Sprintf("echo '===DUMP==='; wg show '%s' dump 2>/dev/null || true\n", iface))
	if len(cleanPeers) > 0 {
		script.WriteString("echo '===PING==='\n")
		// Run peer pings in parallel inside one exec so verifying all nodes finishes within ~2s.
		script.WriteString("TMPD=$(mktemp -d)\n")
		for idx, pip := range cleanPeers {
			script.WriteString(fmt.Sprintf("(OUT=$(ping -c 1 -W 2 '%s' 2>&1) && echo 'PING %s OK '\"$(echo \"$OUT\" | tr '\\n' ' ')\" || echo 'PING %s FAIL') > \"$TMPD/p%d\" &\n", pip, pip, pip, idx))
		}
		script.WriteString("wait\ncat \"$TMPD\"/p* 2>/dev/null || true\n")
		// Run DF large-packet PMTU probe (ping -M do) against reachable peers to catch PMTUD blackholes
		// (e.g. tpwg0 configured at 1420 over a 1392 effective path MTU).
		script.WriteString("echo '===MTUPROBE==='\n")
		script.WriteString(fmt.Sprintf("CUR_MTU=$(ip -o link show dev '%s' 2>/dev/null | sed -n 's/.* mtu \\([0-9][0-9]*\\).*/\\1/p')\n", iface))
		script.WriteString("[ -n \"$CUR_MTU\" ] || CUR_MTU=1360\n")
		script.WriteString("if ping -M do -c 1 -W 1 -s 8 127.0.0.1 >/dev/null 2>&1; then\n")
		for idx, pip := range cleanPeers {
			script.WriteString(fmt.Sprintf(`(
  if grep -q 'PING %s OK' "$TMPD/p%d" 2>/dev/null; then
    PAY=$((CUR_MTU - 28))
    if [ "$PAY" -ge 1200 ] && ping -M do -c 1 -W 1 -s "$PAY" '%s' >/dev/null 2>&1; then
      echo "MTUPROBE %s OK $CUR_MTU $CUR_MTU"
    else
      EFF=0
      for CAND in 1392 1380 1360 1340 1320 1280; do
        if [ "$CAND" -lt "$CUR_MTU" ]; then
          CPAY=$((CAND - 28))
          if ping -M do -c 1 -W 1 -s "$CPAY" '%s' >/dev/null 2>&1; then
            EFF=$CAND
            break
          fi
        fi
      done
      echo "MTUPROBE %s FAIL $CUR_MTU $EFF"
    fi
  fi
) > "$TMPD/m%d" &
`, pip, idx, pip, pip, pip, pip, idx))
		}
		script.WriteString("wait\ncat \"$TMPD\"/m* 2>/dev/null || true\n")
		script.WriteString("else\necho 'MTUPROBE_UNSUPPORTED'\nfi\n")
		script.WriteString("rm -rf \"$TMPD\"\n")
	}

	out, _, err := c.ExecCommandOutput(ctx, info.ID, []string{"/bin/sh", "-c", script.String()})
	if err != nil {
		status.Error = err.Error()
		return status, nil
	}
	parseWireGuardInspectOutput(out, status, time.Now().Unix())
	return status, nil
}

func parseWireGuardInspectOutput(out string, status *WireGuardNodeStatus, nowUnix int64) {
	section := ""
	pingResults := map[string]struct {
		ok bool
		ms float64
	}{}
	mtuResults := map[string]struct {
		supported bool
		ok        bool
		size      int
		effective int
	}{}
	dumpLines := 0

	for _, rawLine := range strings.Split(out, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		switch line {
		case "===ADDR===", "===LINK===", "===DUMP===", "===PING===", "===MTUPROBE===":
			section = line
			continue
		}

		switch section {
		case "===ADDR===":
			if m := validIPv4LineRE.FindStringSubmatch(line); len(m) == 2 && status.AddressCIDR == "" {
				status.AddressCIDR = m[1]
				if pfx, err := netip.ParsePrefix(m[1]); err == nil {
					status.IP = pfx.Addr().String()
				} else if ip := netutil.ReachableIP(m[1]); ip != "" {
					status.IP = ip
				}
			}
		case "===LINK===":
			if m := linkMTURE.FindStringSubmatch(line); len(m) == 2 {
				if mtu, err := strconv.Atoi(m[1]); err == nil {
					status.MTU = mtu
				}
			}
			if strings.Contains(line, "UP") {
				status.Active = true
			}
		case "===DUMP===":
			fields := strings.Split(line, "\t")
			if dumpLines == 0 {
				// Interface line: private-key, public-key, listen-port, fwmark
				if len(fields) >= 3 {
					status.PublicKey = strings.TrimSpace(fields[1])
					if p, err := strconv.Atoi(strings.TrimSpace(fields[2])); err == nil {
						status.ListenPort = p
					}
					status.Active = true
				}
			} else if len(fields) >= 7 {
				// Peer line: public-key, preshared-key, endpoint, allowed-ips, latest-handshake, transfer-rx, transfer-tx, persistent-keepalive
				ep := strings.TrimSpace(fields[2])
				if ep == "(none)" {
					ep = ""
				}
				allowed := strings.TrimSpace(fields[3])
				hs, _ := strconv.ParseInt(strings.TrimSpace(fields[4]), 10, 64)
				rx, _ := strconv.ParseUint(strings.TrimSpace(fields[5]), 10, 64)
				tx, _ := strconv.ParseUint(strings.TrimSpace(fields[6]), 10, 64)
				peerIP := ""
				for _, part := range strings.Split(allowed, ",") {
					if pfx, err := netip.ParsePrefix(strings.TrimSpace(part)); err == nil && pfx.Addr().Is4() {
						peerIP = pfx.Addr().String()
						break
					}
				}
				recent := hs > 0 && nowUnix-hs <= 180
				status.Peers = append(status.Peers, WireGuardPeerStatus{
					PublicKey:       strings.TrimSpace(fields[0]),
					Endpoint:        ep,
					AllowedIPs:      allowed,
					PeerIP:          peerIP,
					LatestHandshake: hs,
					RxBytes:         rx,
					TxBytes:         tx,
					HandshakeRecent: recent,
				})
			}
			dumpLines++
		case "===PING===":
			// Format: "PING 10.200.0.2 OK ..." or "PING 10.200.0.2 FAIL"
			parts := strings.Fields(line)
			if len(parts) >= 3 && parts[0] == "PING" {
				pip := parts[1]
				if parts[2] == "OK" {
					ms := 0.0
					if m := pingTimeMSRE.FindStringSubmatch(line); len(m) == 2 {
						ms, _ = strconv.ParseFloat(m[1], 64)
					}
					pingResults[pip] = struct {
						ok bool
						ms float64
					}{ok: true, ms: ms}
				} else {
					pingResults[pip] = struct {
						ok bool
						ms float64
					}{ok: false}
				}
			}
		case "===MTUPROBE===":
			// Format: "MTUPROBE 10.200.0.2 OK 1360 1360" or "MTUPROBE 10.200.0.2 FAIL 1420 1392"
			parts := strings.Fields(line)
			if len(parts) >= 5 && parts[0] == "MTUPROBE" {
				pip := parts[1]
				sz, _ := strconv.Atoi(parts[3])
				eff, _ := strconv.Atoi(parts[4])
				mtuResults[pip] = struct {
					supported bool
					ok        bool
					size      int
					effective int
				}{
					supported: true,
					ok:        parts[2] == "OK",
					size:      sz,
					effective: eff,
				}
			}
		}
	}

	for i := range status.Peers {
		if pr, ok := pingResults[status.Peers[i].PeerIP]; ok {
			status.Peers[i].PingOK = pr.ok
			status.Peers[i].PingLatencyMS = pr.ms
		}
		if mr, ok := mtuResults[status.Peers[i].PeerIP]; ok {
			status.Peers[i].MTUProbeSupported = mr.supported
			status.Peers[i].MTUProbeOK = mr.ok
			status.Peers[i].MTUProbeSize = mr.size
			status.Peers[i].EffectiveMTU = mr.effective
		}
	}
}
