package digest

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/rnrnshn/oportunidades-api/pkg/db"
)

// TestPostgresDigest runs only when TEST_DATABASE_URL points to a migrated, disposable database.
func TestPostgresDigest(t *testing.T) {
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
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("exec %q: %v", sql, err)
		}
	}
	scalar := func(sql string, args ...any) any {
		t.Helper()
		var v any
		if err := pool.QueryRow(ctx, sql, args...).Scan(&v); err != nil {
			t.Fatalf("query %q: %v", sql, err)
		}
		return v
	}

	userID := uuid.New()
	exec(`INSERT INTO users (id, email, password_hash, name) VALUES ($1, $2, 'x', 'Ana Mucavele')`, userID, userID.String()+"@t.local")
	exec(`INSERT INTO student_profiles (user_id, consent_at, consent_version, matching_enabled, notify_email, notify_email_enabled_at) VALUES ($1, NOW(), 'v', TRUE, TRUE, NOW() - INTERVAL '1 hour')`, userID)
	newOpp := func(slug string) uuid.UUID {
		id := uuid.New()
		exec(`INSERT INTO opportunities (id, slug, title, type, entity_name, description, country, is_active, verified) VALUES ($1, $2, $2, 'emprego', 'BCI', 'd', 'Moçambique', TRUE, TRUE)`, id, slug+"-"+id.String()[:8])
		return id
	}
	addMatch := func(opp uuid.UUID, score int, computedAgo string) {
		exec(`INSERT INTO matches (user_id, opportunity_id, score, reason, item_hash, profile_version, computed_at) VALUES ($1, $2, $3, 'r', 'h', 1, NOW() - $4::interval)`, userID, opp, score, computedAgo)
	}
	fresh, old, low := newOpp("fresh"), newOpp("old"), newOpp("low")
	addMatch(fresh, 80, "5 minutes")
	addMatch(old, 90, "2 hours") // computed before email was turned on: not in the digest
	addMatch(low, 40, "5 minutes")

	store := NewPostgresStore(pool)
	service := NewService(store, nil, testConfig())
	day := time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC)
	if err := service.Plan(ctx, day); err != nil {
		t.Fatal(err)
	}
	if err := service.Plan(ctx, day); err != nil {
		t.Fatal(err)
	}
	if n := scalar(`SELECT COUNT(*) FROM digest_deliveries WHERE user_id = $1`, userID); n.(int64) != 1 {
		t.Fatalf("digest rows = %v, want 1", n)
	}
	if n := scalar(`SELECT cardinality(match_ids) FROM digest_deliveries WHERE user_id = $1`, userID); n.(int32) != 1 {
		t.Fatalf("matches in digest = %v, want only the fresh one", n)
	}
	if v := scalar(`SELECT digest_date IS NOT NULL FROM matches WHERE opportunity_id = $1`, fresh); v != true {
		t.Fatal("digest_date not set on the included match")
	}

	// A retryable failure waits 10 minutes before the row can be claimed again.
	found, err := store.ProcessNext(ctx, func(c Claimed) Result {
		if !c.CanSend || c.IdempotencyKey != "match-digest/"+userID.String()+"/2026-12-04" {
			t.Fatalf("claimed = %+v", c)
		}
		return Result{Status: "retry", Error: "timeout"}
	})
	if err != nil || !found {
		t.Fatalf("first claim: %v %v", found, err)
	}
	if found, _ = store.ProcessNext(ctx, func(Claimed) Result { t.Fatal("reclaimed immediately"); return Result{} }); found {
		t.Fatal("failed row claimed again within 10 minutes")
	}

	// 20 hours after the first attempt the row becomes uncertain and its match is freed.
	exec(`UPDATE digest_deliveries SET first_attempt_at = NOW() - INTERVAL '21 hours' WHERE user_id = $1`, userID)
	if n, err := store.ExpireStale(ctx); err != nil || n != 1 {
		t.Fatalf("expire stale: %d %v", n, err)
	}
	if v := scalar(`SELECT status FROM digest_deliveries WHERE user_id = $1`, userID); v != "uncertain" {
		t.Fatalf("status = %v", v)
	}
	if v := scalar(`SELECT digest_date IS NULL FROM matches WHERE opportunity_id = $1`, fresh); v != true {
		t.Fatal("uncertain digest did not free its match")
	}

	// Next day: unsubscribe cancels the pending digest and frees its match.
	next := day.AddDate(0, 0, 1)
	if err := service.Plan(ctx, next); err != nil {
		t.Fatal(err)
	}
	if err := NewPostgresUnsubscriber(pool).Unsubscribe(ctx, userID); err != nil {
		t.Fatal(err)
	}
	if v := scalar(`SELECT status FROM digest_deliveries WHERE user_id = $1 AND digest_date = $2`, userID, next); v != "cancelled" {
		t.Fatalf("after unsubscribe status = %v", v)
	}
	if v := scalar(`SELECT notify_email FROM student_profiles WHERE user_id = $1`, userID); v != false {
		t.Fatal("notify_email still on")
	}

	// Soft-deleted users lose their matching data in cleanup.
	exec(`UPDATE users SET deleted_at = NOW() WHERE id = $1`, userID)
	exec(`INSERT INTO notifications (user_id, kind, title, body, dedupe_key) VALUES ($1, 'matches', 't', 'b', 'k')`, userID)
	if err := service.Cleanup(ctx, next); err != nil {
		t.Fatal(err)
	}
	left := scalar(`SELECT (SELECT COUNT(*) FROM student_profiles WHERE user_id = $1) + (SELECT COUNT(*) FROM matches WHERE user_id = $1) + (SELECT COUNT(*) FROM notifications WHERE user_id = $1) + (SELECT COUNT(*) FROM digest_deliveries WHERE user_id = $1)`, userID)
	if left.(int64) != 0 {
		t.Fatalf("rows left after cleanup = %v", left)
	}
}
