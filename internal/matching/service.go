package matching

import (
	"context"
	"time"

	"github.com/rs/zerolog"

	"github.com/rnrnshn/oportunidades-api/internal/events"
	"github.com/rnrnshn/oportunidades-api/internal/worker"
)

const (
	defaultCountry    = "MZ"
	maxBatchesPerDay  = 3
	backlogDelay      = time.Hour
	studentsPerTick   = 50
	maxFailedAttempts = 4
)

// Failure backoff for attempts 1–3; after the 4th failure the student waits for the next daily enqueue.
var failureBackoff = []time.Duration{15 * time.Minute, time.Hour, 4 * time.Hour}

type Config struct {
	LLMConfigured bool
	MinScore      int
	Location      *time.Location
	Log           zerolog.Logger
	// Events records search_started and search_completed. Optional.
	Events events.Recorder
}

type Service struct {
	store  Store
	ranker Ranker
	cfg    Config
	now    func() time.Time
}

func NewService(store Store, ranker Ranker, cfg Config) *Service {
	if cfg.Location == nil {
		cfg.Location = time.UTC
	}
	return &Service{store: store, ranker: ranker, cfg: cfg, now: time.Now}
}

// Enqueue is the daily step: queue every eligible student not already queued.
func (s *Service) Enqueue(ctx context.Context, _ time.Time) error {
	if worker.IsDryRun(ctx) {
		return nil
	}
	queued, err := s.store.Enqueue(ctx)
	if err == nil {
		s.cfg.Log.Info().Int64("students", queued).Msg("students queued for matching")
	}
	return err
}

// MatchLoop runs on every tick, independent of the daily steps: it processes due students.
func (s *Service) MatchLoop(ctx context.Context) error {
	if !s.cfg.LLMConfigured {
		return nil
	}
	for i := 0; i < studentsPerTick && ctx.Err() == nil; i++ {
		claim, ok, err := s.store.Claim(ctx)
		if err != nil {
			return err
		}
		if !ok {
			return nil
		}
		if err := s.process(ctx, claim); err != nil {
			s.cfg.Log.Error().Err(err).Str("user_id", claim.UserID.String()).Msg("matching failed")
		}
	}
	return nil
}

func (s *Service) process(ctx context.Context, claim Claim) error {
	log := s.cfg.Log.With().Str("user_id", claim.UserID.String()).Logger()
	if worker.IsDryRun(ctx) {
		defer func() { _ = s.store.Release(context.WithoutCancel(ctx), claim, false) }()
	}
	if !claim.Eligible {
		if worker.IsDryRun(ctx) {
			return nil
		}
		return s.store.Release(ctx, claim, true)
	}

	candidates, err := s.store.Candidates(ctx, claim)
	if err != nil {
		return s.fail(ctx, claim, err)
	}
	var pending []Candidate
	for _, c := range candidates {
		if c.NeedsRanking(claim.ProfileVersion) {
			pending = append(pending, c)
		}
	}
	now := s.now()
	batch := SelectBatch(pending, now)

	var results []Result
	if len(batch) > 0 {
		results, err = s.ranker.Rank(ctx, claim.Profile, batch)
		if err != nil {
			return s.fail(ctx, claim, err)
		}
	}
	if worker.IsDryRun(ctx) {
		log.Info().Int("pending", len(pending)).Int("ranked", len(results)).Msg("dry run: student ranked, nothing written")
		return nil
	}

	local := now.In(s.cfg.Location)
	batchDate := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, time.UTC)
	dayStart := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, s.cfg.Location)
	batchesToday := int32(1)
	if claim.BatchDate != nil && claim.BatchDate.Equal(batchDate) {
		batchesToday = claim.Batches + 1
	}
	var nextDue *time.Time
	if len(pending) > len(batch) && batchesToday < maxBatchesPerDay {
		due := now.Add(backlogDelay)
		nextDue = &due
	}

	outcome, err := s.store.Write(ctx, WriteInput{
		Claim: claim, Results: results, MinScore: s.cfg.MinScore,
		BatchDate: batchDate, DayStart: dayStart, NextDue: nextDue, InAppNotify: true,
	})
	if err != nil {
		return s.fail(ctx, claim, err)
	}
	log.Info().Str("outcome", string(outcome)).Int("pending", len(pending)).Int("ranked", len(results)).Msg("student matched")
	return nil
}

func (s *Service) fail(ctx context.Context, claim Claim, cause error) error {
	if worker.IsDryRun(ctx) {
		return cause
	}
	attempt := int(claim.Attempts) + 1
	var nextDue *time.Time
	if attempt < maxFailedAttempts {
		due := s.now().Add(failureBackoff[attempt-1])
		nextDue = &due
	}
	if err := s.store.Fail(context.WithoutCancel(ctx), claim, truncate(cause.Error(), 500), nextDue); err != nil {
		return err
	}
	return cause
}
