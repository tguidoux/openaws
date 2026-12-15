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

	"github.com/tguidoux/openaws/apps/go/cloudwatch/server/handlers"
	"github.com/tguidoux/openaws/apps/go/cloudwatch/server/intake"
	cwmetrics "github.com/tguidoux/openaws/apps/go/cloudwatch/server/metrics"
	"github.com/tguidoux/openaws/apps/go/cloudwatch/server/otlpgrpc"
	"github.com/tguidoux/openaws/apps/go/cloudwatch/server/promapi"
	"github.com/tguidoux/openaws/apps/go/cloudwatch/server/statsdudp"
	"github.com/tguidoux/openaws/apps/go/cloudwatch/server/ui"
	"github.com/tguidoux/openaws/pkgs/v1/cloudwatch"
	"github.com/tguidoux/openaws/pkgs/v1/cloudwatch/dashboard"
	"github.com/tguidoux/openaws/pkgs/v1/cloudwatch/promql"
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
		candidates = append(candidates, exe+".runfiles/_main/apps/go/cloudwatch/server/config.yaml")
	}
	candidates = append(candidates, "/apps/go/cloudwatch/server/config.yaml")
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
	log := logger.New("cloudwatch-server", logger.UncontextualLoggerType, parseLogLevel(cfg.Log.Level))

	if err := cfg.Validate(); err != nil {
		log.Fatalf("invalid configuration: %v", err)
	}
	log.Info("starting OpenCloudWatch server", map[string]any{
		"host":        cfg.Server.Host,
		"port":        cfg.Server.Port,
		"storageType": orDefault(cfg.Cloudwatch.StorageType, "memory"),
		"environment": cfg.Environment,
	})

	st, err := openStorage(cfg.Cloudwatch)
	if err != nil {
		log.Fatalf("failed to open storage: %v", err)
	}
	defer st.close()
	credStore := st.credentials
	seedInitialCredentials(credStore, cfg.Auth, cfg.Cloudwatch.Region, cfg.Cloudwatch.AccountID, log)

	engine := cloudwatch.New(st.kv, cloudwatch.Options{Region: cfg.Cloudwatch.Region, Retention: cloudwatch.Retention{
		Raw:    time.Duration(cfg.Retention.RawHours) * time.Hour,
		Minute: time.Duration(cfg.Retention.MinuteDays) * 24 * time.Hour,
		Hour:   time.Duration(cfg.Retention.HourDays) * 24 * time.Hour,
	}})
	for _, t := range engine.Tiers() {
		log.Infof("storage tier %s", t)
	}
	stopCompaction := startCompaction(engine, cfg.Retention.CompactionInterval(), log)
	defer stopCompaction()
	if cfg.Alarms.IsEvaluationEnabled() {
		stopAlarms := startAlarmEvaluation(engine, cfg.Alarms.EvaluationInterval(), log)
		defer stopAlarms()
	} else {
		log.Info("alarm evaluation disabled")
	}

	// CloudWatch API (SigV4).
	var cwHandler http.Handler = handlers.NewHandler(engine, cfg.Cloudwatch.AccountID, log)
	var iam *iamauth.Enforcement
	if cfg.Auth.IsEnabled() {
		iam = iamauth.Setup(iamauth.Options{
			Token: cfg.OpenAWS.Token, Config: cfg.OpenAWS.IAM, Service: "cloudwatch", Account: cfg.Cloudwatch.AccountID,
			Map: cloudwatchResourceMapper(engine, cfg.Cloudwatch.AccountID),
		})
		cwHandler = newAuthMiddleware(credStore, cfg.Cloudwatch.Region, iam, log)(cwHandler)
		if iam.Enabled() {
			log.Infof("OpenIAM authentication and authorization enabled for the CloudWatch API (%s)", cfg.OpenAWS.IAM.URL)
		} else {
			log.Info("SigV4 authentication enabled for the CloudWatch API")
		}
	} else {
		log.Info("authentication disabled for the CloudWatch API")
	}

	// Intakes (API keys).
	auth := &intake.Authenticator{DefaultAccount: cfg.Cloudwatch.AccountID, AcceptAccessKeyID: cfg.Intake.AcceptAccessKeyID}
	if cfg.IntakeAuthRequired() {
		auth.SigV4 = intake.NewSigV4Verifier(credStore, iam, cfg.Cloudwatch.Region, cfg.Intake.MaxBodyBytes, log)
	}
	if cfg.IntakeAuthRequired() && iam.Enabled() {
		auth.IAM = intake.OpenIAMKeys(iam, cfg.Cloudwatch.AccountID)
		log.Info("OpenIAM authentication enabled for the intakes (SigV4, or API keys \"<accessKeyId>:<secretAccessKey>\" with X-Amz-Security-Token for temporary credentials)")
	} else if cfg.IntakeAuthRequired() {
		auth.Credentials = credStore
		log.Info("API key and SigV4 authentication enabled for the intakes")
	} else {
		log.Info("authentication disabled for the intakes")
	}
	sink := &intake.Sink{Engine: engine, Log: log}
	intakeMux := http.NewServeMux()
	intake.Routes(intakeMux, intake.Options{
		Sink:                 sink,
		Auth:                 auth,
		DatadogNamespace:     orDefault(cfg.Intake.Datadog.Namespace, "Datadog"),
		OTLPNamespace:        orDefault(cfg.Intake.OTLP.Namespace, "OTLP"),
		PrometheusNamespace:  orDefault(cfg.Intake.RemoteWrite.Namespace, "Prometheus"),
		OTLPResourceDims:     cfg.Intake.OTLP.ResourceAttributes,
		DatadogEnabled:       cfg.Intake.Datadog.Enabled,
		OTLPEnabled:          cfg.Intake.OTLP.Enabled,
		RemoteWriteEnabled:   cfg.Intake.RemoteWrite.Enabled,
		MaxBodyBytes:         cfg.Intake.MaxBodyBytes,
		MaxDecompressedBytes: cfg.Intake.MaxDecompressedBytes,
	})

	// Prometheus query API (API keys, like the intakes).
	rt := &router{cloudwatch: cwHandler, intakes: intakeMux}
	var dashboardPromQL dashboard.PromQLFunc
	if cfg.Prometheus.Enabled {
		promEngine := &promql.Engine{LookbackDelta: time.Duration(cfg.Prometheus.LookbackSeconds) * time.Second}
		dashboardPromQL = promapi.RangeSeries(engine, promEngine)
		promMux := http.NewServeMux()
		(&promapi.API{
			Engine:  engine,
			PromQL:  promEngine,
			Account: auth.QueryAccount,
			Log:     log,
			Timeout: time.Duration(cfg.Prometheus.QueryTimeoutSeconds) * time.Second,
			Version: version,
		}).Routes(promMux)
		rt.prom = promMux
	}

	// Optional admin API (/openaws/admin/v1/) and openaws console registration.
	uiURL := ""
	if cfg.UI.Enabled {
		uiURL = console.HTTPURL(fmt.Sprintf("localhost:%d", cfg.UI.Port), false)
	}
	var middlewares []middleware.Middleware
	if cfg.RequestLogging.IsEnabled() {
		middlewares = append(middlewares, middleware.RequestLogger(log))
	}
	if cfg.RateLimit.Enabled {
		middlewares = append(middlewares, middleware.GlobalRateLimiter(cfg.RateLimit.RequestsPerSecond, cfg.RateLimit.Burst))
	}
	var apiHandler http.Handler = middleware.Chain(middlewares...)(rt)
	apiHandler, stopConsole := console.Setup(cfg.OpenAWS, console.Service{
		Name:          "cloudwatch",
		Title:         "OpenCloudWatch",
		Description:   "CloudWatch Metrics with Datadog, OTLP, Prometheus remote_write and StatsD intake",
		Region:        cfg.Cloudwatch.Region,
		AccountID:     cfg.Cloudwatch.AccountID,
		AuthEnabled:   cfg.Auth.IsEnabled(),
		DefaultAPIURL: console.HTTPURL(cfg.Cloudwatch.NodeAddress, cfg.Server.TLS.Enabled),
		DefaultUIURL:  uiURL,
		Credentials:   credStore,
		Overview:      ui.Overview(engine, cfg.Cloudwatch.AccountID),
	}, apiHandler, log)
	defer stopConsole()
	// The LLM documentation (llm.txt) is public: served before authentication.
	apiHandler = serverbase.WithLLMDoc(llmDoc, apiHandler)

	apiTLS, err := tlsconfig.LoadFromConfig(cfg.Server.TLS)
	if err != nil {
		log.Fatalf("failed to load API TLS config: %v", err)
	}
	apiServer := serverbase.New(cfg.Server.Port, apiHandler, apiTLS,
		30*time.Second, 2*time.Minute+10*time.Second, 120*time.Second)
	if apiTLS != nil {
		apiServer.SetCertFiles(cfg.Server.TLS.CertFile, cfg.Server.TLS.KeyFile)
	}

	servers := map[string]server{"API": apiServer}
	if cfg.Intake.OTLP.Enabled && cfg.Intake.OTLP.GRPC.Enabled {
		grpcTLS, err := tlsconfig.LoadFromConfig(cfg.Intake.OTLP.GRPC.TLS)
		if err != nil {
			log.Fatalf("failed to load OTLP gRPC TLS config: %v", err)
		}
		maxRecv := int(orDefault(cfg.Intake.MaxDecompressedBytes, int64(64<<20)))
		proc := intake.NewOTLPProcessor(sink, orDefault(cfg.Intake.OTLP.Namespace, "OTLP"), cfg.Intake.OTLP.ResourceAttributes)
		servers["OTLP gRPC"] = otlpgrpc.New(cfg.Server.Host, orDefault(cfg.Intake.OTLP.GRPC.Port, 4317), proc, auth, maxRecv, grpcTLS)
	}
	if cfg.Intake.StatsD.Enabled {
		servers["StatsD UDP"] = statsdudp.New(cfg.Server.Host, orDefault(cfg.Intake.StatsD.Port, 8125),
			orDefault(cfg.Intake.StatsD.Namespace, "StatsD"), orDefault(cfg.Intake.StatsD.AccountID, cfg.Cloudwatch.AccountID),
			time.Duration(cfg.Intake.StatsD.FlushIntervalSeconds)*time.Second, sink)
	}
	if cfg.Environment != env.LOCAL {
		servers["health"] = health.NewServer(cfg.Health.Port, nil)
	}
	if cfg.UI.Enabled {
		servers["UI"] = ui.NewServer(ui.Options{
			Port:           cfg.UI.Port,
			Engine:         engine,
			Credentials:    credStore,
			EndpointURL:    console.HTTPURL(cfg.Cloudwatch.NodeAddress, cfg.Server.TLS.Enabled),
			Region:         cfg.Cloudwatch.Region,
			AccountID:      cfg.Cloudwatch.AccountID,
			MetricsEnabled: cfg.Metrics.Enabled,
			Intakes:        intakeInfo(cfg),
			PromQL:         dashboardPromQL,
			IAM:            iam,
			Log:            log,
		}).SetLLMDoc(llmDoc).SetAuth(iamauth.UIAuth(iamauth.UIOptions{Service: "cloudwatch", Title: "OpenCloudWatch", AuthEnabled: cfg.Auth.IsEnabled(), Tokens: cfg.OpenAWS.UITokens(), AllowedHosts: cfg.UI.AllowedHosts, Credentials: credStore, IAM: iam, Log: log}))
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

// version is set at build time (x_defs) and reported by the Prometheus buildinfo endpoint.
var version = "dev"

// startCompaction applies retention periodically and keeps the series gauge up to date.
func startCompaction(engine *cloudwatch.Engine, every time.Duration, log logger.LoggerInterface) func() {
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		t := time.NewTicker(every)
		defer t.Stop()
		for {
			select {
			case <-stop:
				return
			case <-t.C:
				chunks, series, err := engine.Compact()
				if err != nil {
					log.Errorf("compaction failed: %v", err)
					continue
				}
				cwmetrics.CompactedChunks.Add(float64(chunks))
				if chunks > 0 || series > 0 {
					log.Infof("compaction removed %d chunks and %d expired series", chunks, series)
				}
				updateSeriesGauge(engine)
			}
		}
	}()
	updateSeriesGauge(engine)
	return func() {
		close(stop)
		<-done
	}
}

