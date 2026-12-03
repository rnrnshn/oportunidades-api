package worker

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/rnrnshn/oportunidades-api/pkg/db"
)

// TestPostgresLease runs only when TEST_DATABASE_URL points to a migrated, disposable database.
func TestPostgresLease(t *testing.T) {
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
	if _, err := pool.Exec(ctx, "DELETE FROM worker_runs WHERE step = 'discover' AND run_date = '2000-01-01'"); err != nil {
		t.Fatal(err)
	}

	store := NewPostgresStore(pool)
	runDate := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
	if err := store.EnsureRun(ctx, "discover", runDate); err != nil {
		t.Fatal(err)
	}

	first, ok, err := store.ClaimRun(ctx, "discover", runDate, time.Hour, 5)
	if err != nil || !ok {
		t.Fatalf("first claim: ok=%v err=%v", ok, err)
	}
	if _, ok, err := store.ClaimRun(ctx, "discover", runDate, time.Hour, 5); err != nil || ok {
		t.Fatalf("second claim while lease valid: ok=%v err=%v", ok, err)
	}
	if held, err := store.RenewRun(ctx, "discover", runDate, time.Hour, first); err != nil || !held {
		t.Fatalf("renew: held=%v err=%v", held, err)
	}

	// Expire the lease as if the holder crashed.
	if _, err := pool.Exec(ctx, "UPDATE worker_runs SET lease_until = NOW() - INTERVAL '1 second' WHERE step = 'discover' AND run_date = '2000-01-01'"); err != nil {
		t.Fatal(err)
	}
	second, ok, err := store.ClaimRun(ctx, "discover", runDate, time.Hour, 5)
	if err != nil || !ok {
		t.Fatalf("claim after expiry: ok=%v err=%v", ok, err)
	}
	if held, _ := store.FinishRun(ctx, "discover", runDate, first, StatusDone, ""); held {
		t.Fatal("stale token finished the run")
	}
	if held, err := store.FinishRun(ctx, "discover", runDate, second, StatusDone, ""); err != nil || !held {
		t.Fatalf("finish: held=%v err=%v", held, err)
	}
	if status, _ := store.RunStatus(ctx, "discover", runDate); status != StatusDone {
		t.Fatalf("status = %q, want done", status)
	}
	if _, ok, _ := store.ClaimRun(ctx, "discover", runDate, time.Hour, 5); ok {
		t.Fatal("claimed a done run")
	}
}
