package main

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/tguidoux/openaws/apps/go/codedeploy/server/handlers"
	"github.com/tguidoux/openaws/apps/go/codedeploy/server/ui"
	"github.com/tguidoux/openaws/pkgs/v1/codedeploy"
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
		candidates = append(candidates, exe+".runfiles/_main/apps/go/codedeploy/server/config.yaml")
	}
	candidates = append(candidates, "/apps/go/codedeploy/server/config.yaml")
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
	log := logger.New("codedeploy-server", logger.UncontextualLoggerType, parseLogLevel(cfg.Log.Level))

	if err := cfg.Validate(); err != nil {
		log.Fatalf("invalid configuration: %v", err)
	}
	log.Info("starting OpenCodeDeploy server", map[string]any{
		"host":        cfg.Server.Host,
		"port":        cfg.Server.Port,
		"environment": cfg.Environment,
	})

	store, err := openStorage(cfg.Codedeploy)
	if err != nil {
		log.Fatalf("failed to open %s storage: %v", cfg.Codedeploy.StorageType, err)
	}
	defer func() {
		if err := store.close(); err != nil {
			log.Errorf("failed to close storage: %v", err)
		}
	}()
	credStore := store.credentials
	seedInitialCredentials(credStore, cfg.Auth, cfg.Codedeploy.Region, cfg.Codedeploy.AccountID, log)

	// Domain engine on the shared kv store.
	engine, err := codedeploy.New(store.kv, codedeploy.Options{
		Region:    cfg.Codedeploy.Region,
		AccountID: cfg.Codedeploy.AccountID,
	})
	if err != nil {
		log.Fatalf("failed to create codedeploy engine: %v", err)
	}
	stopDeployments := runDeploymentTicker(engine, cfg.Codedeploy.DeploymentTickSeconds, log)
	defer stopDeployments()
	handler := handlers.NewHandler(engine, log)

	// API middleware chain from the shared components (outermost first).
	var middlewares []middleware.Middleware
	if cfg.RequestLogging.IsEnabled() {
		middlewares = append(middlewares, middleware.RequestLogger(log))
	}
	var iam *iamauth.Enforcement
	if cfg.Auth.IsEnabled() {
		iam = iamauth.Setup(iamauth.Options{
			Token: cfg.OpenAWS.Token, Config: cfg.OpenAWS.IAM, Service: "codedeploy", Account: cfg.Codedeploy.AccountID,
			Map: resourceMapper(engine),
		})
		middlewares = append(middlewares, newAuthMiddleware(credStore, cfg.Codedeploy.Region, iam, log))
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
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		handleAPIRequest(w, r, handler)
	})
	// The protocol is detected first so authentication errors use it too.
	middlewares = append([]middleware.Middleware{handlers.WithProtocol}, middlewares...)

	// Optional admin API (/openaws/admin/v1/) and openaws console registration.
	uiURL := ""
	if cfg.UI.Enabled {
		uiURL = console.HTTPURL(fmt.Sprintf("localhost:%d", cfg.UI.Port), false)
	}
	apiHandler, stopConsole := console.Setup(cfg.OpenAWS, console.Service{
		Name:          "codedeploy",
		Title:         "OpenCodeDeploy",
		Description:   "AWS CodeDeploy",
		Region:        cfg.Codedeploy.Region,
		AccountID:     cfg.Codedeploy.AccountID,
		AuthEnabled:   cfg.Auth.IsEnabled(),
		DefaultAPIURL: console.HTTPURL(cfg.Codedeploy.NodeAddress, cfg.Server.TLS.Enabled),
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
		endpoint := fmt.Sprintf("http://%s", cfg.Codedeploy.NodeAddress)
		servers["UI"] = ui.NewServer(cfg.UI.Port, engine, credStore, endpoint, cfg.Codedeploy.Region,
			cfg.Codedeploy.AccountID, cfg.Metrics.Enabled, iam, log).SetLLMDoc(llmDoc).SetAuth(iamauth.UIAuth(iamauth.UIOptions{Service: "codedeploy", Title: "OpenCodeDeploy", AuthEnabled: cfg.Auth.IsEnabled(), Tokens: cfg.OpenAWS.UITokens(), AllowedHosts: cfg.UI.AllowedHosts, Credentials: credStore, IAM: iam, Log: log}))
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

// handleAPIRequest processes an incoming OpenCodeDeploy API request in AWS
// JSON 1.1 (action from the X-Amz-Target header, JSON body) or Smithy RPCv2
// CBOR (action from the /service/CodeDeploy_20141006/operation/ path, CBOR
// body, what current AWS SDKs send). Every action the handler does not
// implement returns a valid AWS error response.
func handleAPIRequest(w http.ResponseWriter, r *http.Request, handler *handlers.Handler) {
	if r.Method != http.MethodPost {
		handlers.WriteError(w, http.StatusMethodNotAllowed, "InvalidAction",
			fmt.Sprintf("Unsupported method %s: use POST", r.Method))
		return
	}

	protocol, action := handlers.DetectRequest(r)
	if action == "" {
		handlers.WriteError(w, http.StatusBadRequest, "UnknownOperationException",
			fmt.Sprintf("Missing or invalid %s header or RPCv2 operation path", handlers.TargetHeader))
		return
	}

	// Read the body (bounded) so it is available to action handlers.
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxRequestBodySize))
	if err != nil {
		handlers.WriteError(w, http.StatusInternalServerError, codedeploy.CodeInternal, "failed to read request body")
		return
	}
	body, err = handlers.ToJSON(protocol, body)
	if err != nil {
		handlers.WriteError(w, http.StatusBadRequest, "SerializationException", "Invalid CBOR request body")
		return
	}

	resp, apiErr := handler.Handle(handlers.WithAutoApprove(r.Context(), r), action, body)
	if apiErr != nil {
		handlers.WriteError(w, apiErr.Status, apiErr.Code, apiErr.Message)
		return
	}
	handlers.WriteResponse(w, protocol, resp.RequestID, resp.Body)
}

// maxRequestBodySize limits the request body to 1 MiB to prevent DoS via large bodies.
const maxRequestBodySize = 1 << 20 // 1 MiB

// runDeploymentTicker advances in-progress deployments every interval
// seconds (default 5) and returns a function that stops it.
func runDeploymentTicker(engine *codedeploy.Engine, intervalSeconds int, log logger.LoggerInterface) func() {
	if intervalSeconds <= 0 {
		intervalSeconds = 5
	}
	ticker := time.NewTicker(time.Duration(intervalSeconds) * time.Second)
	done := make(chan struct{})
	go func() {
		for {
			select {
			case <-ticker.C:
				if err := engine.Tick(); err != nil {
					log.Errorf("failed to advance deployments: %v", err)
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