// startAlarmEvaluation evaluates every metric alarm periodically.
func startAlarmEvaluation(engine *cloudwatch.Engine, every time.Duration, log logger.LoggerInterface) func() {
	stop := make(chan struct{})
	done := make(chan struct{})
	log.Infof("evaluating alarms every %s", every)
	go func() {
		defer close(done)
		t := time.NewTicker(every)
		defer t.Stop()
		for {
			select {
			case <-stop:
				return
			case <-t.C:
				res, err := engine.EvaluateAlarms()
				if err != nil {
					log.Errorf("alarm evaluation failed: %v", err)
					continue
				}
				cwmetrics.AlarmEvaluations.Add(float64(res.Evaluated))
				cwmetrics.AlarmTransitions.Add(float64(res.Transitions))
				if res.Errors > 0 {
					log.Errorf("%d of %d alarms could not be evaluated", res.Errors, res.Evaluated)
				}
			}
		}
	}()
	return func() {
		close(stop)
		<-done
	}
}

func updateSeriesGauge(engine *cloudwatch.Engine) {
	accounts, err := engine.Accounts()
	if err != nil {
		return
	}
	total := 0
	for _, a := range accounts {
		if s, err := engine.AllSeries(a); err == nil {
			total += len(s)
		}
	}
	cwmetrics.Series.Set(float64(total))
}

