package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/example/aws-auto-ip-recovery/backend/internal/api"
	"github.com/example/aws-auto-ip-recovery/backend/internal/config"
	"github.com/example/aws-auto-ip-recovery/backend/internal/database"
	"github.com/example/aws-auto-ip-recovery/backend/internal/domain"
	"github.com/example/aws-auto-ip-recovery/backend/internal/jobs"
	"github.com/example/aws-auto-ip-recovery/backend/internal/notifications"
	"github.com/example/aws-auto-ip-recovery/backend/internal/probes"
	"github.com/example/aws-auto-ip-recovery/backend/internal/providers"
	"github.com/example/aws-auto-ip-recovery/backend/internal/recovery"
	"github.com/example/aws-auto-ip-recovery/backend/internal/security"
	"github.com/example/aws-auto-ip-recovery/backend/internal/store"
)

var version = "dev"
var commit = "unknown"
var buildTime = "unknown"

func main() {
	if e := run(); e != nil {
		slog.Error("awsair stopped", "error", e)
		os.Exit(1)
	}
}
func run() error {
	cfg, e := config.Load()
	if e != nil {
		return e
	}
	if cfg.Version == "dev" {
		cfg.Version = version
	}
	if cfg.Commit == "unknown" {
		cfg.Commit = commit
	}
	if cfg.BuildTime == "unknown" {
		cfg.BuildTime = buildTime
	}
	log := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: logLevel()}))
	slog.SetDefault(log)
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	db, e := database.Open(cfg.DatabaseDSN)
	if e != nil {
		return e
	}
	defer db.Close()
	waitCtx, waitCancel := context.WithTimeout(ctx, 2*time.Minute)
	defer waitCancel()
	if e = database.Wait(waitCtx, db); e != nil {
		return fmt.Errorf("mysql unavailable: %w", e)
	}
	if cfg.AutoMigrate {
		if e = database.Migrate(ctx, db); e != nil {
			return e
		}
	}
	st, e := store.New(db, cfg.RedisURL)
	if e != nil {
		return e
	}
	defer st.Close()
	if e = st.SeedAdmin(ctx, cfg.InitialAdminEmail, cfg.InitialAdminPassword); e != nil {
		return e
	}
	vault := security.NewVault(cfg.EncryptionKey)
	awsFactory := providers.AWSFactory{DB: db, Vault: vault}
	cf := providers.CloudflareFactory{DB: db, Vault: vault}
	runner := &probes.Runner{DB: db, AllowPrivate: cfg.AllowPrivateProbes, ICMPEnabled: cfg.ICMPEnabled}
	notifier := &notifications.Service{DB: db, Vault: vault, PublicURL: cfg.PublicURL}
	engine := &recovery.Engine{Store: st, AWS: awsFactory, Cloudflare: cf, Probes: runner, Log: log, Notifier: notifier}
	services := &jobs.Services{Store: st, Probes: runner, Recovery: engine, Log: log, Concurrency: cfg.WorkerConcurrency, Tick: cfg.SchedulerInterval}
	server := &api.Server{Config: cfg, Store: st, Vault: vault, AWS: awsFactory, Cloudflare: cf, Probes: runner, Log: log}
	cmd := "server"
	args := os.Args[1:]
	if len(args) > 0 {
		cmd = args[0]
		args = args[1:]
	}
	switch cmd {
	case "server":
		return runAll(ctx, cfg, server, services)
	case "api":
		return runAPI(ctx, cfg, server)
	case "scheduler":
		return services.Scheduler(ctx)
	case "worker":
		return services.Worker(ctx)
	case "migrate":
		return migrateCommand(ctx, db, args)
	case "doctor":
		return doctor(ctx, st, cfg)
	case "status":
		return doctor(ctx, st, cfg)
	case "version":
		fmt.Printf("awsair %s commit=%s build_time=%s\n", cfg.Version, cfg.Commit, cfg.BuildTime)
		return nil
	case "instance":
		return instanceCLI(ctx, st, args)
	case "check", "recover":
		return operationCLI(ctx, st, cmd, args)
	case "start", "stop", "sync-dns":
		return providerCLI(ctx, st, awsFactory, cf, cmd, args)
	case "recovery":
		return recoveryCLI(ctx, st, args)
	case "user":
		return userCLI(ctx, st, args)
	default:
		return fmt.Errorf("unknown command %q", cmd)
	}
}
func runAll(ctx context.Context, c config.Config, s *api.Server, j *jobs.Services) error {
	errs := make(chan error, 3)
	go func() { errs <- runAPI(ctx, c, s) }()
	go func() { errs <- j.Scheduler(ctx) }()
	go func() { errs <- j.Worker(ctx) }()
	select {
	case <-ctx.Done():
		return nil
	case e := <-errs:
		return e
	}
}
func runAPI(ctx context.Context, c config.Config, s *api.Server) error {
	srv := &http.Server{Addr: c.Bind, Handler: s.Handler(), ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 30 * time.Second, WriteTimeout: 90 * time.Second, IdleTimeout: 2 * time.Minute}
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdown)
	}()
	s.Log.Info("API listening", "bind", c.Bind)
	e := srv.ListenAndServe()
	if errors.Is(e, http.ErrServerClosed) {
		return nil
	}
	return e
}
func migrateCommand(ctx context.Context, db *sql.DB, args []string) error {
	if len(args) == 0 || args[0] == "up" {
		return database.Migrate(ctx, db)
	}
	if args[0] == "status" {
		v, e := database.Status(ctx, db)
		if e == nil {
			fmt.Printf("applied migrations: %v\n", v)
		}
		return e
	}
	return errors.New("usage: awsair migrate [up|status]")
}
func doctor(ctx context.Context, s *store.Store, c config.Config) error {
	if e := s.Ready(ctx); e != nil {
		return e
	}
	fmt.Printf("status: ready\nversion: %s\nmysql: ok\nredis: ok\n", c.Version)
	return nil
}
func instanceCLI(ctx context.Context, s *store.Store, args []string) error {
	if len(args) == 0 || args[0] == "list" {
		v, e := s.Instances(ctx)
		if e != nil {
			return e
		}
		return json.NewEncoder(os.Stdout).Encode(v)
	}
	if args[0] == "show" && len(args) > 1 {
		i, e := findInstance(ctx, s, args[1])
		if e != nil {
			return e
		}
		return json.NewEncoder(os.Stdout).Encode(i)
	}
	return errors.New("usage: awsair instance [list|show ID]")
}
func operationCLI(ctx context.Context, s *store.Store, op string, args []string) error {
	if len(args) < 1 {
		return fmt.Errorf("usage: awsair %s INSTANCE", op)
	}
	i, e := findInstance(ctx, s, args[0])
	if e != nil {
		return e
	}
	if op == "check" {
		return s.Enqueue(ctx, "check", i.ID)
	}
	j, e := s.CreateRecovery(ctx, i.ID, "manual", "manual", "cli:"+time.Now().UTC().Format(time.RFC3339Nano), "")
	if e != nil {
		return e
	}
	return s.Enqueue(ctx, "recovery", j.ID)
}
func recoveryCLI(ctx context.Context, s *store.Store, args []string) error {
	if len(args) > 1 && args[0] == "show" {
		j, e := s.Recovery(ctx, args[1])
		if e != nil {
			return e
		}
		return json.NewEncoder(os.Stdout).Encode(j)
	}
	jobs, e := s.ActiveRecoveries(ctx)
	if e != nil {
		return e
	}
	return json.NewEncoder(os.Stdout).Encode(jobs)
}
func providerCLI(ctx context.Context, s *store.Store, factory providers.AWSFactory, cf providers.CloudflareFactory, op string, args []string) error {
	if len(args) < 1 {
		return fmt.Errorf("usage: awsair %s INSTANCE", op)
	}
	i, e := findInstance(ctx, s, args[0])
	if e != nil {
		return e
	}
	p, e := factory.Provider(ctx, i)
	if e != nil {
		return e
	}
	switch op {
	case "start":
		return p.Start(ctx, i)
	case "stop":
		return p.Stop(ctx, i, false)
	case "sync-dns":
		state, e := p.Describe(ctx, i)
		if e != nil {
			return e
		}
		if state.PublicIPv4 == "" {
			return errors.New("instance has no public IPv4")
		}
		bindings, e := cf.Bindings(ctx, i.ID)
		if e != nil {
			return e
		}
		for _, b := range bindings {
			if _, e = cf.Sync(ctx, "", b, state.PublicIPv4); e != nil && b.Required {
				return e
			}
		}
		return nil
	}
	return nil
}
func userCLI(ctx context.Context, s *store.Store, args []string) error {
	if len(args) != 3 || args[0] != "reset-password" {
		return errors.New("usage: awsair user reset-password EMAIL PASSWORD")
	}
	u, e := s.UserByEmail(ctx, args[1])
	if e != nil {
		return e
	}
	h, e := security.HashPassword(args[2])
	if e != nil {
		return e
	}
	return s.ChangePassword(ctx, u.ID, h)
}
func findInstance(ctx context.Context, s *store.Store, q string) (domain.Instance, error) {
	if i, e := s.Instance(ctx, q); e == nil {
		return i, nil
	}
	items, e := s.Instances(ctx)
	if e != nil {
		return domain.Instance{}, e
	}
	for _, i := range items {
		if strings.EqualFold(i.Name, q) {
			return i, nil
		}
	}
	return domain.Instance{}, errors.New("instance not found")
}
func logLevel() slog.Level {
	switch strings.ToLower(os.Getenv("LOG_LEVEL")) {
	case "debug":
		return slog.LevelDebug
	case "warn":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	default:
		return slog.LevelInfo
	}
}
