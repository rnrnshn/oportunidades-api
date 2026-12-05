// Command worker runs the student matching background work: once a day it reads the
// active job sites (discover) and cleans up old vacancies and deleted users' data
// (cleanup). Matching itself runs on the site when a student asks for it, and the
// first release sends no email. See docs/plans/student-matching.md.
package main

import (
	"context"
	"flag"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
	_ "time/tzdata" // the distroless image has no zoneinfo; Africa/Maputo must be embedded.

	"github.com/rs/zerolog"

	"github.com/rnrnshn/oportunidades-api/internal/digest"
	"github.com/rnrnshn/oportunidades-api/internal/discovery"
	"github.com/rnrnshn/oportunidades-api/internal/worker"
	"github.com/rnrnshn/oportunidades-api/pkg/db"
	"github.com/rnrnshn/oportunidades-api/pkg/db/queries"
	"github.com/rnrnshn/oportunidades-api/pkg/llm"
)

func main() {
	once := flag.Bool("once", false, "run one tick (or one --step) and exit")
	stepName := flag.String("step", "", "with --once: run only this step or loop, ignoring the run hour")
	dryRun := flag.Bool("dry-run", false, "keep run state in memory and tell steps not to write or send")
	flag.Parse()

	log := newLogger()
	cfg, err := loadConfig(os.Getenv)
	if err != nil {
		log.Fatal().Err(err).Msg("refusing to start")
	}
	if *stepName != "" && !*once {
		log.Fatal().Msg("--step requires --once")
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	if !cfg.Enabled && !*once {
		log.Info().Msg("worker disabled (WORKER_ENABLED=false); idling until stopped")
		<-ctx.Done()
		return
	}

	pool, err := db.Connect(ctx, getEnv("DATABASE_URL", "postgresql://postgres:postgres@localhost:5432/oportunidades?sslmode=disable"))
	if err != nil {
		log.Fatal().Err(err).Msg("failed to connect to database")
	}
	defer pool.Close()

	var store worker.Store = worker.NewPostgresStore(pool)
	if *dryRun {
		store = worker.NewMemoryStore(time.Now)
		ctx = worker.WithDryRun(ctx)
		log.Info().Msg("dry run: run state kept in memory; steps must not write or send")
	}

	// LLM_PROVIDER picks the model provider; without one, discover and match skip and cleanup still runs.
	llmClient, llmConfigured, err := llm.FromEnv(os.Getenv)
	if err != nil {
		log.Fatal().Err(err).Msg("invalid LLM configuration")
	}
	log.Info().Bool("llm_configured", llmConfigured).Str("llm_provider", getEnv("LLM_PROVIDER", "none")).Msg("llm provider")
	discoveryService := discovery.NewService(queries.New(pool), discovery.Config{LLM: llmClient, LLMConfigured: llmConfigured, Log: log})
	// Matching runs on the site when a student asks for it (POST /v1/account/matches/refresh), and the
	// first release sends no email, so the worker only reads job sites and cleans up. Cleanup also
	// removes the matching data of soft-deleted users.
	cleanupStore := digest.NewService(digest.NewPostgresStore(pool), nil, digest.Config{Location: cfg.Location, Log: log})
	steps := []worker.DailyStep{
		{Name: "discover", Run: discoveryService.Discover},
		{Name: "cleanup", Run: func(ctx context.Context, runDate time.Time) error {
			if err := discoveryService.Cleanup(ctx, runDate); err != nil {
				return err
			}
			return cleanupStore.Cleanup(ctx, runDate)
		}},
	}
	var loops []worker.Loop
	scheduler := worker.NewScheduler(store, worker.Config{Location: cfg.Location, RunHour: cfg.RunHour}, steps, loops, log)

	if *once {
		if *stepName != "" {
			if err := scheduler.RunStep(ctx, *stepName); err != nil {
				log.Fatal().Err(err).Msg("step failed")
			}
			return
		}
		scheduler.Tick(ctx)
		return
	}

	log.Info().Int("run_hour", cfg.RunHour).Dur("tick", cfg.Tick).Str("time_zone", cfg.Location.String()).Msg("worker started")
	ticker := time.NewTicker(cfg.Tick)
	defer ticker.Stop()
	for {
		scheduler.Tick(ctx)
		select {
		case <-ctx.Done():
			log.Info().Msg("worker stopped")
			return
		case <-ticker.C:
		}
	}
}

func newLogger() zerolog.Logger {
	logger := zerolog.New(os.Stdout).With().Timestamp().Logger()
	if strings.EqualFold(getEnv("ENV", "development"), "development") {
		logger = logger.Output(zerolog.ConsoleWriter{Out: os.Stdout, TimeFormat: time.RFC3339})
	}
	return logger
}

func getEnv(key string, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(key)); value != "" {
		return value
	}
	return fallback
}