// intakeInfo describes the enabled intakes for the UI setup page.
func intakeInfo(cfg ServerConfig) ui.Intakes {
	return ui.Intakes{
		APIKeyRequired:      cfg.IntakeAuthRequired(),
		Datadog:             cfg.Intake.Datadog.Enabled,
		DatadogNamespace:    orDefault(cfg.Intake.Datadog.Namespace, "Datadog"),
		OTLP:                cfg.Intake.OTLP.Enabled,
		OTLPNamespace:       orDefault(cfg.Intake.OTLP.Namespace, "OTLP"),
		OTLPGRPCPort:        grpcPort(cfg),
		RemoteWrite:         cfg.Intake.RemoteWrite.Enabled,
		PrometheusNamespace: orDefault(cfg.Intake.RemoteWrite.Namespace, "Prometheus"),
		PromQL:              cfg.Prometheus.Enabled,
		StatsDPort:          statsdPort(cfg),
		StatsDNamespace:     orDefault(cfg.Intake.StatsD.Namespace, "StatsD"),
	}
}

func grpcPort(cfg ServerConfig) int {
	if !cfg.Intake.OTLP.Enabled || !cfg.Intake.OTLP.GRPC.Enabled {
		return 0
	}
	return orDefault(cfg.Intake.OTLP.GRPC.Port, 4317)
}

func statsdPort(cfg ServerConfig) int {
	if !cfg.Intake.StatsD.Enabled {
		return 0
	}
	return orDefault(cfg.Intake.StatsD.Port, 8125)
}
