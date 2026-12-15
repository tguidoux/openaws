package main

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/tguidoux/openaws/apps/go/ecr/server/handlers"
	"github.com/tguidoux/openaws/apps/go/ecr/server/ui"
	"github.com/tguidoux/openaws/pkgs/v1/common/config"
	env "github.com/tguidoux/openaws/pkgs/v1/common/environment"
	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
	"github.com/tguidoux/openaws/pkgs/v1/ecr"
	"github.com/tguidoux/openaws/pkgs/v1/server/console"
	"github.com/tguidoux/openaws/pkgs/v1/server/health"
	"github.com/tguidoux/openaws/pkgs/v1/server/iamauth"
	"github.com/tguidoux/openaws/pkgs/v1/server/metrics"
	"github.com/tguidoux/openaws/pkgs/v1/server/middleware"
	"github.com/tguidoux/openaws/pkgs/v1/server/serverbase"
	tlsconfig "github.com/tguidoux/openaws/pkgs/v1/server/tls"
)

// defaultConfigPath resolves the config file: $CONFIG_PATH, then ./config.yaml,
// then the copy bundled in the Bazel runfiles next to the executable (which
// is where it lives inside the container image).
func defaultConfigPath() string {
	if p := os.Getenv(config.DefaultConfigEnvVar); p != "" {
		return p
	}
	candidates := []string{config.DefaultConfigPath}
	if exe, err := os.Executable(); err == nil {
		candidates = append(candidates, exe+".runfiles/_main/apps/go/ecr/server/config.yaml")
	}
	candidates = append(candidates, "/apps/go/ecr/server/config.yaml")
	for _, c := range candidates {
		if _, err := os.Stat(c); err == nil {
			return c
		}
	}
	return candidates[len(candidates)-1]
}

func parseLogLevel(level string) slog.Level {
	switch strings.ToLower(level) {
	case "debug":
		return slog.LevelDebug
	case "warn", "warning":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	default:
		return slog.LevelInfo
	}
}

// server is a listener with the shared openaws lifecycle (pkgs/v1/server/serverbase).
type server interface {
	Start() error
	Stop(context.Context) error
}

