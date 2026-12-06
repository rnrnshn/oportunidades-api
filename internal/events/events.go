// Package events records first-party product events tied to the account (docs/plans/cv-job-search.md, R9).
// There is no third-party analytics. Recording is best effort: a failure is logged and never fails the request.
package events

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/rs/zerolog"

	"github.com/rnrnshn/oportunidades-api/pkg/db/queries"
)

// Event names. Keep in sync with the events.name CHECK constraint.
const (
	SignedUp        = "signed_up"
	ProfileReady    = "profile_ready"
	SearchStarted   = "search_started"
	SearchCompleted = "search_completed"
	ResultOpened    = "result_opened"
	ResultSaved     = "result_saved"
	ApplyClicked    = "apply_clicked"
)

// Subject types: what an event is about.
const (
	SubjectOpportunity = "opportunity"
	SubjectExternal    = "external"
	SubjectCompany     = "company"
)

// Subject names the vacancy or company an event is about.
type Subject struct {
	Type string
	ID   uuid.UUID
}

// Recorder writes an event. A nil Recorder is valid and records nothing.
type Recorder interface {
	Record(ctx context.Context, userID uuid.UUID, name string, subject *Subject)
}

type inserter interface {
	InsertEvent(ctx context.Context, arg queries.InsertEventParams) error
}

// PostgresRecorder stores events in the events table.
type PostgresRecorder struct {
	queries inserter
	log     zerolog.Logger
}

func NewPostgresRecorder(q inserter, log zerolog.Logger) *PostgresRecorder {
	return &PostgresRecorder{queries: q, log: log}
}

func (r *PostgresRecorder) Record(ctx context.Context, userID uuid.UUID, name string, subject *Subject) {
	params := queries.InsertEventParams{UserID: pgtype.UUID{Bytes: userID, Valid: true}, Name: name}
	if subject != nil {
		params.SubjectType = pgtype.Text{String: subject.Type, Valid: true}
		params.SubjectID = pgtype.UUID{Bytes: subject.ID, Valid: true}
	}
	// The request may already be finishing; the event should still be written.
	if err := r.queries.InsertEvent(context.WithoutCancel(ctx), params); err != nil {
		r.log.Warn().Err(err).Str("event", name).Msg("event not recorded")
	}
}

// Record calls r.Record when r is set, so callers need no nil checks.
func Record(r Recorder, ctx context.Context, userID uuid.UUID, name string, subject *Subject) {
	if r != nil {
		r.Record(ctx, userID, name, subject)
	}
}
