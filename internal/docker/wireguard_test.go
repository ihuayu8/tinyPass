package docker

import (
	"encoding/base64"
	"encoding/hex"
	"strings"
	"testing"
)

func TestGenerateWireGuardKeyPairAndRFC7748Vector(t *testing.T) {
	priv, pub, err := GenerateWireGuardKeyPair()
	if err != nil {
		t.Fatalf("GenerateWireGuardKeyPair failed: %v", err)
	}
	if err := ValidateWireGuardKey(priv); err != nil {
		t.Fatalf("invalid private key: %v", err)
	}
	if err := ValidateWireGuardKey(pub); err != nil {
		t.Fatalf("invalid public key: %v", err)
	}
	derived, err := DeriveWireGuardPublicKey(priv)
	if err != nil {
		t.Fatalf("DeriveWireGuardPublicKey failed: %v", err)
	}
	if derived != pub {
		t.Fatalf("derived public key mismatch: got %q want %q", derived, pub)
	}

	// RFC 7748 Section 6.1 test vector for Alice's keypair.
	alicePrivRaw, _ := hex.DecodeString("77076d0a7318a57d3c16c17251b26645df4c2f87ebc0992ab177fba51db92c2a")
	alicePubRaw, _ := hex.DecodeString("8520f0098930a754748b7ddcb43ef75a0dbf3a0d26381af4eba4a98eaa9b4e6a")
	gotPub, err := DeriveWireGuardPublicKey(base64.StdEncoding.EncodeToString(alicePrivRaw))
	if err != nil {
		t.Fatalf("RFC7748 derive failed: %v", err)
	}
	wantPub := base64.StdEncoding.EncodeToString(alicePubRaw)
	if gotPub != wantPub {
		t.Fatalf("RFC7748 public key mismatch: got %q want %q", gotPub, wantPub)
	}
}

func TestRenderWireGuardConfAndScriptValidation(t *testing.T) {
	priv1, _, _ := GenerateWireGuardKeyPair()
	_, pub2, _ := GenerateWireGuardKeyPair()
	psk, _ := GenerateWireGuardPresharedKey()

	req := WireGuardSetupRequest{
		Action:        "up",
		InterfaceName: "tpwg0",
		AddressCIDR:   "10.200.0.1/24",
		ListenPort:    51820,
		MTU:           1420,
		PrivateKey:    priv1,
		Peers: []WireGuardPeerSpec{
			{
				Hostname:            "worker-1",
				PublicKey:           pub2,
				PresharedKey:        psk,
				Endpoint:            "13.239.97.149:51820",
				AllowedIPs:          "10.200.0.2/32",
				PersistentKeepalive: 25,
			},
		},
	}

	conf, err := RenderWireGuardConf(req)
	if err != nil {
		t.Fatalf("RenderWireGuardConf failed: %v", err)
	}
	if strings.Contains(conf, "Address =") || strings.Contains(conf, "MTU =") {
		t.Fatalf("wg syncconf config must not contain wg-quick fields:\n%s", conf)
	}
	if !strings.Contains(conf, "ListenPort = 51820") || !strings.Contains(conf, "Endpoint = 13.239.97.149:51820") {
		t.Fatalf("unexpected wg conf:\n%s", conf)
	}

	script, err := BuildWireGuardContainerScript(req)
	if err != nil {
		t.Fatalf("BuildWireGuardContainerScript failed: %v", err)
	}
	for _, want := range []string{"wg syncconf", wgReadyMarker, "wg show \"$IFACE\" listen-port", "CUR_LINK", "CUR_MTU"} {
		if !strings.Contains(script, want) {
			t.Fatalf("expected container script to contain %q:\n%s", want, script)
		}
	}

	confBoot, upScript, unitContent, err := BuildWireGuardBootUnitFiles(req)
	if err != nil {
		t.Fatalf("BuildWireGuardBootUnitFiles failed: %v", err)
	}
	if confBoot != conf {
		t.Fatalf("boot conf mismatch")
	}
	for _, want := range []string{"IFACE='tpwg0'", "ADDR='10.200.0.1/24'", "ip link add dev \"$IFACE\" type wireguard", "wg syncconf"} {
		if !strings.Contains(upScript, want) {
			t.Fatalf("expected boot upScript to contain %q:\n%s", want, upScript)
		}
	}
	for _, want := range []string{"Before=docker.service containerd.service", "After=network-online.target", "Type=oneshot", "ExecStart=/etc/tinypass/wg/tpwg0-up.sh"} {
		if !strings.Contains(unitContent, want) {
			t.Fatalf("expected systemd unit to contain %q:\n%s", want, unitContent)
		}
	}

	// Reject shell injection via interface name.
	bad := req
	bad.InterfaceName = "wg0;rm -rf /"
	if _, err := BuildWireGuardContainerScript(bad); err == nil {
		t.Fatalf("expected invalid interface name to be rejected")
	}
}

