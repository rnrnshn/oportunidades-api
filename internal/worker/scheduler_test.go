package worker

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/rs/zerolog"
)

var maputo = mustLoadLocation("Africa/Maputo")

func mustLoadLocation(name string) *time.Location {
	location, err := time.LoadLocation(name)
	if err != nil {
		panic(err)
	}
	return location
}

type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Set(t time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = t
}

type recorder struct {
	mu    sync.Mutex
	calls []string
}

func (r *recorder) step(name string, err error) func(context.Context, time.Time) error {
	return func(_ context.Context, runDate time.Time) error {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.calls = append(r.calls, name+"@"+runDate.Format(time.DateOnly))
		return err
	}
}

func (r *recorder) count(call string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	total := 0
	for _, c := range r.calls {
		if c == call {
			total++
		}
	}
	return total
}

func at(day, hour, minute int) time.Time {
	return time.Date(2026, time.December, day, hour, minute, 0, 0, maputo)
}

func newTestScheduler(clock *fakeClock, store Store, steps []DailyStep, loops []Loop) *Scheduler {
	return NewScheduler(store, Config{Location: maputo, RunHour: 6, Lease: 30 * time.Minute, MaxAttempts: 3, Now: clock.Now}, steps, loops, zerolog.Nop())
}

func TestTickWaitsForRunHourButAlwaysRunsLoops(t *testing.T) {
	clock := &fakeClock{now: at(4, 5, 59)}
	rec := &recorder{}
	loopRuns := 0
	scheduler := newTestScheduler(clock, NewMemoryStore(clock.Now),
		[]DailyStep{{Name: "discover", Run: rec.step("discover", nil)}},
		[]Loop{{Name: "match", Run: func(context.Context) error { loopRuns++; return nil }}})

	scheduler.Tick(context.Background())

	if got := rec.count("discover@2026-12-04"); got != 0 {
		t.Fatalf("discover ran %d times before the run hour", got)
	}
	if loopRuns != 1 {
		t.Fatalf("loop ran %d times, want 1", loopRuns)
	}
}

func TestDailyStepRunsOncePerDate(t *testing.T) {
	clock := &fakeClock{now: at(4, 6, 0)}
	rec := &recorder{}
	scheduler := newTestScheduler(clock, NewMemoryStore(clock.Now), []DailyStep{{Name: "discover", Run: rec.step("discover", nil)}}, nil)

	scheduler.Tick(context.Background())
	clock.Set(at(4, 6, 15))
	scheduler.Tick(context.Background())

	if got := rec.count("discover@2026-12-04"); got != 1 {
		t.Fatalf("discover ran %d times, want 1", got)
	}
}

func TestStepWaitsForPrerequisiteUntilFallback(t *testing.T) {
	clock := &fakeClock{now: at(4, 6, 0)}
	rec := &recorder{}
	store := NewMemoryStore(clock.Now)
	scheduler := newTestScheduler(clock, store, []DailyStep{
		{Name: "discover", Run: rec.step("discover", errors.New("source down"))},
		{Name: "enqueue", After: "discover", Fallback: 2 * time.Hour, Run: rec.step("enqueue", nil)},
	}, nil)

	scheduler.Tick(context.Background())
	if got := rec.count("enqueue@2026-12-04"); got != 0 {
		t.Fatalf("enqueue ran %d times while discover was not done", got)
	}

	clock.Set(at(4, 8, 0))
	scheduler.Tick(context.Background())
	if got := rec.count("enqueue@2026-12-04"); got != 1 {
		t.Fatalf("enqueue ran %d times at the fallback time, want 1", got)
	}
}

func TestPrerequisiteDoneStartsNextStepInSameTick(t *testing.T) {
	clock := &fakeClock{now: at(4, 6, 0)}
	rec := &recorder{}
	scheduler := newTestScheduler(clock, NewMemoryStore(clock.Now), []DailyStep{
		{Name: "discover", Run: rec.step("discover", nil)},
		{Name: "enqueue", After: "discover", Fallback: 2 * time.Hour, Run: rec.step("enqueue", nil)},
	}, nil)

	scheduler.Tick(context.Background())

	if got := rec.count("enqueue@2026-12-04"); got != 1 {
		t.Fatalf("enqueue ran %d times, want 1", got)
	}
}

func TestFailedStepIsRetriedUntilMaxAttempts(t *testing.T) {
	clock := &fakeClock{now: at(4, 6, 0)}
	rec := &recorder{}
	scheduler := newTestScheduler(clock, NewMemoryStore(clock.Now), []DailyStep{{Name: "discover", Run: rec.step("discover", errors.New("boom"))}}, nil)

	for minute := 0; minute < 5*15; minute += 15 {
		clock.Set(at(4, 6, minute))
		scheduler.Tick(context.Background())
	}

	if got := rec.count("discover@2026-12-04"); got != 3 {
		t.Fatalf("discover ran %d times, want 3 (MaxAttempts)", got)
	}
}

