package docker

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	swarmapi "github.com/moby/swarmkit/v2/api"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
)

func TestManagerRepairRequiresLocalSingleLeader(t *testing.T) {
	base := SwarmClusterInfo{ClusterID: "cl", NodeID: "mgr", Managers: 1, NodeAddr: "10.200.0.1", LocalNodeState: "active", ControlAvailable: true}
	self := SwarmNodeInfo{ID: "mgr", IsSelf: true, Role: "manager", Leader: true, Reachability: "reachable", State: "ready",
		Addr: base.NodeAddr, ManagerAddr: "127.0.0.1:2377"}
	base.SwarmNodes = []SwarmNodeInfo{self}
	if err := base.CheckManagerRepair("cl", "mgr", "10.200.0.1"); err != nil {
		t.Fatal(err)
	}
	for name, mutate := range map[string]func(*SwarmClusterInfo){
		"new cluster": func(s *SwarmClusterInfo) { s.ClusterID = "other" },
		"new manager": func(s *SwarmClusterInfo) { s.NodeID = "other" },
		"second manager": func(s *SwarmClusterInfo) {
			s.SwarmNodes = append(s.SwarmNodes, SwarmNodeInfo{ID: "m2", Role: "manager"})
		},
		"changed role":    func(s *SwarmClusterInfo) { s.SwarmNodes[0].Leader = false },
		"down":            func(s *SwarmClusterInfo) { s.SwarmNodes[0].State = "down" },
		"stale target":    func(s *SwarmClusterInfo) { s.NodeAddr = "10.200.0.2" },
		"no raft address": func(s *SwarmClusterInfo) { s.SwarmNodes[0].ManagerAddr = "" },
		"healthy":         func(s *SwarmClusterInfo) { s.SwarmNodes[0].ManagerAddr = "10.200.0.1:2377" },
		"custom port":     func(s *SwarmClusterInfo) { s.SwarmNodes[0].ManagerAddr = "127.0.0.1:2378" },
	} {
		t.Run(name, func(t *testing.T) {
			sw := base
			sw.SwarmNodes = []SwarmNodeInfo{self}
			mutate(&sw)
			if sw.CheckManagerRepair("cl", "mgr", "10.200.0.1") == nil {
				t.Fatal("unsafe repair allowed")
			}
		})
	}
}

