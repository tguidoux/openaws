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

	"github.com/tguidoux/openaws/apps/go/s3/server/handlers"
	"github.com/tguidoux/openaws/apps/go/s3/server/ui"
	"github.com/tguidoux/openaws/pkgs/v1/common/config"
	env "github.com/tguidoux/openaws/pkgs/v1/common/environment"
	"github.com/tguidoux/openaws/pkgs/v1/common/id"
	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
	"github.com/tguidoux/openaws/pkgs/v1/s3"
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
		candidates = append(candidates, exe+".runfiles/_main/apps/go/s3/server/config.yaml")
	}
	candidates = append(candidates, "/apps/go/s3/server/config.yaml")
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
	log := logger.New("s3-server", logger.UncontextualLoggerType, parseLogLevel(cfg.Log.Level))

	if err := cfg.Validate(); err != nil {
		log.Fatalf("invalid configuration: %v", err)
	}
	log.Info("starting OpenS3 server", map[string]any{
		"host":        cfg.Server.Host,
		"port":        cfg.Server.Port,
		"environment": cfg.Environment,
	})

	store, err := openStorage(cfg.S3)
	if err != nil {
		log.Fatalf("failed to open %s storage: %v", cfg.S3.StorageType, err)
	}
	defer func() {
		if err := store.close(); err != nil {
			log.Errorf("failed to close storage: %v", err)
		}
	}()
	credStore := store.credentials
	seedInitialCredentials(credStore, cfg.Auth, cfg.S3.Region, cfg.S3.AccountID, log)

	// Domain engine: metadata on the shared kv store, bodies in the data store.
	engine := s3.New(store.kv, s3.Options{
		Region:        cfg.S3.Region,
		AccountID:     cfg.S3.AccountID,
		Data:          store.data,
		MaxObjectSize: cfg.S3.MaxObjectSizeBytes,
	})
	defer engine.Close()
	seedInitialBuckets(engine, cfg.S3.InitialBuckets, log)
	handler := handlers.NewHandler(engine, log, handlers.Options{BaseDomains: cfg.S3.BaseDomains})
	stopGC := startBackgroundGC(engine, cfg.S3, log)
	defer stopGC()

	// API middleware chain from the shared components (outermost first). The
	// request ID middleware runs first so auth errors carry x-amz-request-id.
	middlewares := []middleware.Middleware{requestIDMiddleware}
	if cfg.RequestLogging.IsEnabled() {
		middlewares = append(middlewares, middleware.RequestLogger(log))
	}
	var iam *iamauth.Enforcement
	if cfg.Auth.IsEnabled() {
		iam = iamauth.Setup(iamauth.Options{
			Token: cfg.OpenAWS.Token, Config: cfg.OpenAWS.IAM, Service: "s3", Account: cfg.S3.AccountID,
			Map: resourceMapper(engine, cfg.S3.BaseDomains),
		})
		var anonymous func(*http.Request) (*http.Request, error)
		if cfg.S3.AnonymousAccessEnabled() {
			anonymous = anonymousAuthorizer(engine, cfg.S3.Region, cfg.S3.AccountID, cfg.S3.BaseDomains)
			log.Info("anonymous access enabled: unsigned requests are authorized by public bucket policies")
		}
		middlewares = append(middlewares, newAuthMiddleware(credStore, cfg.S3.Region, iam, anonymous, log))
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
			mw, cleanup := middleware.PerKeyRateLimiter(cfg.RateLimit.RequestsPerSecond, cfg.RateLimit.Burst, func(r *http.Request) string {
				return handlers.Operation(r, cfg.S3.BaseDomains)
			})
			middlewares = append(middlewares, mw)
			defer cleanup()
		} else {
			middlewares = append(middlewares, middleware.GlobalRateLimiter(cfg.RateLimit.RequestsPerSecond, cfg.RateLimit.Burst))
		}
	}
	// The S3 REST API owns every path ("/<bucket>/<key>"); the admin API
	// (console.Setup) is matched before it.
	mux := http.Handler(handler)

	// Optional admin API (/openaws/admin/v1/) and openaws console registration.
	uiURL := ""
	if cfg.UI.Enabled {
		uiURL = console.HTTPURL(fmt.Sprintf("localhost:%d", cfg.UI.Port), false)
	}
	apiHandler, stopConsole := console.Setup(cfg.OpenAWS, console.Service{
		Name:          "s3",
		Title:         "OpenS3",
		Description:   "Simple Storage Service (buckets, objects, multipart uploads, versioning, presigned URLs)",
		Region:        cfg.S3.Region,
		AccountID:     cfg.S3.AccountID,
		AuthEnabled:   cfg.Auth.IsEnabled(),
		DefaultAPIURL: console.HTTPURL(cfg.S3.NodeAddress, cfg.Server.TLS.Enabled),
		DefaultUIURL:  uiURL,
		Credentials:   credStore,
		Overview:      ui.Overview(engine),
	}, middleware.Chain(middlewares...)(mux), log)
	defer stopConsole()
	// The LLM documentation (llm.txt) is public; signed requests keep the
	// path for the S3 API ("llm.txt" is a valid bucket name).
	apiHandler = serverbase.WithLLMDoc(llmDoc, apiHandler, isSigned)

	apiTLS, err := tlsconfig.LoadFromConfig(cfg.Server.TLS)
	if err != nil {
		log.Fatalf("failed to load API TLS config: %v", err)
	}
	// No read/write timeouts: object uploads and downloads can be large
	// (headers still time out through serverbase's ReadHeaderTimeout).
	apiServer := serverbase.New(cfg.Server.Port, apiHandler, apiTLS, 0, 0, 120*time.Second)
	if apiTLS != nil {
		apiServer.SetCertFiles(cfg.Server.TLS.CertFile, cfg.Server.TLS.KeyFile)
	}

	servers := map[string]server{"API": apiServer}
	if cfg.Environment != env.LOCAL {
		servers["health"] = health.NewServer(cfg.Health.Port, nil)
	}
	if cfg.UI.Enabled {
		endpoint := fmt.Sprintf("http://%s", cfg.S3.NodeAddress)
		servers["UI"] = ui.NewServer(cfg.UI.Port, engine, credStore, endpoint, cfg.S3.Region,
			cfg.S3.AccountID, cfg.Metrics.Enabled, log).SetLLMDoc(llmDoc).SetAuth(iamauth.UIAuth(iamauth.UIOptions{Service: "s3", Title: "OpenS3", AuthEnabled: cfg.Auth.IsEnabled(), Tokens: cfg.OpenAWS.UITokens(), AllowedHosts: cfg.UI.AllowedHosts, Credentials: credStore, IAM: iam, Log: log}))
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

// requestIDMiddleware assigns the S3 request ID before authentication, so
// auth error documents carry the same RequestId as the x-amz-request-id
// header.
func requestIDMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("x-amz-request-id", strings.ToUpper(id.NewHexID()[:16]))
		next.ServeHTTP(w, r)
	})
}

// startBackgroundGC periodically expires stale multipart uploads and sweeps
// unreferenced object bodies. It returns a stop function.
func startBackgroundGC(engine *s3.Engine, cfg S3Config, log logger.LoggerInterface) func() {
	interval := time.Duration(cfg.GCIntervalSeconds) * time.Second
	if cfg.GCIntervalSeconds == 0 {
		interval = time.Hour
	}
	if interval <= 0 {
		return func() {}
	}
	ttl := time.Duration(cfg.MultipartUploadTTLHours) * time.Hour
	if ttl <= 0 {
		ttl = 7 * 24 * time.Hour
	}
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if n, err := engine.ExpireUploads(ctx, ttl); err != nil {
					log.Errorf("expiring multipart uploads: %v", err)
				} else if n > 0 {
					log.Infof("aborted %d stale multipart uploads", n)
				}
				if n, err := engine.RunGC(ctx); err != nil {
					log.Errorf("object data GC: %v", err)
				} else if n > 0 {
					log.Infof("removed %d unreferenced object bodies", n)
				}
			}
		}
	}()
	return cancel
}
