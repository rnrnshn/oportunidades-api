package worker

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/rnrnshn/oportunidades-api/pkg/db/queries"
)

type PostgresStore struct {
	queries *queries.Queries
}

func NewPostgresStore(db queries.DBTX) *PostgresStore {
	return &PostgresStore{queries: queries.New(db)}
}

func (s *PostgresStore) EnsureRun(ctx context.Context, step string, runDate time.Time) error {
	return s.queries.EnsureWorkerRun(ctx, queries.EnsureWorkerRunParams{Step: step, RunDate: pgDate(runDate)})
}

func (s *PostgresStore) RunStatus(ctx context.Context, step string, runDate time.Time) (string, error) {
	status, err := s.queries.GetWorkerRunStatus(ctx, queries.GetWorkerRunStatusParams{Step: step, RunDate: pgDate(runDate)})
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	return status, err
}

func (s *PostgresStore) ClaimRun(ctx context.Context, step string, runDate time.Time, lease time.Duration, maxAttempts int) (int32, bool, error) {
	token, err := s.queries.ClaimWorkerRun(ctx, queries.ClaimWorkerRunParams{
		LeaseSeconds: int32(lease / time.Second),
		Step:         step,
		RunDate:      pgDate(runDate),
		MaxAttempts:  int32(maxAttempts),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	return token, true, nil
}

func (s *PostgresStore) RenewRun(ctx context.Context, step string, runDate time.Time, lease time.Duration, token int32) (bool, error) {
	rows, err := s.queries.RenewWorkerRun(ctx, queries.RenewWorkerRunParams{
		LeaseSeconds: int32(lease / time.Second),
		Step:         step,
		RunDate:      pgDate(runDate),
		Token:        token,
	})
	return rows == 1, err
}

func (s *PostgresStore) FinishRun(ctx context.Context, step string, runDate time.Time, token int32, status string, errText string) (bool, error) {
	rows, err := s.queries.FinishWorkerRun(ctx, queries.FinishWorkerRunParams{
		Status:  status,
		Error:   pgtype.Text{String: errText, Valid: errText != ""},
		Step:    step,
		RunDate: pgDate(runDate),
		Token:   token,
	})
	return rows == 1, err
}

func pgDate(t time.Time) pgtype.Date {
	return pgtype.Date{Time: dateOf(t), Valid: true}
}
