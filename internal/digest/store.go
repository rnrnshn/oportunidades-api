package digest

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/rnrnshn/oportunidades-api/pkg/db/queries"
	"github.com/rnrnshn/oportunidades-api/pkg/email"
)

type Recipient struct {
	UserID uuid.UUID
	Name   string
}

type PlannedDigest struct {
	UserID         uuid.UUID
	Date           time.Time
	MatchIDs       []uuid.UUID
	Message        email.StoredEmail
	IdempotencyKey string
}

// Claimed is a locked digest row with what the send-time check needs.
type Claimed struct {
	UserID         uuid.UUID
	Date           time.Time
	Message        email.StoredEmail
	IdempotencyKey string
	Email          string
	CanSend        bool
}

// Result is what to record for a claimed digest.
type Result struct {
	Status   string // sent | retry | failed | cancelled
	ResendID string
	Error    string
}

type Store interface {
	CountDue(ctx context.Context) (int64, error)
	Recipients(ctx context.Context, date time.Time, minScore int) ([]Recipient, error)
	DigestMatches(ctx context.Context, userID uuid.UUID, minScore int) ([]queries.ListDigestMatchesRow, error)
	// Plan stores the digest and sets digest_date on its matches in one transaction. False means it already existed.
	Plan(ctx context.Context, digest PlannedDigest) (bool, error)
	ExpireStale(ctx context.Context) (int64, error)
	// ProcessNext locks one sendable digest, calls send while holding the lock and records the result.
	ProcessNext(ctx context.Context, send func(Claimed) Result) (bool, error)
	Cleanup(ctx context.Context) error
}

type PostgresStore struct {
	pool    *pgxpool.Pool
	queries *queries.Queries
}

func NewPostgresStore(pool *pgxpool.Pool) *PostgresStore {
	return &PostgresStore{pool: pool, queries: queries.New(pool)}
}

func (s *PostgresStore) CountDue(ctx context.Context) (int64, error) {
	return s.queries.CountDueStudents(ctx)
}

func (s *PostgresStore) Recipients(ctx context.Context, date time.Time, minScore int) ([]Recipient, error) {
	rows, err := s.queries.ListDigestRecipients(ctx, queries.ListDigestRecipientsParams{DigestDate: pgDate(date), MinScore: int32(minScore)})
	if err != nil {
		return nil, err
	}
	out := make([]Recipient, len(rows))
	for i, row := range rows {
		out[i] = Recipient{UserID: uuid.UUID(row.UserID.Bytes), Name: row.Name}
	}
	return out, nil
}

func (s *PostgresStore) DigestMatches(ctx context.Context, userID uuid.UUID, minScore int) ([]queries.ListDigestMatchesRow, error) {
	return s.queries.ListDigestMatches(ctx, queries.ListDigestMatchesParams{UserID: pgUUID(userID), MinScore: int32(minScore)})
}

func (s *PostgresStore) Plan(ctx context.Context, d PlannedDigest) (bool, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := s.queries.WithTx(tx)
	ids := make([]pgtype.UUID, len(d.MatchIDs))
	for i, id := range d.MatchIDs {
		ids[i] = pgUUID(id)
	}
	inserted, err := q.InsertDigestDelivery(ctx, queries.InsertDigestDeliveryParams{
		UserID: pgUUID(d.UserID), DigestDate: pgDate(d.Date), MatchIds: ids,
		Subject: d.Message.Subject, Html: d.Message.HTML, Text: d.Message.Text, IdempotencyKey: d.IdempotencyKey,
	})
	if err != nil || inserted == 0 {
		return false, err
	}
	if err := q.SetMatchesDigestDate(ctx, queries.SetMatchesDigestDateParams{DigestDate: pgDate(d.Date), MatchIds: ids}); err != nil {
		return false, err
	}
	return true, tx.Commit(ctx)
}

func (s *PostgresStore) ExpireStale(ctx context.Context) (int64, error) {
	return s.queries.ExpireStaleDigests(ctx)
}

func (s *PostgresStore) ProcessNext(ctx context.Context, send func(Claimed) Result) (bool, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := s.queries.WithTx(tx)
	row, err := q.ClaimSendableDigest(ctx)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	result := send(Claimed{
		UserID: uuid.UUID(row.UserID.Bytes), Date: row.DigestDate.Time,
		Message:        email.StoredEmail{Subject: row.Subject, HTML: row.Html, Text: row.Text},
		IdempotencyKey: row.IdempotencyKey, Email: row.Email,
		CanSend: row.NotifyEmail && row.HasConsent && !row.DeletedAt.Valid && !row.SuspendedAt.Valid,
	})
	errText := pgtype.Text{String: result.Error, Valid: result.Error != ""}
	switch result.Status {
	case "sent":
		err = q.MarkDigestSent(ctx, queries.MarkDigestSentParams{UserID: row.UserID, DigestDate: row.DigestDate, ResendID: pgtype.Text{String: result.ResendID, Valid: result.ResendID != ""}})
	case "retry":
		err = q.MarkDigestRetry(ctx, queries.MarkDigestRetryParams{UserID: row.UserID, DigestDate: row.DigestDate, LastError: errText})
	default:
		err = q.MarkDigestFinal(ctx, queries.MarkDigestFinalParams{Status: result.Status, Error: errText, UserID: row.UserID, DigestDate: row.DigestDate})
	}
	if err != nil {
		return true, err
	}
	return true, tx.Commit(ctx)
}

func (s *PostgresStore) Cleanup(ctx context.Context) error {
	if _, err := s.queries.PurgeDeletedUsersMatchingData(ctx); err != nil {
		return err
	}
	if _, err := s.queries.DeleteOldDigestDeliveries(ctx); err != nil {
		return err
	}
	_, err := s.queries.DeleteOldWorkerRuns(ctx)
	return err
}

func pgUUID(id uuid.UUID) pgtype.UUID {
	return pgtype.UUID{Bytes: id, Valid: true}
}

func pgDate(t time.Time) pgtype.Date {
	return pgtype.Date{Time: time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC), Valid: true}
}
