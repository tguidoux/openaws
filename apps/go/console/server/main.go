// Command console is the optional openaws console: one web UI for every
// registered openaws service, onboarding, and cross-service access keys.
package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/tguidoux/openaws/pkgs/v1/common/config"
	env "github.com/tguidoux/openaws/pkgs/v1/common/environment"
	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
	"github.com/tguidoux/openaws/pkgs/v1/server/health"
	"github.com/tguidoux/openaws/pkgs/v1/server/serverbase"
)

// defaultConfigPath resolves the config file: $CONFIG_PATH, then ./config.yaml,
// then the copy bundled next to the executable (container image).
func defaultConfigPath() string {
	if p := os.Getenv(config.DefaultConfigEnvVar); p != "" {
		return p
	}
	candidates := []string{config.DefaultConfigPath}
	if exe, err := os.Executable(); err == nil {
		candidates = append(candidates, exe+".runfiles/_main/apps/go/console/server/config.yaml")
	}
	candidates = append(candidates, "/apps/go/console/server/config.yaml")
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

func main() {
	cfg := config.NewConfig[ServerConfig](defaultConfigPath()).Config
	log := logger.New("openaws-console", logger.UncontextualLoggerType, parseLogLevel(cfg.Log.Level))
	if err := cfg.Validate(); err != nil {
		log.Fatalf("invalid configuration: %v", err)
	}
	if cfg.OpenAWS.Token == "" {
		log.Warning("openaws.token is empty: services cannot register and access keys cannot be managed")
	}
	if !cfg.Console.LoginEnabled() {
		log.Warning("console login is disabled: restrict network access to the console")
	}

	state, err := loadState(cfg.Console.StatePath, settings{
		DisplayName: cfg.Console.DisplayName, Region: cfg.Console.Region, AccountID: cfg.Console.AccountID,
	})
	if err != nil {
		log.Fatalf("%v", err)
	}

	a := newApp(cfg, state, log)
	srv := serverbase.New(cfg.Server.Port, a.routes(), nil, 30*time.Second, 60*time.Second, 120*time.Second)

	var healthSrv *health.Server
	if cfg.Environment != env.LOCAL {
		healthSrv = health.NewServer(cfg.Health.Port, nil)
		go func() {
			if err := healthSrv.Start(); err != nil && !errors.Is(err, http.ErrServerClosed) {
				log.Errorf("health server: %v", err)
			}
		}()
	}

	errc := make(chan error, 1)
	go func() {
		log.Infof("openaws console listening on :%d", cfg.Server.Port)
		if err := srv.Start(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errc <- err
		}
	}()

	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	select {
	case <-quit:
	case err := <-errc:
		log.Errorf("console server: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = srv.Stop(ctx)
	if healthSrv != nil {
		_ = healthSrv.Stop(ctx)
	}
	log.Info("console stopped")
}
