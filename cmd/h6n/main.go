// Command h6n runs the API, worker, migrations, demo seed, and importers.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/hiljaker/h6n/internal/api"
	"github.com/hiljaker/h6n/internal/clock"
	"github.com/hiljaker/h6n/internal/config"
	"github.com/hiljaker/h6n/internal/importer"
	"github.com/hiljaker/h6n/internal/metrics"
	"github.com/hiljaker/h6n/internal/notify"
	"github.com/hiljaker/h6n/internal/secure"
	"github.com/hiljaker/h6n/internal/seed"
	"github.com/hiljaker/h6n/internal/store"
	"github.com/hiljaker/h6n/internal/worker"
)

var version = "dev"

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	var err error
	switch os.Args[1] {
	case "serve":
		err = cmdServe(os.Args[2:])
	case "migrate":
		err = cmdMigrate()
	case "seed":
		err = cmdSeed(os.Args[2:])
	case "import":
		err = cmdImport(os.Args[2:])
	case "version":
		fmt.Println("h6n", version)
		return
	case "help", "-h", "--help":
		usage()
		return
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n\n", os.Args[1])
		usage()
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprint(os.Stderr, `h6n - open-source on-call, escalation, and postmortem for small teams

Usage:
  h6n serve                      Run API, worker, and embedded dashboard
  h6n migrate                    Apply embedded database migrations
  h6n seed --demo                Create the demo workspace (password from --password or H6N_SEED_PASSWORD)
  h6n import oncall --url URL --api-token TOKEN --workspace SLUG [--apply]
  h6n import opsgenie --api-key KEY [--region us|eu] --workspace SLUG [--apply]
  h6n version

Configuration is read from environment variables (see .env.example).
`)
}

func loadConfig() (config.Config, error) {
	cfg, err := config.Load(os.Getenv)
	if err != nil {
		return cfg, err
	}
	return cfg, nil
}

func newLogger(cfg config.Config) *slog.Logger {
	h := slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: cfg.LogLevel})
	return slog.New(h).With("service", "h6n", "env", cfg.Env, "version", version)
}

func newBox(cfg config.Config) (*secure.SecretBox, error) {
	return secure.NewSecretBox(cfg.SecretKey)
}

func cmdMigrate() error {
	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	if err := store.Migrate(cfg.MigrateDatabaseURL); err != nil {
		return err
	}
	fmt.Println("migrations applied")
	return nil
}

func cmdServe(args []string) error {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	if err := fs.Parse(args); err != nil {
		return err
	}
	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	logger := newLogger(cfg)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := store.Migrate(cfg.MigrateDatabaseURL); err != nil {
		return fmt.Errorf("migrate database: %w", err)
	}
	st, err := store.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer st.Close()
	box, err := newBox(cfg)
	if err != nil {
		return err
	}
	clk := clock.System{}
	dispatcher := notify.NewDispatcher(logger)
	m := metrics.New()

	if cfg.BootstrapEmail != "" && cfg.BootstrapPassword != "" {
		hash, err := secure.HashPassword(cfg.BootstrapPassword)
		if err != nil {
			return fmt.Errorf("bootstrap password: %w", err)
		}
		res, err := st.BootstrapIfEmpty(ctx, cfg.WorkspaceName, cfg.WorkspaceSlug, cfg.BootstrapEmail, "Owner", hash)
		if err != nil {
			return fmt.Errorf("bootstrap: %w", err)
		}
		if res.Created {
			logger.Info("bootstrap workspace created", "workspace", res.Workspace.Slug, "email", res.User.Email)
		}
	}

	srv := api.New(cfg, st, box, clk, logger, dispatcher, m)
	httpSrv := &http.Server{
		Addr:              fmt.Sprintf(":%d", cfg.Port),
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       90 * time.Second,
	}

	workerErr := make(chan error, 1)
	if cfg.WorkerEnabled {
		w := &worker.Worker{
			Store: st, Clock: clk, Box: box, Dispatcher: dispatcher, BaseURL: cfg.BaseURL,
			Interval: cfg.WorkerInterval, MaxDeliveryAttempts: cfg.DeliveryMaxAttempt, Logger: logger, Metrics: m,
		}
		go func() {
			workerErr <- w.Run(ctx)
		}()
	}

	serveErr := make(chan error, 1)
	go func() {
		logger.Info("h6n listening", "addr", httpSrv.Addr, "base_url", cfg.BaseURL)
		if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			serveErr <- err
		}
		close(serveErr)
	}()

	select {
	case <-ctx.Done():
		logger.Info("shutdown signal received")
	case err := <-serveErr:
		if err != nil {
			return err
		}
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := httpSrv.Shutdown(shutdownCtx); err != nil {
		logger.Warn("http shutdown error", "error", err)
	}
	if cfg.WorkerEnabled {
		select {
		case werr := <-workerErr:
			if werr != nil {
				logger.Warn("worker exited with error", "error", werr)
			}
		case <-time.After(5 * time.Second):
			logger.Warn("worker did not stop within timeout")
		}
	}
	logger.Info("h6n stopped")
	return nil
}