func TestClaimFailsWhileLeaseIsValidAndSucceedsAfterExpiry(t *testing.T) {
	clock := &fakeClock{now: at(4, 6, 0)}
	store := NewMemoryStore(clock.Now)
	ctx := context.Background()
	runDate := dateOf(clock.Now())
	if err := store.EnsureRun(ctx, "discover", runDate); err != nil {
		t.Fatal(err)
	}

	first, ok, _ := store.ClaimRun(ctx, "discover", runDate, 30*time.Minute, 5)
	if !ok {
		t.Fatal("first claim failed")
	}
	if _, ok, _ := store.ClaimRun(ctx, "discover", runDate, 30*time.Minute, 5); ok {
		t.Fatal("second claim succeeded while the lease was valid")
	}

	clock.Set(at(4, 6, 31))
	second, ok, _ := store.ClaimRun(ctx, "discover", runDate, 30*time.Minute, 5)
	if !ok {
		t.Fatal("claim failed after the lease expired")
	}
	if held, _ := store.FinishRun(ctx, "discover", runDate, first, StatusDone, ""); held {
		t.Fatal("the crashed holder finished with a stale token")
	}
	if held, _ := store.FinishRun(ctx, "discover", runDate, second, StatusDone, ""); !held {
		t.Fatal("the current holder could not finish")
	}
}

func TestRestartCatchesUpSameDayAndNeverBackfills(t *testing.T) {
	clock := &fakeClock{now: at(4, 6, 0)}
	rec := &recorder{}
	store := NewMemoryStore(clock.Now)
	steps := []DailyStep{{Name: "discover", Run: rec.step("discover", nil)}}

	// The worker was down all of 3 December and restarts late on 4 December.
	clock.Set(at(4, 22, 40))
	newTestScheduler(clock, store, steps, nil).Tick(context.Background())

	if got := rec.count("discover@2026-12-04"); got != 1 {
		t.Fatalf("same-day catch-up ran %d times, want 1", got)
	}
	if got := rec.count("discover@2026-12-03"); got != 0 {
		t.Fatalf("backfilled the previous day %d times", got)
	}
	if status, _ := store.RunStatus(context.Background(), "discover", dateOf(at(3, 12, 0))); status != "" {
		t.Fatalf("previous day has status %q, want no row", status)
	}
}

func TestRunDateUsesMaputoTime(t *testing.T) {
	// 22:30 UTC on 3 December is 00:30 on 4 December in Maputo (UTC+2).
	clock := &fakeClock{now: time.Date(2026, time.December, 3, 22, 30, 0, 0, time.UTC)}
	rec := &recorder{}
	scheduler := NewScheduler(NewMemoryStore(clock.Now), Config{Location: maputo, RunHour: 0, Now: clock.Now},
		[]DailyStep{{Name: "discover", Run: rec.step("discover", nil)}}, nil, zerolog.Nop())

	scheduler.Tick(context.Background())

	if got := rec.count("discover@2026-12-04"); got != 1 {
		t.Fatalf("calls = %v, want discover@2026-12-04", rec.calls)
	}
}

func TestRunStepIgnoresRunHour(t *testing.T) {
	clock := &fakeClock{now: at(4, 2, 0)}
	rec := &recorder{}
	scheduler := newTestScheduler(clock, NewMemoryStore(clock.Now), []DailyStep{{Name: "discover", Run: rec.step("discover", nil)}}, nil)

	if err := scheduler.RunStep(context.Background(), "discover"); err != nil {
		t.Fatal(err)
	}
	if err := scheduler.RunStep(context.Background(), "unknown"); err == nil {
		t.Fatal("unknown step returned no error")
	}
	if got := rec.count("discover@2026-12-04"); got != 1 {
		t.Fatalf("discover ran %d times, want 1", got)
	}
}

func TestPanicIsRecordedAsFailure(t *testing.T) {
	clock := &fakeClock{now: at(4, 6, 0)}
	store := NewMemoryStore(clock.Now)
	scheduler := newTestScheduler(clock, store, []DailyStep{{Name: "discover", Run: func(context.Context, time.Time) error { panic("bad page") }}}, nil)

	scheduler.Tick(context.Background())

	if status, _ := store.RunStatus(context.Background(), "discover", dateOf(clock.Now())); status != StatusFailed {
		t.Fatalf("status = %q, want %q", status, StatusFailed)
	}
}

func TestDryRunContext(t *testing.T) {
	if IsDryRun(context.Background()) {
		t.Fatal("plain context reports dry run")
	}
	if !IsDryRun(WithDryRun(context.Background())) {
		t.Fatal("dry-run context not detected")
	}
}

func TestReadyConditionWaitsUntilFallback(t *testing.T) {
	clock := &fakeClock{now: at(4, 6, 0)}
	rec := &recorder{}
	ready := false
	scheduler := newTestScheduler(clock, NewMemoryStore(clock.Now), []DailyStep{
		{Name: "plan_digests", Fallback: 4 * time.Hour, Ready: func(context.Context) (bool, error) { return ready, nil }, Run: rec.step("plan_digests", nil)},
	}, nil)

	scheduler.Tick(context.Background())
	if got := rec.count("plan_digests@2026-12-04"); got != 0 {
		t.Fatal("ran while not ready")
	}
	ready = true
	clock.Set(at(4, 6, 15))
	scheduler.Tick(context.Background())
	if got := rec.count("plan_digests@2026-12-04"); got != 1 {
		t.Fatalf("ran %d times once ready, want 1", got)
	}

	other := &recorder{}
	late := newTestScheduler(clock, NewMemoryStore(clock.Now), []DailyStep{
		{Name: "plan_digests", Fallback: 4 * time.Hour, Ready: func(context.Context) (bool, error) { return false, nil }, Run: other.step("plan_digests", nil)},
	}, nil)
	clock.Set(at(4, 10, 0))
	late.Tick(context.Background())
	if got := other.count("plan_digests@2026-12-04"); got != 1 {
		t.Fatalf("fallback did not override readiness: %d", got)
	}
}
