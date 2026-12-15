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

	"github.com/tguidoux/openaws/apps/go/iam/server/handlers"
	"github.com/tguidoux/openaws/apps/go/iam/server/ui"
	"github.com/tguidoux/openaws/pkgs/v1/common/config"
	env "github.com/tguidoux/openaws/pkgs/v1/common/environment"
	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
	"github.com/tguidoux/openaws/pkgs/v1/iam"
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
		candidates = append(candidates, exe+".runfiles/_main/apps/go/iam/server/config.yaml")
	}
	candidates = append(candidates, "/apps/go/iam/server/config.yaml")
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
	log := logger.New("iam-server", logger.UncontextualLoggerType, parseLogLevel(cfg.Log.Level))

	if err := cfg.Validate(); err != nil {
		log.Fatalf("invalid configuration: %v", err)
	}
	log.Info("starting OpenIAM server", map[string]any{
		"host":        cfg.Server.Host,
		"port":        cfg.Server.Port,
		"environment": cfg.Environment,
	})

	store, err := openStorage(cfg.Iam)
	if err != nil {
		log.Fatalf("failed to open %s storage: %v", cfg.Iam.StorageType, err)
	}
	defer func() {
		if err := store.close(); err != nil {
			log.Errorf("failed to close storage: %v", err)
		}
	}()
	credStore := store.credentials
	seedInitialCredentials(credStore, cfg.Auth, cfg.Iam.Region, cfg.Iam.AccountID, log)

	engine := iam.New(store.kv, iam.Options{
		Region:          cfg.Iam.Region,
		AccountID:       cfg.Iam.AccountID,
		RootCredentials: credStore,
	})
	if err := seedStartup(engine, cfg.Startup, log); err != nil {
		log.Fatalf("failed to seed startup IAM entities: %v", err)
	}
	handler := handlers.NewHandler(engine, log)

	// API middleware chain from the shared components (outermost first).
	var middlewares []middleware.Middleware
	if cfg.RequestLogging.IsEnabled() {
		middlewares = append(middlewares, middleware.RequestLogger(log))
	}
	if cfg.Auth.IsEnabled() {
		middlewares = append(middlewares, newAuthMiddleware(engine, log))
		log.Info("SigV4 authentication enabled (IAM users, roles, STS credentials and root keys)")
	} else {
		log.Info("authentication disabled: every request runs as the account root user")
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

	// Internal API used by the other services to authenticate access keys
	// (enabled by the shared openaws.token).
	internal := iamauth.NewHandler(cfg.OpenAWS.Token, engine, log)
	if cfg.OpenAWS.Token != "" {
		log.Infof("OpenIAM internal API enabled on %s", iamauth.InternalPathPrefix)
	}

	// Optional admin API (/openaws/admin/v1/) and openaws console registration.
	uiURL := ""
	if cfg.UI.Enabled {
		uiURL = console.HTTPURL(fmt.Sprintf("localhost:%d", cfg.UI.Port), false)
	}
	apiHandler, stopConsole := console.Setup(cfg.OpenAWS, console.Service{
		Name:          "iam",
		Title:         "OpenIAM",
		Description:   "Identity and Access Management (users, groups, roles, policies, access keys) + STS",
		Region:        cfg.Iam.Region,
		AccountID:     cfg.Iam.AccountID,
		AuthEnabled:   cfg.Auth.IsEnabled(),
		DefaultAPIURL: console.HTTPURL(cfg.Iam.NodeAddress, cfg.Server.TLS.Enabled),
		DefaultUIURL:  uiURL,
		Credentials:   credStore,
		Overview:      ui.Overview(engine),
	}, internal.Wrap(middleware.Chain(middlewares...)(mux)), log)
	defer stopConsole()
	// The LLM documentation (llm.txt) is public: served before authentication.
	apiHandler = serverbase.WithLLMDoc(llmDoc, apiHandler)

	apiTLS, err := tlsconfig.LoadFromConfig(cfg.Server.TLS)
	if err != nil {
		log.Fatalf("failed to load API TLS config: %v", err)
	}
	apiServer := serverbase.New(cfg.Server.Port, apiHandler, apiTLS,
		30*time.Second, 30*time.Second, 120*time.Second)
	if apiTLS != nil {
		apiServer.SetCertFiles(cfg.Server.TLS.CertFile, cfg.Server.TLS.KeyFile)
	}

	servers := map[string]server{"API": apiServer}
	if cfg.Environment != env.LOCAL {
		servers["health"] = health.NewServer(cfg.Health.Port, nil)
	}
	if cfg.UI.Enabled {
		endpoint := fmt.Sprintf("http://%s", cfg.Iam.NodeAddress)
		servers["UI"] = ui.NewServer(cfg.UI.Port, engine, credStore, endpoint, cfg.Iam.Region,
			cfg.Iam.AccountID, cfg.Metrics.Enabled, log).SetLLMDoc(llmDoc).SetAuth(uiAuth(cfg, engine, log))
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
