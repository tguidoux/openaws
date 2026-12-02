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

	"github.com/tguidoux/openaws/apps/go/sns/server/handlers"
	"github.com/tguidoux/openaws/apps/go/sns/server/ui"
	"github.com/tguidoux/openaws/pkgs/v1/common/config"
	env "github.com/tguidoux/openaws/pkgs/v1/common/environment"
	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
	"github.com/tguidoux/openaws/pkgs/v1/server/console"
	"github.com/tguidoux/openaws/pkgs/v1/server/health"
	"github.com/tguidoux/openaws/pkgs/v1/server/iamauth"
	"github.com/tguidoux/openaws/pkgs/v1/server/metrics"
	"github.com/tguidoux/openaws/pkgs/v1/server/middleware"
	"github.com/tguidoux/openaws/pkgs/v1/server/serverbase"
	tlsconfig "github.com/tguidoux/openaws/pkgs/v1/server/tls"
	"github.com/tguidoux/openaws/pkgs/v1/sns"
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
		candidates = append(candidates, exe+".runfiles/_main/apps/go/sns/server/config.yaml")
	}
	candidates = append(candidates, "/apps/go/sns/server/config.yaml")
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
	log := logger.New("sns-server", logger.UncontextualLoggerType, parseLogLevel(cfg.Log.Level))

	if err := cfg.Validate(); err != nil {
		log.Fatalf("invalid configuration: %v", err)
	}
	log.Info("starting OpenSNS server", map[string]any{
		"host":        cfg.Server.Host,
		"port":        cfg.Server.Port,
		"environment": cfg.Environment,
	})

	store, err := openStorage(cfg.Sns)
	if err != nil {
		log.Fatalf("failed to open %s storage: %v", cfg.Sns.StorageType, err)
	}
	defer func() {
		if err := store.close(); err != nil {
			log.Errorf("failed to close storage: %v", err)
		}
	}()
	credStore := store.credentials
	seedInitialCredentials(credStore, cfg.Auth, cfg.Sns.Region, cfg.Sns.AccountID, log)

	providers, fake, err := buildProviders(cfg.Sns.Providers, log)
	if err != nil {
		log.Fatalf("invalid provider configuration: %v", err)
	}
	publicURL := cfg.Sns.PublicURL
	if publicURL == "" {
		publicURL = console.HTTPURL(cfg.Sns.NodeAddress, cfg.Server.TLS.Enabled)
	}
	engine, err := sns.New(store.kv, sns.Options{
		Region:         cfg.Sns.Region,
		AccountID:      cfg.Sns.AccountID,
		Secret:         cfg.Sns.ServerSecret,
		PublicURL:      publicURL,
		Providers:      providers,
		Workers:        cfg.Sns.Delivery.Workers,
		MaxAttempts:    cfg.Sns.Delivery.MaxAttempts,
		RetryBaseDelay: time.Duration(cfg.Sns.Delivery.RetryBaseDelaySeconds) * time.Second,
		RetryMaxDelay:  time.Duration(cfg.Sns.Delivery.RetryMaxDelaySeconds) * time.Second,
		LogSize:        cfg.Sns.Delivery.LogSize,
		Log:            log,
	})
	if err != nil {
		log.Fatalf("failed to create SNS engine: %v", err)
	}
	engine.Start()
	defer engine.Stop()
	handler := handlers.NewHandler(engine, log, handlers.Options{CORSAllowedOrigins: cfg.Sns.CORSAllowedOrigins})

	// API middleware chain from the shared components (outermost first).
	var middlewares []middleware.Middleware
	if cfg.RequestLogging.IsEnabled() {
		middlewares = append(middlewares, middleware.RequestLogger(log))
	}
	var iam *iamauth.Enforcement
	if cfg.Auth.IsEnabled() {
		iam = iamauth.Setup(iamauth.Options{
			Token: cfg.OpenAWS.Token, Config: cfg.OpenAWS.IAM, Service: "sns", Account: cfg.Sns.AccountID,
			Map: resourceMapper(engine),
		})
		middlewares = append(middlewares, newAuthMiddleware(credStore, cfg.Sns.Region, iam, log))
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
		Name:          "sns",
		Title:         "OpenSNS",
		Description:   "Simple Notification Service (topics, subscriptions, mobile push, SMS, email)",
		Region:        cfg.Sns.Region,
		AccountID:     cfg.Sns.AccountID,
		AuthEnabled:   cfg.Auth.IsEnabled(),
		DefaultAPIURL: console.HTTPURL(cfg.Sns.NodeAddress, cfg.Server.TLS.Enabled),
		DefaultUIURL:  uiURL,
		Credentials:   credStore,
	}, middleware.Chain(middlewares...)(mux), log)
	defer stopConsole()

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
		endpoint := fmt.Sprintf("http://%s", cfg.Sns.NodeAddress)
		servers["UI"] = ui.NewServer(cfg.UI.Port, engine, fake, credStore, endpoint, cfg.Sns.Region,
			cfg.Sns.AccountID, cfg.Metrics.Enabled, log).SetAuth(iamauth.UIAuth(iamauth.UIOptions{
			Service: "sns", Title: "OpenSNS", AuthEnabled: cfg.Auth.IsEnabled(),
			Tokens: cfg.OpenAWS.UITokens(), AllowedHosts: cfg.UI.AllowedHosts, Credentials: credStore, IAM: iam, Log: log,
		}))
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