func main() {
	cfg := config.NewConfig[ServerConfig](defaultConfigPath()).Config
	log := logger.New("ecr-server", logger.UncontextualLoggerType, parseLogLevel(cfg.Log.Level))

	if err := cfg.Validate(); err != nil {
		log.Fatalf("invalid configuration: %v", err)
	}
	log.Info("starting OpenECR server", map[string]any{
		"host":        cfg.Server.Host,
		"port":        cfg.Server.Port,
		"environment": cfg.Environment,
	})

	store, err := openStorage(cfg.Ecr)
	if err != nil {
		log.Fatalf("failed to open %s storage: %v", cfg.Ecr.StorageType, err)
	}
	defer func() {
		if err := store.close(); err != nil {
			log.Errorf("failed to close storage: %v", err)
		}
	}()
	credStore := store.credentials
	seedInitialCredentials(credStore, cfg.Auth, cfg.Ecr.Region, cfg.Ecr.AccountID, log)

	engine, err := ecr.New(store.kv, ecr.Options{
		Region:             cfg.Ecr.Region,
		AccountID:          cfg.Ecr.AccountID,
		Secret:             []byte(cfg.Ecr.ServerSecret),
		AuthTokenTTLHours:  cfg.Ecr.AuthTokenTTLHours,
		NodeAddress:        cfg.Ecr.NodeAddress,
		Blobs:              store.blobs,
		MaxUploadSizeBytes: cfg.Ecr.MaxUploadSizeBytes,
	})
	if err != nil {
		log.Fatalf("failed to create ECR engine: %v", err)
	}
	if err := seedStartupRepositories(engine, cfg.Startup.Repositories, log); err != nil {
		log.Fatalf("failed to seed startup repositories: %v", err)
	}
	stopLifecycle := runLifecycleEvaluator(engine, cfg.Ecr.LifecycleIntervalSeconds, log)
	defer stopLifecycle()
	stopGC := runBlobGC(engine, cfg.Ecr.GC, log)
	defer stopGC()

	// OpenIAM enforcement (nil without openaws.iam.url), shared by the SigV4
	// middleware and the /v2/ registry authorization.
	var iam *iamauth.Enforcement
	if cfg.Auth.IsEnabled() {
		iam = iamauth.Setup(iamauth.Options{
			Token: cfg.OpenAWS.Token, Config: cfg.OpenAWS.IAM, Service: "ecr", Account: cfg.Ecr.AccountID,
			Map: resourceMapper(engine),
		})
	}
	handler := handlers.NewHandler(engine, log, handlers.Options{
		Upstreams:    upstreamRegistries(cfg.Ecr.PullThrough),
		RegistryAuth: newRegistryAuthenticator(engine, credStore, iam, cfg.Ecr.Region, cfg.Auth.IsEnabled()),
		KeyAuth:      newKeyAuthenticator(credStore, iam, cfg.Auth.IsEnabled() && cfg.Ecr.RegistryBasicAuth),
		CreateOnPush: cfg.Ecr.CreateOnPush,
	})

	// API middleware chain from the shared components (outermost first).
	var middlewares []middleware.Middleware
	if cfg.RequestLogging.IsEnabled() {
		middlewares = append(middlewares, middleware.RequestLogger(log))
	}
	if cfg.Auth.IsEnabled() {
		middlewares = append(middlewares, newAuthMiddleware(credStore, cfg.Ecr.Region, iam, log))
		if iam.Enabled() {
			log.Infof("OpenIAM authentication and authorization enabled (%s)", cfg.OpenAWS.IAM.URL)
		} else {
			log.Info("SigV4 authentication enabled")
		}
	} else {
		log.Info("authentication disabled")
	}
	if cfg.RateLimit.Enabled {
		if cfg.RateLimit.PerAction {
			mw, cleanup := middleware.PerActionRateLimiter(cfg.RateLimit.RequestsPerSecond, cfg.RateLimit.Burst)
			middlewares = append(middlewares, mw)
			defer cleanup()
		} else {
			middlewares = append(middlewares, middleware.GlobalRateLimiter(cfg.RateLimit.RequestsPerSecond, cfg.RateLimit.Burst))
		}
	}
	mux := http.NewServeMux()
	mux.Handle("/", handler)

	// Optional admin API (/openaws/admin/v1/) and openaws console registration.
	uiURL := ""
	if cfg.UI.Enabled {
		uiURL = console.HTTPURL(fmt.Sprintf("localhost:%d", cfg.UI.Port), false)
	}
	apiHandler, stopConsole := console.Setup(cfg.OpenAWS, console.Service{
		Name:          "ecr",
		Title:         "OpenECR",
		Description:   "EC2 Container Registry (Docker/OCI image registry)",
		Region:        cfg.Ecr.Region,
		AccountID:     cfg.Ecr.AccountID,
		AuthEnabled:   cfg.Auth.IsEnabled(),
		DefaultAPIURL: console.HTTPURL(cfg.Ecr.NodeAddress, cfg.Server.TLS.Enabled),
		DefaultUIURL:  uiURL,
		Credentials:   credStore,
		Overview:      ui.Overview(engine),
	}, middleware.Chain(middlewares...)(mux), log)
	defer stopConsole()
	// The LLM documentation (llm.txt) is public: served before authentication.
	apiHandler = serverbase.WithLLMDoc(llmDoc, apiHandler)

	apiTLS, err := tlsconfig.LoadFromConfig(cfg.Server.TLS)
	if err != nil {
		log.Fatalf("failed to load API TLS config: %v", err)
	}
	// No read/write deadline: layer uploads (PATCH/PUT blobs) and downloads
	// stream hundreds of MB and take longer than any fixed deadline over a
	// slow link or a reverse proxy; a 30 s deadline cut them off with 400
	// BLOB_UPLOAD_INVALID and left docker/crane hanging. Same as OpenS3.
	// ReadHeaderTimeout (5 s) and IdleTimeout still bound idle clients.
	apiServer := serverbase.New(cfg.Server.Port, apiHandler, apiTLS, 0, 0, 120*time.Second)
	if apiTLS != nil {
		apiServer.SetCertFiles(cfg.Server.TLS.CertFile, cfg.Server.TLS.KeyFile)
	}

	servers := map[string]server{"API": apiServer}
	if cfg.Environment != env.LOCAL {
		servers["health"] = health.NewServer(cfg.Health.Port, nil)
	}
	if cfg.UI.Enabled {
		endpoint := fmt.Sprintf("http://%s", cfg.Ecr.NodeAddress)
		servers["UI"] = ui.NewServer(cfg.UI.Port, engine, credStore, endpoint, cfg.Ecr.Region,
			cfg.Ecr.AccountID, cfg.Metrics.Enabled, log).SetLLMDoc(llmDoc).SetAuth(iamauth.UIAuth(iamauth.UIOptions{Service: "ecr", Title: "OpenECR", AuthEnabled: cfg.Auth.IsEnabled(), Tokens: cfg.OpenAWS.UITokens(), AllowedHosts: cfg.UI.AllowedHosts, Credentials: credStore, IAM: iam, Log: log}))
	}
	if cfg.Metrics.Enabled {
		servers["metrics"] = metrics.NewServer(cfg.Metrics.Port, nil)
	}

	serverErr := make(chan error, len(servers))
	for name, s := range servers {
		go func(name string, s server) {
			log.Infof("starting %s server", name)
			if err := s.Start(); err != nil && err != http.ErrServerClosed {
				serverErr <- fmt.Errorf("%s server: %w", name, err)
			}
		}(name, s)
	}

	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	select {
	case <-quit:
	case err := <-serverErr:
		log.Errorf("server failed: %v", err)
	}

	log.Info("shutting down server...")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for name, s := range servers {
		if err := s.Stop(ctx); err != nil {
			log.Errorf("failed to shut down %s server: %v", name, err)
		}
	}
	log.Info("server stopped")
}

