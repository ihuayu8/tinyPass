package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/tinypass/tinypass/internal/agent"
	"github.com/tinypass/tinypass/internal/api"
	"github.com/tinypass/tinypass/internal/auth"
	"github.com/tinypass/tinypass/internal/backup"
	"github.com/tinypass/tinypass/internal/config"
	"github.com/tinypass/tinypass/internal/crypto"
	"github.com/tinypass/tinypass/internal/docker"
	"github.com/tinypass/tinypass/internal/hub"
	"github.com/tinypass/tinypass/internal/monitor"
	"github.com/tinypass/tinypass/internal/notify"
	"github.com/tinypass/tinypass/internal/proxy"
	"github.com/tinypass/tinypass/internal/queue"
	"github.com/tinypass/tinypass/internal/store"
	"github.com/tinypass/tinypass/web"
)

var version = "0.1.0"

func main() {
	if len(os.Args) > 1 && os.Args[1] == docker.ManagerRepairCommand {
		os.Exit(docker.RunManagerRepairHelper(os.Args[2:]))
	}
	if len(os.Args) > 1 && (os.Args[1] == "inspect-platform" || os.Args[1] == "restore-platform") {
		expected := 3
		if os.Args[1] == "restore-platform" {
			expected = 4
		}
		if len(os.Args) != expected {
			_, _ = os.Stderr.WriteString("usage: inspect-platform ARCHIVE | restore-platform ARCHIVE NEW_DATA_DIR\n")
			os.Exit(2)
		}
		ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
		defer cancel()
		if err := backup.RunOfflinePlatformRestore(ctx, os.Args[2:]); err != nil {
			_, _ = os.Stderr.WriteString(err.Error() + "\n")
			os.Exit(1)
		}
		return
	}
	logger := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))

	cfg, err := config.Load()
	if err != nil {
		logger.Error("load config failed", "err", err)
		os.Exit(1)
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	dockerClient := docker.NewClient(cfg.DockerSocket)
	dockerExec := docker.NewExecutor(dockerClient, cfg.DataDir, cfg.NetworkName)

	var proxyEngine *proxy.Engine
	if cfg.EnableProxy {
		proxyEngine = proxy.NewEngine(cfg.HTTPAddr, cfg.HTTPSAddr, cfg.ACMEEmail, cfg.ACMEStaging, cfg.DataDir, logger)
	}

	if cfg.Mode == config.ModeAgent {
		logger.Info("starting tinyPass in AGENT mode", "version", version, "server", cfg.ServerURL)
		runner := agent.NewRunner(cfg, version, dockerExec, proxyEngine, logger)
		if err := runner.Run(ctx); err != nil && !errors.Is(err, context.Canceled) {
			logger.Error("agent exited with error", "err", err)
			os.Exit(1)
		}
		return
	}

	// ---- Control Plane (Server) Mode ----
	cipher, err := crypto.NewCipher(cfg.SecretKey)
	if err != nil {
		logger.Error("init cipher failed", "err", err)
		os.Exit(1)
	}

	st, err := store.Open(cfg.DBDSN, cfg.DataDir, cipher)
	if err != nil {
		logger.Error("open store failed", "err", err)
		os.Exit(1)
	}
	defer st.Close()

	if err := st.RecoverInterruptedDeployments(ctx); err != nil {
		logger.Warn("recover interrupted deployments warning", "err", err)
	}

	collector := monitor.NewNodeCollector(dockerClient)
	sysInfo, _, dockerAvail := collector.CollectSystemInfo(ctx)
	localNode, err := st.EnsureLocalNode(ctx, cfg.NodeName, version, sysInfo, dockerAvail)
	if err != nil {
		logger.Error("register local node failed", "err", err)
		os.Exit(1)
	}

	authSvc := auth.NewService(st, cfg.SecretKey)
	var localProxy hub.LocalProxyUpdater
	if proxyEngine != nil {
		localProxy = proxyEngine
	}
	nodeHub := hub.New(st, localNode.ID, dockerExec, localProxy, logger)

	notifySvc := notify.NewService(st, logger)

	var proxySrc monitor.ProxyTelemetrySource
	if proxyEngine != nil {
		proxySrc = proxyEngine
	}
	monSvc := monitor.NewService(st, localNode.ID, collector, proxySrc, version, logger)
	monSvc.SetNotifyService(notifySvc)
	monSvc.SetServiceHealedHook(func(hCtx context.Context, nodeID string) {
		_ = nodeHub.SyncNodeRoutes(hCtx, nodeID)
	})
	nodeHub.SetMetricsIngester(monSvc)
	monSvc.Start(ctx)

	deployQueue := queue.NewManager(st, nodeHub, cfg.DataDir, cfg.BuildWorkers, logger)
	deployQueue.SetNotifyHook(notifySvc.DispatchEvent)
	deployQueue.Start(ctx)

	backupSvc := backup.NewService(st, dockerExec, cfg.DataDir, logger)
	backupSvc.SetPlatformSecretKey(cfg.SecretKey)
	backupSvc.SetVolumeRunner(nodeHub, cfg.AgentImage)
	backupSvc.SetNotifyHook(notifySvc.DispatchEvent)
	backupSvc.Start(ctx)

	if dockerAvail {
		go func() {
			swCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
			defer cancel()
			if err := dockerClient.EnsureSwarm(swCtx); err != nil {
				logger.Warn("docker swarm auto-init skipped", "err", err)
			}
			dockerClient.EnsureSelfConnectedToManagedNetworks(swCtx, cfg.NetworkName)
		}()
	}

	// Start built-in Go reverse proxy, apply saved ACME/DNS-01 settings & hydrate existing routes
	if proxyEngine != nil {
		proxyEngine.SetUpstreamResolver(func(rCtx context.Context, spec hub.ProxyRouteSpec) (string, error) {
			if spec.Service == nil {
				if spec.PeerNodeURL != "" {
					return spec.PeerNodeURL, nil
				}
				return "", errors.New("missing service metadata")
			}
			if up, err := dockerExec.ResolveServiceUpstream(rCtx, spec.Service, spec.TargetService, spec.TargetPort); err == nil && up != "" {
				return up, nil
			}
			if spec.PeerNodeURL != "" {
				return spec.PeerNodeURL, nil
			}
			return "", errors.New("no routable upstream found")
		})
		savedSettings := st.GetAllSettings(ctx)
		if savedSettings["acme_email"] != "" || savedSettings["dns01_provider"] != "" {
			proxyEngine.ConfigureACMEWithConfig(proxy.ACMEProviderConfig{
				Email:                 savedSettings["acme_email"],
				Provider:              savedSettings["dns01_provider"],
				CFToken:               savedSettings["cf_api_token"],
				AliyunAccessKeyID:     savedSettings["aliyun_access_key_id"],
				AliyunAccessKeySecret: savedSettings["aliyun_access_key_secret"],
				TencentSecretID:       savedSettings["tencent_secret_id"],
				TencentSecretKey:      savedSettings["tencent_secret_key"],
			})
		}
		_ = nodeHub.SyncNodeRoutes(ctx, localNode.ID)
		go func() {
			if err := proxyEngine.Start(ctx); err != nil {
				logger.Warn("reverse proxy listener stopped", "err", err)
			}
		}()
	}

	webFS, err := web.Assets()
	if err != nil {
		logger.Warn("embedded frontend assets unavailable", "err", err)
	}

	apiServer := api.NewServer(cfg, version, st, authSvc, nodeHub, deployQueue, monSvc, backupSvc, proxyEngine, webFS, logger)
	apiServer.SetNotifyService(notifySvc)
	apiServer.StartBackgroundTasks(ctx)
	httpSrv := &http.Server{
		Addr:              cfg.PanelAddr,
		Handler:           apiServer.Router(),
		ReadHeaderTimeout: 15 * time.Second,
	}

	go func() {
		logger.Info("tinyPass control plane ready",
			"version", version,
			"panel_addr", cfg.PanelAddr,
			"db", st.Dialect(),
			"docker", dockerAvail,
			"proxy", cfg.EnableProxy,
			"local_node", localNode.ID,
		)
		if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Error("panel server failed", "err", err)
			stop()
		}
	}()

	<-ctx.Done()
	logger.Info("shutting down tinyPass gracefully...")
	shCtx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	_ = httpSrv.Shutdown(shCtx)
}