func cmdSeed(args []string) error {
	fs := flag.NewFlagSet("seed", flag.ContinueOnError)
	demo := fs.Bool("demo", false, "create the demo workspace")
	password := fs.String("password", "", "password for demo accounts (default: H6N_SEED_PASSWORD or built-in demo password)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if !*demo {
		return errors.New("only --demo seed is supported")
	}
	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	if cfg.Env == "production" {
		return errors.New("seed --demo is disabled in production (H6N_ENV=production)")
	}
	ctx := context.Background()
	if err := store.Migrate(cfg.MigrateDatabaseURL); err != nil {
		return fmt.Errorf("migrate database: %w", err)
	}
	st, err := store.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer st.Close()
	box, err := newBox(cfg)
	if err != nil {
		return err
	}
	pw := *password
	if pw == "" {
		pw = os.Getenv("H6N_SEED_PASSWORD")
	}
	res, err := seed.Demo(ctx, st, box, cfg.BaseURL, pw, time.Now().UTC())
	if err != nil {
		return err
	}
	if res.AlreadySeeded {
		fmt.Println("demo workspace already exists; nothing changed")
		fmt.Printf("login: workspace=%s email=%s (password unchanged)\n", seed.DemoSlug, seed.DemoEmail)
		return nil
	}
	fmt.Println("demo workspace created")
	fmt.Printf("url:      %s\n", cfg.BaseURL)
	fmt.Printf("workspace: %s\n", res.WorkspaceSlug)
	fmt.Printf("email:     %s\n", res.LoginEmail)
	fmt.Printf("password:  %s\n", res.LoginPassword)
	fmt.Printf("routing_key: %s\n", res.RoutingKey)
	fmt.Printf("endpoint:    %s\n", res.Endpoint)
	fmt.Println("note: demo credentials are for local evaluation only")
	return nil
}

func cmdImport(args []string) error {
	if len(args) < 1 {
		return errors.New("usage: h6n import <oncall|opsgenie> [flags]")
	}
	switch args[0] {
	case "oncall":
		fs := flag.NewFlagSet("import oncall", flag.ContinueOnError)
		baseURL := fs.String("url", "", "Grafana OnCall base URL")
		token := fs.String("api-token", "", "read-only OnCall API token")
		workspace := fs.String("workspace", "", "target workspace slug")
		apply := fs.Bool("apply", false, "write the plan; without it only a preview is printed")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if *workspace == "" {
			return errors.New("--workspace is required")
		}
		cfg, err := loadConfig()
		if err != nil {
			return err
		}
		if !*apply {
			// Preview needs only the remote OnCall API.
			rep, err := importer.PlanOnCall(context.Background(), *baseURL, *token)
			if err != nil {
				return err
			}
			rep.Workspace = *workspace
			return printReport(rep)
		}
		ctx := context.Background()
		if err := store.Migrate(cfg.MigrateDatabaseURL); err != nil {
			return err
		}
		st, err := store.Open(ctx, cfg.DatabaseURL)
		if err != nil {
			return err
		}
		defer st.Close()
		ws, err := st.WorkspaceBySlug(ctx, *workspace)
		if err != nil {
			return fmt.Errorf("workspace %q: %w", *workspace, err)
		}
		rep, err := importer.PlanOnCall(ctx, *baseURL, *token)
		if err != nil {
			return err
		}
		rep.Workspace = *workspace
		if err := importer.Apply(ctx, st, ws.ID, rep); err != nil {
			return err
		}
		rep.Applied = true
		return printReport(rep)
	case "opsgenie":
		fs := flag.NewFlagSet("import opsgenie", flag.ContinueOnError)
		apiKey := fs.String("api-key", "", "read-only Opsgenie API key")
		region := fs.String("region", "us", "us or eu")
		workspace := fs.String("workspace", "", "target workspace slug")
		apply := fs.Bool("apply", false, "write the plan; without it only a preview is printed")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if *workspace == "" {
			return errors.New("--workspace is required")
		}
		cfg, err := loadConfig()
		if err != nil {
			return err
		}
		rep, err := importer.PlanOpsgenie(context.Background(), *apiKey, *region)
		if err != nil {
			return err
		}
		rep.Workspace = *workspace
		if *apply {
			ctx := context.Background()
			if err := store.Migrate(cfg.MigrateDatabaseURL); err != nil {
				return err
			}
			st, err := store.Open(ctx, cfg.DatabaseURL)
			if err != nil {
				return err
			}
			defer st.Close()
			ws, err := st.WorkspaceBySlug(ctx, *workspace)
			if err != nil {
				return fmt.Errorf("workspace %q: %w", *workspace, err)
			}
			if err := importer.Apply(ctx, st, ws.ID, rep); err != nil {
				return err
			}
			rep.Applied = true
		}
		return printReport(rep)
	default:
		return fmt.Errorf("unknown import source %q (use oncall or opsgenie)", args[0])
	}
}

func printReport(rep *importer.Report) error {
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(rep)
}

var _ = strings.TrimSpace
