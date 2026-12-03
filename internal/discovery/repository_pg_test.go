package discovery

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/rs/zerolog"

	"github.com/rnrnshn/oportunidades-api/pkg/db"
	"github.com/rnrnshn/oportunidades-api/pkg/db/queries"
)

// TestPostgresDiscoveryQueries runs only when TEST_DATABASE_URL points to a migrated, disposable database.
func TestPostgresDiscoveryQueries(t *testing.T) {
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
	service := NewService(q, Config{Log: zerolog.Nop()})

	if err := service.SetActive(ctx, "njobs", true); !errors.Is(err, ErrTermsRequired) {
		t.Fatalf("activate before review: %v", err)
	}
	if err := service.RecordTermsReview(ctx, "njobs", "ok"); err != nil {
		t.Fatal(err)
	}
	if err := service.SetActive(ctx, "njobs", true); err != nil {
		t.Fatalf("activate after review: %v", err)
	}

	upsert := func(u, title string) {
		t.Helper()
		if err := q.UpsertExternalVacancy(ctx, upsertParams("njobs", u, Vacancy{Title: title, Description: "d", CountryCode: "MZ"})); err != nil {
			t.Fatal(err)
		}
	}
	status := func(u string) string {
		var s string
		_ = pool.QueryRow(ctx, `SELECT status FROM external_vacancies WHERE url = $1`, u).Scan(&s)
		return s
	}
	hidden, stale, saved := "https://njobs.co.mz/vaga/h/", "https://njobs.co.mz/vaga/s/", "https://njobs.co.mz/vaga/k/"
	upsert(hidden, "A")
	upsert(stale, "B")
	upsert(saved, "C")

	var hiddenID uuid.UUID
	_ = pool.QueryRow(ctx, `SELECT id FROM external_vacancies WHERE url = $1`, hidden).Scan(&hiddenID)
	if _, err := service.Hide(ctx, hiddenID.String()); err != nil {
		t.Fatal(err)
	}
	upsert(hidden, "A2")
	if status(hidden) != "hidden" {
		t.Fatalf("hidden vacancy became %q after an update", status(hidden))
	}

	// Not seen for 4 days: expire, then reactivate when seen again.
	mustExec(t, pool, `UPDATE external_vacancies SET last_seen_at = NOW() - INTERVAL '4 days' WHERE url IN ($1, $2)`, stale, saved)
	if n, err := q.ExpireExternalVacancies(ctx); err != nil || n != 2 {
		t.Fatalf("expire: %d %v", n, err)
	}
	upsert(stale, "B")
	if status(stale) != "active" {
		t.Fatalf("expired vacancy seen again is %q", status(stale))
	}

	// Purge only expired rows older than 90 days that nobody saved.
	userID := uuid.New()
	mustExec(t, pool, `INSERT INTO users (id, email, password_hash, name) VALUES ($1, $2, 'x', 'T')`, userID, userID.String()+"@t.local")
	mustExec(t, pool, `INSERT INTO saved_external_vacancies (user_id, external_vacancy_id) SELECT $1, id FROM external_vacancies WHERE url = $2`, userID, saved)
	mustExec(t, pool, `UPDATE external_vacancies SET status = 'expired', expires_at = NOW() - INTERVAL '91 days' WHERE url IN ($1, $2)`, stale, saved)
	if n, err := q.PurgeExternalVacancies(ctx); err != nil || n != 1 {
		t.Fatalf("purge: %d %v", n, err)
	}
	if status(saved) != "expired" || status(stale) != "" {
		t.Fatalf("after purge: saved %q stale %q", status(saved), status(stale))
	}

	skippedURL := "https://njobs.co.mz/vaga/artigo/"
	if err := q.RecordSkippedVacancyURL(ctx, queries.RecordSkippedVacancyURLParams{Url: skippedURL, SourceKey: "njobs", Reason: "not_a_job"}); err != nil {
		t.Fatal(err)
	}
	known, err := q.ListKnownVacancyURLs(ctx, []string{hidden, skippedURL, "https://njobs.co.mz/vaga/new/"})
	if err != nil || len(known) != 2 {
		t.Fatalf("known = %+v %v", known, err)
	}
	if known[0].CheckedAt.Time.Before(time.Now().Add(-time.Minute)) {
		t.Fatalf("checked_at = %v", known[0].CheckedAt.Time)
	}
}

func mustExec(t *testing.T, pool *pgxpool.Pool, sql string, args ...any) {
	t.Helper()
	if _, err := pool.Exec(context.Background(), sql, args...); err != nil {
		t.Fatalf("exec %q: %v", sql, err)
	}
}
