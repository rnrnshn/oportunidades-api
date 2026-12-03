package worker

import (
	"context"
	"sync"
	"time"
)

// MemoryStore mirrors the worker_runs lease rules in memory. It backs --dry-run
// (nothing is written to the database) and the scheduler tests.
type MemoryStore struct {
	mu   sync.Mutex
	now  func() time.Time
	runs map[memoryKey]*memoryRun
}

type memoryKey struct {
	step string
	date string
}

type memoryRun struct {
	status     string
	leaseUntil time.Time
	attempts   int32
	err        string
}

func NewMemoryStore(now func() time.Time) *MemoryStore {
	if now == nil {
		now = time.Now
	}
	return &MemoryStore{now: now, runs: map[memoryKey]*memoryRun{}}
}

func (s *MemoryStore) EnsureRun(_ context.Context, step string, runDate time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := memoryKey{step, runDate.Format(time.DateOnly)}
	if _, ok := s.runs[key]; !ok {
		s.runs[key] = &memoryRun{status: StatusRunning, leaseUntil: s.now()}
	}
	return nil
}

func (s *MemoryStore) RunStatus(_ context.Context, step string, runDate time.Time) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if run, ok := s.runs[memoryKey{step, runDate.Format(time.DateOnly)}]; ok {
		return run.status, nil
	}
	return "", nil
}

func (s *MemoryStore) ClaimRun(_ context.Context, step string, runDate time.Time, lease time.Duration, maxAttempts int) (int32, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	run, ok := s.runs[memoryKey{step, runDate.Format(time.DateOnly)}]
	now := s.now()
	if !ok || run.status == StatusDone || run.leaseUntil.After(now) || int(run.attempts) >= maxAttempts {
		return 0, false, nil
	}
	run.status = StatusRunning
	run.leaseUntil = now.Add(lease)
	run.attempts++
	run.err = ""
	return run.attempts, true, nil
}

func (s *MemoryStore) RenewRun(_ context.Context, step string, runDate time.Time, lease time.Duration, token int32) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	run, ok := s.runs[memoryKey{step, runDate.Format(time.DateOnly)}]
	if !ok || run.status != StatusRunning || run.attempts != token {
		return false, nil
	}
	run.leaseUntil = s.now().Add(lease)
	return true, nil
}

func (s *MemoryStore) FinishRun(_ context.Context, step string, runDate time.Time, token int32, status string, errText string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	run, ok := s.runs[memoryKey{step, runDate.Format(time.DateOnly)}]
	if !ok || run.status != StatusRunning || run.attempts != token {
		return false, nil
	}
	run.status = status
	run.leaseUntil = s.now()
	run.err = errText
	return true, nil
}
