package events

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/rs/zerolog"

	"github.com/rnrnshn/oportunidades-api/pkg/db"
	"github.com/rnrnshn/oportunidades-api/pkg/db/queries"
)

// TestEventsPostgres covers recording, the metrics queries and the deleted-user purge. Needs TEST_DATABASE_URL.
func TestEventsPostgres(t *testing.T) {
	databaseURL := os.Getenv("TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	pool, err := db.Connect(ctx, databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	q := queries.New(pool)
	rec := NewPostgresRecorder(q, zerolog.Nop())

	user, job := uuid.New(), uuid.New()
	if _, err := pool.Exec(ctx, `INSERT INTO users (id, email, password_hash, name) VALUES ($1, $2, 'x', 'E')`, user, user.String()+"@t.local"); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO opportunities (id, slug, title, type, entity_name, description, country) VALUES ($1, $2, 'Analista', 'emprego', 'BCI', 'd', 'Moçambique')`, job, job.String()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM opportunities WHERE id = $1`, job) })

	subject := &Subject{Type: SubjectOpportunity, ID: job}
	rec.Record(ctx, user, SignedUp, nil)
	rec.Record(ctx, user, ResultOpened, subject)
	rec.Record(ctx, user, ResultOpened, subject)
	rec.Record(ctx, user, ApplyClicked, subject)

	since := pgtype.Timestamptz{Time: time.Now().Add(-time.Hour), Valid: true}
	totals, err := q.MetricsTotals(ctx, since)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]int32{}
	for _, row := range totals {
		got[row.Name] = row.Total
	}
	if got[SignedUp] < 1 || got[ResultOpened] < 2 || got[ApplyClicked] < 1 {
		t.Fatalf("totals = %v", got)
	}
	top, err := q.MetricsTopVacancies(ctx, queries.MetricsTopVacanciesParams{Since: since, RowLimit: 10})
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, row := range top {
		if uuid.UUID(row.SubjectID.Bytes) == job {
			found = row.Title == "Analista" && row.Opens == 2 && row.ApplyClicks == 1
		}
	}
	if !found {
		t.Fatalf("top vacancies = %+v, want Analista with 2 opens and 1 apply click", top)
	}
	if perDay, err := q.MetricsPerDay(ctx, since); err != nil || len(perDay) == 0 {
		t.Fatalf("per day = %v (%v)", perDay, err)
	}

	if _, err := pool.Exec(ctx, `UPDATE users SET deleted_at = NOW() WHERE id = $1`, user); err != nil {
		t.Fatal(err)
	}
	if _, err := q.PurgeDeletedUsersMatchingData(ctx); err != nil {
		t.Fatal(err)
	}
	var left int
	_ = pool.QueryRow(ctx, `SELECT COUNT(*) FROM events WHERE user_id = $1`, user).Scan(&left)
	if left != 0 {
		t.Fatalf("events left for a deleted user: %d", left)
	}
}