// runLifecycleEvaluator applies lifecycle policies every interval seconds
// (disabled when interval is 0) and returns a function that stops it.
func runLifecycleEvaluator(engine *ecr.Engine, intervalSeconds int, log logger.LoggerInterface) func() {
	if intervalSeconds <= 0 {
		return func() {}
	}
	ticker := time.NewTicker(time.Duration(intervalSeconds) * time.Second)
	done := make(chan struct{})
	go func() {
		for {
			select {
			case <-ticker.C:
				if n, err := engine.ApplyLifecyclePolicies(context.Background()); err != nil {
					log.Errorf("failed to apply lifecycle policies: %v", err)
				} else if n > 0 {
					log.Infof("applied lifecycle policies of %d repositories", n)
				}
			case <-done:
				return
			}
		}
	}()
	return func() {
		ticker.Stop()
		close(done)
	}
}

// runBlobGC runs the blob garbage collector on the configured interval and
// expires stale upload sessions; it returns a function that stops it.
func runBlobGC(engine *ecr.Engine, cfg GCConfig, log logger.LoggerInterface) func() {
	if !cfg.IsEnabled() {
		return func() {}
	}
	interval := cfg.IntervalSeconds
	if interval <= 0 {
		interval = 3600
	}
	grace := cfg.GracePeriodSeconds
	if grace <= 0 {
		grace = 3600
	}
	ticker := time.NewTicker(time.Duration(interval) * time.Second)
	done := make(chan struct{})
	run := func() {
		if n, err := engine.RunGC(context.Background(), ecr.GCOptions{
			GracePeriod: time.Duration(grace) * time.Second,
		}); err != nil {
			log.Errorf("blob GC failed: %v", err)
		} else if n > 0 {
			log.Infof("blob GC removed %d unreferenced blobs", n)
		}
		if n, err := engine.ExpireStaleUploads(context.Background(), time.Duration(grace)*time.Second); err != nil {
			log.Errorf("failed to expire stale uploads: %v", err)
		} else if n > 0 {
			log.Infof("expired %d stale upload sessions", n)
		}
	}
	go func() {
		for {
			select {
			case <-ticker.C:
				run()
			case <-done:
				return
			}
		}
	}()
	return func() {
		ticker.Stop()
		close(done)
	}
}

// upstreamRegistries builds the pull-through upstream clients from the
// configuration, keyed by the rule's ECR repository prefix.
func upstreamRegistries(cfg PullThroughConfig) map[string]ecr.UpstreamRegistry {
	out := make(map[string]ecr.UpstreamRegistry, len(cfg.Upstreams))
	for prefix, up := range cfg.Upstreams {
		creds := &ecr.UpstreamCredentials{Username: up.Username, Password: up.Password, Token: up.Token}
		out[prefix] = ecr.NewHTTPUpstream(up.URL, creds)
	}
	return out
}
