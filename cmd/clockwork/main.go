// Command clockwork runs the Clockwork server.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"
	_ "time/tzdata" // embed the IANA timezone database so schedules work in minimal containers

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/farhan-hilmy/clockwork/internal/apps"
	"github.com/farhan-hilmy/clockwork/internal/config"
	"github.com/farhan-hilmy/clockwork/internal/executions"
	"github.com/farhan-hilmy/clockwork/internal/executor"
	"github.com/farhan-hilmy/clockwork/internal/httpapi"
	"github.com/farhan-hilmy/clockwork/internal/metrics"
	"github.com/farhan-hilmy/clockwork/internal/monitors"
	"github.com/farhan-hilmy/clockwork/internal/retention"
	"github.com/farhan-hilmy/clockwork/internal/runners"
	"github.com/farhan-hilmy/clockwork/internal/scheduler"
	"github.com/farhan-hilmy/clockwork/internal/store"
	"github.com/farhan-hilmy/clockwork/internal/tasks"
	"github.com/farhan-hilmy/clockwork/internal/webhooks"
)

// version is overridden at build time with -ldflags "-X main.version=...".
var version = "dev"

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "clockwork:", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load(os.Getenv)
	if err != nil {
		return fmt.Errorf("configuration:\n%w", err)
	}
	logger := newLogger(cfg)
	slog.SetDefault(logger)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	pool, err := store.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer pool.Close()

	if err := store.Migrate(ctx, pool); err != nil {
		return err
	}
	logger.Info("database ready")
	checkClock(ctx, pool, logger)

	taskSvc := tasks.NewService(tasks.NewPostgresRepository(pool), tasks.Options{
		AllowShell:    cfg.EnableShell,
		AppMaxTasks:   cfg.AppMaxTasks,
		AppMaxTimeout: cfg.AppMaxTimeout,
	})
	if cfg.EnableShell {
		logger.Warn("shell runner is ENABLED: anyone with the admin token can run commands as this process's user")
	}

	run := map[tasks.RunnerType]runners.Runner{
		tasks.RunnerHTTP: runners.NewHTTP(runners.HTTPOptions{DenyPrivate: cfg.HTTPDenyPrivate, UserAgent: "Clockwork/" + version}),
	}
	if cfg.EnableShell {
		run[tasks.RunnerShell] = &runners.Shell{}
	}
	if cfg.HTTPDenyPrivate {
		logger.Info("HTTP tasks may only reach public addresses (CLOCKWORK_HTTP_DENY_PRIVATE=true)")
	}

	// Metrics are always recorded (cheap); /metrics serves them only with CLOCKWORK_METRICS_TOKEN set.
	m := metrics.New(metrics.Options{DB: pool, Version: version, Workers: cfg.Workers})
	if cfg.MetricsToken != "" {
		logger.Info("Prometheus metrics enabled at /metrics")
	}

	// The scheduler and executor stop with ctx (SIGTERM). Wait for both before the
	// database pool closes: the scheduler's pass finishes or rolls back, and the
	// executor records every in-flight run (interrupting them after the grace period).
	sched := scheduler.New(pool, scheduler.Options{
		Interval:     cfg.SchedulerInterval,
		MisfireGrace: cfg.MisfireGrace,
		Metrics:      m,
		Logger:       logger,
	})
	exec := executor.New(pool, executor.Options{
		Workers:       cfg.Workers,
		ShutdownGrace: cfg.ShutdownTimeout,
		Runners:       run,
		Metrics:       m,
		Logger:        logger,
		// Applications' HTTP tasks may only reach public addresses unless the operator allows more.
		AppsMayReachPrivate: cfg.AppHTTPAllowPrivate,
		AppMaxRunning:       cfg.AppMaxRunning,
		AppMaxTimeout:       cfg.AppMaxTimeout,
	})
	var background sync.WaitGroup
	background.Go(func() { sched.Run(ctx) })
	background.Go(func() { exec.Run(ctx) })
	dispatcher := webhooks.NewDispatcher(pool, webhooks.DispatcherOptions{
		DenyPrivate:          cfg.HTTPDenyPrivate,
		AppsMayReachPrivate:  cfg.AppHTTPAllowPrivate,
		DefaultApplicationID: tasks.DefaultApplicationID,
		UserAgent:            "Clockwork-Webhooks/" + version,
		Metrics:              m,
		Logger:               logger,
	})
	background.Go(func() { dispatcher.Run(ctx) })
	sweeper := retention.New(pool, retention.Options{Keep: cfg.Retention, Metrics: m, Logger: logger})
	background.Go(func() { sweeper.Run(ctx) })
	monitorSvc := monitors.NewService(pool, monitors.Options{
		MaxPerApplication: cfg.AppMaxMonitors,
		PublicURL:         cfg.PublicURL,
		Metrics:           m,
		Logger:            logger,
	})
	background.Go(func() { monitorSvc.Run(ctx) })
	defer func() {
		stop() // also covers returning on an HTTP server error
		background.Wait()
		logger.Info("stopped")
	}()

	webhookSvc := webhooks.NewService(pool, nil)
	webhookSvc.MaxPerApplication = cfg.AppMaxWebhooks

	srv := &http.Server{
		Addr: cfg.HTTPAddr,
		Handler: httpapi.NewRouter(httpapi.Deps{
			Tasks:        taskSvc,
			Executions:   executions.NewService(executions.NewPostgresRepository(pool), nil),
			Webhooks:     webhookSvc,
			Monitors:     monitorSvc,
			Retention:    cfg.Retention,
			Apps:         apps.NewService(apps.NewPostgresRepository(pool), nil),
			DB:           pool,
			AdminToken:   cfg.AdminToken,
			WebDir:       cfg.WebDir,
			Logger:       logger,
			Version:      version,
			Metrics:      m,
			MetricsToken: cfg.MetricsToken,
		}),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		logger.Info("listening", "addr", cfg.HTTPAddr, "version", version, "web_ui", cfg.WebDir != "")
		if err := srv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
		close(errCh)
	}()

	select {
	case err := <-errCh:
		return fmt.Errorf("http server: %w", err)
	case <-ctx.Done():
	}

	logger.Info("shutting down", "timeout", cfg.ShutdownTimeout)
	shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		return fmt.Errorf("graceful shutdown: %w", err)
	}
	return nil
}

// checkClock compares this host's clock with the database's. Several instances
// share leases, written and checked with each instance's own clock, so a
// skewed clock can let one instance recover another's live run. It only
// warns: a single instance is unaffected, and refusing to start would turn
// an NTP hiccup into an outage. clockwork_clock_skew_seconds keeps measuring.
func checkClock(ctx context.Context, pool *pgxpool.Pool, logger *slog.Logger) {
	cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	skew, err := store.ClockSkew(cctx, pool)
	switch {
	case err != nil:
		logger.Warn("could not compare this host's clock with the database's", "err", err)
	case skew > store.MaxClockSkew || skew < -store.MaxClockSkew:
		logger.Warn("this host's clock differs from the database's by more than 1s; with several instances, sync every host with NTP",
			"skew", skew.Round(time.Millisecond))
	default:
		logger.Info("clock checked against the database", "skew", skew.Round(time.Millisecond))
	}
}

func newLogger(cfg config.Config) *slog.Logger {
	opts := &slog.HandlerOptions{Level: cfg.LogLevel}
	if cfg.LogFormat == "text" {
		return slog.New(slog.NewTextHandler(os.Stdout, opts))
	}
	return slog.New(slog.NewJSONHandler(os.Stdout, opts))
}