func TestParseWireGuardInspectOutput(t *testing.T) {
	sample := `===ADDR===
4: tpwg0    inet 10.200.0.1/24 scope global tpwg0\       valid_lft forever preferred_lft forever
===LINK===
4: tpwg0: <POINTOPOINT,NOARP,UP,LOWER_UP> mtu 1420 qdisc noqueue state UNKNOWN mode DEFAULT group default qlen 1000\    link/none
===DUMP===
PRIVKEY	PUBKEY_SELF	51820	off
PUBKEY_PEER1	PSK1	13.239.97.149:51820	10.200.0.2/32	1700000100	1024	2048	25
PUBKEY_PEER2	PSK2	(none)	10.200.0.3/32	0	0	0	25
===PING===
PING 10.200.0.2 OK 64 bytes from 10.200.0.2: seq=0 ttl=64 time=0.482 ms
PING 10.200.0.3 FAIL
`
	st := &WireGuardNodeStatus{InterfaceName: "tpwg0", ContainerRunning: true}
	parseWireGuardInspectOutput(sample, st, 1700000120)
	if !st.Active || st.IP != "10.200.0.1" || st.AddressCIDR != "10.200.0.1/24" || st.MTU != 1420 || st.ListenPort != 51820 {
		t.Fatalf("unexpected status summary: %+v", st)
	}
	if len(st.Peers) != 2 {
		t.Fatalf("expected 2 peers, got %d", len(st.Peers))
	}
	if !st.Peers[0].HandshakeRecent || !st.Peers[0].PingOK || st.Peers[0].PingLatencyMS < 0.4 || st.Peers[0].PeerIP != "10.200.0.2" {
		t.Fatalf("unexpected peer[0]: %+v", st.Peers[0])
	}
	if st.Peers[1].HandshakeRecent || st.Peers[1].PingOK || st.Peers[1].Endpoint != "" {
		t.Fatalf("unexpected peer[1]: %+v", st.Peers[1])
	}
}

func TestWireGuardDefaultMTUAndDFProbeParsing(t *testing.T) {
	if DefaultWireGuardMTU != 1360 {
		t.Fatalf("expected DefaultWireGuardMTU=1360, got %d", DefaultWireGuardMTU)
	}
	if got := RecommendSafeWireGuardMTU(1420, 1392); got != 1360 {
		t.Fatalf("expected RecommendSafeWireGuardMTU(1420, 1392)=1360, got %d", got)
	}
	if got := RecommendSafeWireGuardMTU(1360, 1340); got != 1312 {
		t.Fatalf("expected RecommendSafeWireGuardMTU(1360, 1340)=1312, got %d", got)
	}
	if got := RecommendSafeWireGuardMTU(1360, 1280); got != 1280 {
		t.Fatalf("expected RecommendSafeWireGuardMTU(1360, 1280)=1280, got %d", got)
	}

	sample := `===ADDR===
4: tpwg0    inet 10.200.0.1/24 scope global tpwg0
===LINK===
4: tpwg0: <POINTOPOINT,NOARP,UP,LOWER_UP> mtu 1420 qdisc noqueue state UNKNOWN
===DUMP===
PRIVKEY	PUBKEY_SELF	51820	off
PUBKEY_PEER1	PSK1	13.239.97.149:51820	10.200.0.2/32	1700000100	1024	2048	25
PUBKEY_PEER2	PSK2	13.239.97.150:51820	10.200.0.3/32	1700000100	1024	2048	25
===PING===
PING 10.200.0.2 OK 64 bytes from 10.200.0.2: seq=0 ttl=64 time=1.2 ms
PING 10.200.0.3 OK 64 bytes from 10.200.0.3: seq=0 ttl=64 time=1.5 ms
===MTUPROBE===
MTUPROBE 10.200.0.2 FAIL 1420 1392
MTUPROBE 10.200.0.3 OK 1420 1420
`
	st := &WireGuardNodeStatus{InterfaceName: "tpwg0", ContainerRunning: true}
	parseWireGuardInspectOutput(sample, st, 1700000120)
	if len(st.Peers) != 2 {
		t.Fatalf("expected 2 peers, got %d", len(st.Peers))
	}
	if !st.Peers[0].MTUProbeSupported || st.Peers[0].MTUProbeOK || st.Peers[0].MTUProbeSize != 1420 || st.Peers[0].EffectiveMTU != 1392 {
		t.Fatalf("unexpected peer[0] DF MTU probe result: %+v", st.Peers[0])
	}
	if !st.Peers[1].MTUProbeSupported || !st.Peers[1].MTUProbeOK || st.Peers[1].MTUProbeSize != 1420 || st.Peers[1].EffectiveMTU != 1420 {
		t.Fatalf("unexpected peer[1] DF MTU probe result: %+v", st.Peers[1])
	}
}
