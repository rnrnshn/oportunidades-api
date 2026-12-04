package worker

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/rs/zerolog"
)

// Run statuses stored in worker_runs.status.
const (
	StatusRunning = "running"
	StatusDone    = "done"
	StatusFailed  = "failed"
)

// Store keeps the state of the daily global steps. Every claim returns a fencing
// token; renew and finish succeed only for the holder of the current token.
type Store interface {
	EnsureRun(ctx context.Context, step string, runDate time.Time) error
	// RunStatus returns "" when no row exists for the step and date.
	RunStatus(ctx context.Context, step string, runDate time.Time) (string, error)
	ClaimRun(ctx context.Context, step string, runDate time.Time, lease time.Duration, maxAttempts int) (token int32, ok bool, err error)
	RenewRun(ctx context.Context, step string, runDate time.Time, lease time.Duration, token int32) (bool, error)
	FinishRun(ctx context.Context, step string, runDate time.Time, token int32, status string, errText string) (bool, error)
}

// DailyStep runs at most once per Maputo date, after the run hour.
type DailyStep struct {
	Name string
	// After names a step that must be done first for the same date.
	After string
	// Fallback starts the step this long after the run hour even if After is not done. Zero means wait.
	Fallback time.Duration
	// Ready is an extra condition checked before the fallback time, for example "the matching queue is empty".
	Ready func(ctx context.Context) (bool, error)
	Run   func(ctx context.Context, runDate time.Time) error
}

// Loop runs on every tick, independent of the daily steps.
type Loop struct {
	Name string
	Run  func(ctx context.Context) error
}

type Config struct {
	Location    *time.Location
	RunHour     int
	Lease       time.Duration
	MaxAttempts int
	Now         func() time.Time
}

type Scheduler struct {
	store Store
	cfg   Config
	steps []DailyStep
	loops []Loop
	log   zerolog.Logger
}

func NewScheduler(store Store, cfg Config, steps []DailyStep, loops []Loop, log zerolog.Logger) *Scheduler {
	if cfg.Location == nil {
		cfg.Location = time.UTC
	}
	if cfg.Lease <= 0 {
		cfg.Lease = 30 * time.Minute
	}
	if cfg.MaxAttempts <= 0 {
		cfg.MaxAttempts = 5
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &Scheduler{store: store, cfg: cfg, steps: steps, loops: loops, log: log}
}

// Tick runs the daily steps that are due for today's date, then every loop.
// It never runs steps for earlier dates, so a restart catches up the same day only.
func (s *Scheduler) Tick(ctx context.Context) {
	now := s.cfg.Now().In(s.cfg.Location)
	runDate := dateOf(now)
	runStart := time.Date(now.Year(), now.Month(), now.Day(), s.cfg.RunHour, 0, 0, 0, s.cfg.Location)

	if !now.Before(runStart) {
		for _, step := range s.steps {
			if ctx.Err() != nil {
				return
			}
			if err := s.runIfDue(ctx, step, runDate, now, runStart); err != nil {
				s.log.Error().Err(err).Str("step", step.Name).Msg("daily step error")
			}
		}
	}

	for _, loop := range s.loops {
		if ctx.Err() != nil {
			return
		}
		if err := runSafely(ctx, loop.Run); err != nil {
			s.log.Error().Err(err).Str("loop", loop.Name).Msg("loop failed")
		}
	}
}

// RunStep runs one daily step for today's date now, ignoring the run hour and prerequisites.
func (s *Scheduler) RunStep(ctx context.Context, name string) error {
	for _, step := range s.steps {
		if step.Name == name {
			_, err := s.claimAndRun(ctx, step, dateOf(s.cfg.Now().In(s.cfg.Location)))
			return err
		}
	}
	for _, loop := range s.loops {
		if loop.Name == name {
			return runSafely(ctx, loop.Run)
		}
	}
	return fmt.Errorf("worker: unknown step %q", name)
}

func (s *Scheduler) runIfDue(ctx context.Context, step DailyStep, runDate, now, runStart time.Time) error {
	status, err := s.store.RunStatus(ctx, step.Name, runDate)
	if err != nil {
		return err
	}
	if status == StatusDone {
		return nil
	}
	fallbackReached := step.Fallback > 0 && !now.Before(runStart.Add(step.Fallback))
	if step.After != "" {
		afterStatus, err := s.store.RunStatus(ctx, step.After, runDate)
		if err != nil {
			return err
		}
		if afterStatus != StatusDone && !fallbackReached {
			return nil
		}
	}
	if step.Ready != nil && !fallbackReached {
		ready, err := step.Ready(ctx)
		if err != nil || !ready {
			return err
		}
	}
	_, err = s.claimAndRun(ctx, step, runDate)
	return err
}

// claimAndRun returns false without error when another worker holds the lease
// or the step is done or out of attempts.
func (s *Scheduler) claimAndRun(ctx context.Context, step DailyStep, runDate time.Time) (bool, error) {
	if err := s.store.EnsureRun(ctx, step.Name, runDate); err != nil {
		return false, err
	}
	token, ok, err := s.store.ClaimRun(ctx, step.Name, runDate, s.cfg.Lease, s.cfg.MaxAttempts)
	if err != nil || !ok {
		return false, err
	}

	stepCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	renewDone := make(chan struct{})
	go func() {
		defer close(renewDone)
		s.renewLease(stepCtx, cancel, step.Name, runDate, token)
	}()

	log := s.log.With().Str("step", step.Name).Str("run_date", runDate.Format(time.DateOnly)).Int32("attempt", token).Logger()
	log.Info().Msg("step started")
	runErr := runSafely(stepCtx, func(c context.Context) error { return step.Run(c, runDate) })
	cancel()
	<-renewDone

	status, errText := StatusDone, ""
	if runErr != nil {
		status, errText = StatusFailed, runErr.Error()
	}
	// Finish with a fresh context so a shutdown still records the outcome.
	finishCtx, finishCancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer finishCancel()
	held, err := s.store.FinishRun(finishCtx, step.Name, runDate, token, status, errText)
	if err != nil {
		return true, err
	}
	if !held {
		log.Warn().Msg("lease lost before finish; result not recorded")
		return true, nil
	}
	if runErr != nil {
		log.Error().Err(runErr).Msg("step failed")
		return true, nil
	}
	log.Info().Msg("step done")
	return true, nil
}

func (s *Scheduler) renewLease(ctx context.Context, cancel context.CancelFunc, step string, runDate time.Time, token int32) {
	ticker := time.NewTicker(s.cfg.Lease / 3)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			held, err := s.store.RenewRun(ctx, step, runDate, s.cfg.Lease, token)
			if err != nil && !errors.Is(err, context.Canceled) {
				s.log.Error().Err(err).Str("step", step).Msg("lease renewal failed")
				continue
			}
			if err == nil && !held {
				s.log.Warn().Str("step", step).Msg("lease lost; stopping step")
				cancel()
				return
			}
		}
	}
}

func runSafely(ctx context.Context, run func(context.Context) error) (err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			err = fmt.Errorf("worker: panic: %v", recovered)
		}
	}()
	return run(ctx)
}

func dateOf(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
}