func TestManagerRepairDockerAction(t *testing.T) {
	inContainer, hostname := detectRunningInContainer, detectHostname
	t.Cleanup(func() { detectRunningInContainer, detectHostname = inContainer, hostname })
	id := strings.Repeat("b", 64)
	image := "sha256:" + strings.Repeat("a", 64)
	detectRunningInContainer = func() bool { return true }
	detectHostname = func() (string, error) { return id[:12], nil }

	for _, scenario := range []string{"success", "encrypted key", "stale address", "lost reply", "restore conflict", "concurrent update"} {
		t.Run(scenario, func(t *testing.T) {
			var mu sync.Mutex
			addr := "127.0.0.1:2377"
			version, interval := 159, 7531
			var posts []int
			removed := false
			c := newMockDockerClient(t, func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				defer mu.Unlock()
				switch r.Method + " " + strings.TrimPrefix(r.URL.Path, "/"+apiVersion) {
				case "GET /info":
					fmt.Fprint(w, `{"DockerRootDir":"/custom/docker","OSType":"linux","Swarm":{"LocalNodeState":"active","ControlAvailable":true,"NodeID":"mgr","NodeAddr":"10.200.0.1","Cluster":{"ID":"cl"}}}`)
				case "GET /nodes":
					fmt.Fprintf(w, `[{"ID":"mgr","Spec":{"Role":"manager"},"Status":{"State":"ready","Addr":"10.200.0.1"},"ManagerStatus":{"Leader":true,"Reachability":"reachable","Addr":%q}}]`, addr)
				case "GET /swarm":
					fmt.Fprintf(w, `{"ID":"cl","Version":{"Index":%d},"JoinTokens":{"Worker":"private"},"Spec":{"Labels":{"v":"%d"},"Raft":{"SnapshotInterval":%d,"ElectionTick":16}}}`, version, version, interval)
				case "GET /containers/" + id[:12] + "/json":
					fmt.Fprintf(w, `{"Id":%q,"Image":%q,"Config":{"Image":"untrusted:latest"}}`, id, image)
				case "POST /containers/create":
					var body struct {
						Image                string
						Entrypoint, Cmd, Env []string
						HostConfig           struct {
							Mounts []struct {
								Source, Target, Type string
								ReadOnly             bool
							}
							Binds, CapDrop, SecurityOpt []string
							NetworkMode                 string
							ReadonlyRootfs, Privileged  bool
						}
					}
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
						t.Error(err)
					}
					h := body.HostConfig
					if body.Image != image || !slices.Equal(body.Entrypoint, []string{"/usr/local/bin/tinypass"}) ||
						!slices.Equal(body.Cmd, []string{ManagerRepairCommand, "tpwg0", "10.200.0.1", "cl", "mgr"}) ||
						len(body.Env)+len(h.Binds) != 0 || h.NetworkMode != "host" || h.Privileged || !h.ReadonlyRootfs ||
						!slices.Contains(h.CapDrop, "ALL") || !slices.Contains(h.SecurityOpt, "no-new-privileges:true") || len(h.Mounts) != 3 {
						t.Errorf("unexpected helper configuration: %+v", body)
					}
					for i, m := range h.Mounts {
						name := []string{"swarm-node.crt", "swarm-node.key", "swarm-root-ca.crt"}[i]
						if !m.ReadOnly || m.Type != "bind" || m.Source != "/custom/docker/swarm/certificates/"+name || m.Target != repairCertDir+"/"+name {
							t.Errorf("unsafe mount: %+v", m)
						}
					}
					fmt.Fprint(w, `{"Id":"helper"}`)
				case "POST /containers/helper/start":
					w.WriteHeader(http.StatusNoContent)
				case "POST /containers/helper/wait":
					if scenario == "encrypted key" {
						fmt.Fprintf(w, `{"StatusCode":%d}`, repairIdentityError)
						return
					}
					if scenario != "stale address" {
						addr = "10.200.0.1:2377"
					}
					fmt.Fprint(w, `{"StatusCode":0}`)
				case "DELETE /containers/helper":
					removed = r.URL.Query().Get("v") == "true"
				case "POST /swarm/update":
					var spec struct {
						Raft       struct{ SnapshotInterval, ElectionTick int }
						Labels     map[string]string
						JoinTokens any
					}
					if err := json.NewDecoder(r.Body).Decode(&spec); err != nil {
						t.Error(err)
					}
					if r.URL.Query().Get("version") != strconv.Itoa(version) || spec.Labels["v"] != strconv.Itoa(version) ||
						spec.Raft.ElectionTick != 16 || spec.JoinTokens != nil {
						t.Errorf("swarm spec or version not preserved: %+v", spec)
					}
					posts = append(posts, spec.Raft.SnapshotInterval)
					version++
					if scenario == "restore conflict" && len(posts) == 2 {
						http.Error(w, "version conflict", http.StatusConflict)
						return
					}
					interval = spec.Raft.SnapshotInterval
					if len(posts) == 1 && scenario == "concurrent update" {
						interval = 123
					}
					if len(posts) == 1 && scenario == "lost reply" {
						http.Error(w, "reply lost", http.StatusInternalServerError)
					}
				default:
					t.Errorf("unexpected call: %s %s", r.Method, r.URL.Path)
					w.WriteHeader(http.StatusBadRequest)
				}
			})
			err := NewExecutor(c, "", "").ExecuteSwarmAction(t.Context(), SwarmActionRequest{
				Action: RepairManagerAction, SwarmClusterID: "cl", SwarmNodeID: "mgr", AdvertiseAddr: "10.200.0.1", WireGuardInterface: "tpwg0",
			})
			mu.Lock()
			defer mu.Unlock()
			if !removed {
				t.Fatal("helper was not removed")
			}
			switch scenario {
			case "encrypted key", "stale address":
				if err == nil || len(posts) != 0 {
					t.Fatalf("unexpected snapshot: %v %v", err, posts)
				}
			case "concurrent update":
				if err == nil || !slices.Equal(posts, []int{1}) || interval != 123 {
					t.Fatalf("overwrote external change: %v %v", err, posts)
				}
			default:
				want := []int{1, 7531}
				if scenario == "restore conflict" {
					want = append(want, 7531)
				}
				if err != nil || !slices.Equal(posts, want) || interval != 7531 {
					t.Fatalf("failed to restore snapshot config: %v %v", err, posts)
				}
			}
		})
	}
}

type testRaftMembership struct {
	swarmapi.UnimplementedRaftMembershipServer
	calls atomic.Int32
}

func (srv *testRaftMembership) Join(_ context.Context, req *swarmapi.JoinRequest) (*swarmapi.JoinResponse, error) {
	id := "mgr"
	if srv.calls.Add(1) > 1 {
		id = "other"
	}
	return &swarmapi.JoinResponse{RaftID: 12, Members: []*swarmapi.RaftMember{{NodeID: id, RaftID: 12, Addr: req.Addr}}}, nil
}

func TestUpdateLocalRaftAddressOverMutualTLS(t *testing.T) {
	dir := t.TempDir()
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "mgr", Organization: []string{"cl"}, OrganizationalUnit: []string{"swarm-manager"}},
		NotBefore: time.Now().Add(-time.Minute), NotAfter: time.Now().Add(time.Hour), DNSNames: []string{"swarm-manager"},
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, pub, key)
	if err != nil {
		t.Fatal(err)
	}
	priv, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: priv})
	for name, data := range map[string][]byte{"swarm-node.crt": certPEM, "swarm-root-ca.crt": certPEM, "swarm-node.key": keyPEM} {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	cert, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AppendCertsFromPEM(certPEM)
	server := grpc.NewServer(grpc.Creds(credentials.NewTLS(&tls.Config{Certificates: []tls.Certificate{cert}, ClientAuth: tls.RequireAndVerifyClientCert, ClientCAs: roots})))
	srv := new(testRaftMembership)
	swarmapi.RegisterRaftMembershipServer(server, srv)
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go server.Serve(l)
	defer server.Stop()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	for _, tc := range []struct {
		cluster, node string
		code          int
	}{
		{"other", "mgr", repairIdentityError}, {"cl", "other", repairIdentityError}, {"cl", "mgr", 0}, {"cl", "mgr", repairMembershipError},
	} {
		if got := updateLocalRaftAddress(ctx, dir, l.Addr().String(), tc.cluster, tc.node); got != tc.code {
			t.Fatalf("got %d, want %d", got, tc.code)
		}
	}
	if srv.calls.Load() != 2 {
		t.Fatal("attempted to join with mismatched identity")
	}
}
