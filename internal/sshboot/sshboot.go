package sshboot

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
)

// Request holds transient SSH credentials (never persisted) to install tinyPass Agent on a remote server.
type Request struct {
	Host       string `json:"host"`
	Port       int    `json:"port"`
	Username   string `json:"username"`
	Password   string `json:"password,omitempty"`
	PrivateKey string `json:"private_key,omitempty"`
	Image      string `json:"image,omitempty"`
	SwarmMode  string `json:"swarm_mode,omitempty"` // public | private | ""
	ServerURL  string `json:"-"`
	NodeToken  string `json:"-"`
}

// Result contains the execution transcript of the remote SSH bootstrap.
type Result struct {
	OK     bool   `json:"ok"`
	Output string `json:"output"`
}

// InstallAgent connects over SSH, verifies Docker, and starts the single tinyPass Agent container.
func InstallAgent(ctx context.Context, req Request) (*Result, error) {
	if req.Host == "" {
		return nil, fmt.Errorf("ssh host is required")
	}
	if req.Port <= 0 {
		req.Port = 22
	}
	if req.Username == "" {
		req.Username = "root"
	}
	if req.Image == "" {
		req.Image = "huayu8/tinypass:latest"
	}

	var authMethods []ssh.AuthMethod
	if strings.TrimSpace(req.PrivateKey) != "" {
		signer, err := ssh.ParsePrivateKey([]byte(req.PrivateKey))
		if err != nil {
			return nil, fmt.Errorf("invalid ssh private key: %w", err)
		}
		authMethods = append(authMethods, ssh.PublicKeys(signer))
	}
	if req.Password != "" {
		authMethods = append(authMethods, ssh.Password(req.Password))
	}
	if len(authMethods) == 0 {
		return nil, fmt.Errorf("provide either ssh private_key or password")
	}

	cfg := &ssh.ClientConfig{
		User:            req.Username,
		Auth:            authMethods,
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
		Timeout:         15 * time.Second,
	}

	addr := net.JoinHostPort(req.Host, fmt.Sprintf("%d", req.Port))
	var dialer net.Dialer
	rawConn, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("ssh dial %s: %w", addr, err)
	}
	c, chans, reqs, err := ssh.NewClientConn(rawConn, addr, cfg)
	if err != nil {
		_ = rawConn.Close()
		return nil, fmt.Errorf("ssh handshake: %w", err)
	}
	client := ssh.NewClient(c, chans, reqs)
	defer client.Close()

	runCmd := func(cmd string) (string, error) {
		sess, err := client.NewSession()
		if err != nil {
			return "", err
		}
		defer sess.Close()
		var buf bytes.Buffer
		sess.Stdout = &buf
		sess.Stderr = &buf
		err = sess.Run(cmd)
		return buf.String(), err
	}

	var transcript strings.Builder

	out, err := runCmd("docker --version")
	transcript.WriteString("$ docker --version\n" + out)
	if err != nil {
		return &Result{OK: false, Output: transcript.String()}, fmt.Errorf("docker not installed or inaccessible on remote host: %w", err)
	}

	// Safely single-quote dynamic parameters
	sq := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\"'\"'") + "'" }
	swarmEnv := ""
	if mode := strings.ToLower(strings.TrimSpace(req.SwarmMode)); mode == "public" || mode == "private" {
		swarmEnv = fmt.Sprintf("-e TINYPASS_SWARM_MODE=%s ", sq(mode))
	}
	installCmd := fmt.Sprintf(
		"docker pull %s && (docker rm -f tinypass-agent >/dev/null 2>&1 || true) && "+
			"docker run -d --name tinypass-agent --restart unless-stopped "+
			"-p 80:80 -p 443:443 "+
			"-v /var/run/docker.sock:/var/run/docker.sock "+
			"-v /var/lib/tinypass:/var/lib/tinypass "+
			"-e TINYPASS_MODE=agent "+
			"-e TINYPASS_SERVER_URL=%s "+
			"-e TINYPASS_NODE_TOKEN=%s "+
			"%s%s",
		sq(req.Image), sq(req.ServerURL), sq(req.NodeToken), swarmEnv, sq(req.Image),
	)

	out2, err := runCmd(installCmd)
	transcript.WriteString("\n$ Starting tinypass-agent container...\n" + out2)
	if err != nil {
		return &Result{OK: false, Output: transcript.String()}, fmt.Errorf("start agent failed: %w", err)
	}
	return &Result{OK: true, Output: transcript.String()}, nil
}
