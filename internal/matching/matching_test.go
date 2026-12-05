package matching

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/rs/zerolog"

	"github.com/rnrnshn/oportunidades-api/internal/profile"
	"github.com/rnrnshn/oportunidades-api/internal/worker"
	"github.com/rnrnshn/oportunidades-api/pkg/llm"
	"github.com/rnrnshn/oportunidades-api/pkg/llm/llmtest"
)

var now = time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)

func candidate(i int, seen time.Time, deadline *time.Time) Candidate {
	return Candidate{Kind: KindExternal, ID: uuid.New(), Title: fmt.Sprintf("Vaga %d", i), Seen: seen, Deadline: deadline, Hash: "h"}
}

func TestNeedsRanking(t *testing.T) {
	c := Candidate{Hash: "a"}
	if !c.NeedsRanking(1) {
		t.Fatal("new candidate must be ranked")
	}
	c.HasMatch, c.MatchHash, c.MatchProfileVersion = true, "a", 2
	if c.NeedsRanking(2) {
		t.Fatal("unchanged item and profile must not be ranked again")
	}
	if !c.NeedsRanking(3) {
		t.Fatal("newer profile version must be ranked again")
	}
	c.MatchHash = "b"
	if !c.NeedsRanking(2) {
		t.Fatal("changed item must be ranked again")
	}
}

func TestSelectBatchUrgentFirstAndBacklogDrains(t *testing.T) {
	var pending []Candidate
	for i := 0; i < 200; i++ {
		pending = append(pending, candidate(i, now.Add(-time.Duration(i)*time.Hour), nil))
	}
	soon := now.Add(48 * time.Hour)
	sooner := now.Add(24 * time.Hour)
	pending = append(pending, candidate(900, now.Add(-500*time.Hour), &soon), candidate(901, now.Add(-600*time.Hour), &sooner))

	first := SelectBatch(pending, now)
	if len(first) != batchSize || first[0].Title != "Vaga 901" || first[1].Title != "Vaga 900" {
		t.Fatalf("first batch: len %d, head %q %q", len(first), first[0].Title, first[1].Title)
	}
	if first[2].Title != "Vaga 0" || first[3].Title != "Vaga 199" {
		t.Fatalf("after urgent items, newest and oldest alternate: %q %q", first[2].Title, first[3].Title)
	}

	ranked := map[uuid.UUID]bool{}
	batches := 0
	for remaining := pending; len(remaining) > 0; batches++ {
		for _, c := range SelectBatch(remaining, now) {
			ranked[c.ID] = true
		}
		var next []Candidate
		for _, c := range remaining {
			if !ranked[c.ID] {
				next = append(next, c)
			}
		}
		remaining = next
	}
	if batches > 4 || len(ranked) != len(pending) {
		t.Fatalf("backlog of %d drained in %d batches with %d ranked", len(pending), batches, len(ranked))
	}
}

func TestLLMRankerChunksAndValidates(t *testing.T) {
	var cands []Candidate
	for i := 0; i < 35; i++ {
		cands = append(cands, candidate(i, now, nil))
	}
	fake := &llmtest.Fake{Handler: func(_ context.Context, req llm.Request) (json.RawMessage, error) {
		var in struct {
			Vagas []struct{ ID string } `json:"vagas"`
		}
		_ = json.Unmarshal([]byte(req.Input), &in)
		var out []string
		for _, v := range in.Vagas {
			out = append(out, fmt.Sprintf(`{"id":%q,"score":150,"reason":"Bom encaixe."}`, v.ID))
		}
		out = append(out, `{"id":"v999","score":50,"reason":"x"}`, `{"id":"v0","score":10,"reason":"duplicate"}`)
		return json.RawMessage(`{"results":[` + strings.Join(out, ",") + `]}`), nil
	}}
	student := profile.Fields{Course: "Economia", Skills: []string{"Excel"}}

	results, err := NewLLMRanker(fake).Rank(context.Background(), student, cands)
	if err != nil {
		t.Fatal(err)
	}
	if len(fake.Calls()) != 2 || len(results) != 35 {
		t.Fatalf("calls %d results %d, want 2 calls and 35 results", len(fake.Calls()), len(results))
	}
	if results[0].Score != 100 || results[0].Candidate.ID != cands[0].ID {
		t.Fatalf("first result = %+v", results[0])
	}
	if strings.Contains(fake.Calls()[0].System, "Economia") {
		t.Fatal("profile must be sent as input data, not in the system prompt")
	}

	bad := &llmtest.Fake{Responses: []json.RawMessage{json.RawMessage(`{"results":[],"extra":1}`)}}
	if _, err := NewLLMRanker(bad).Rank(context.Background(), student, cands[:1]); !errors.Is(err, ErrInvalidRanking) {
		t.Fatalf("unknown field: %v", err)
	}
}

// fakeStore records what the service asks of the store.
type fakeStore struct {
	claims     []Claim
	candidates []Candidate
	writes     []WriteInput
	fails      []*time.Time
	releases   []bool
}

func (s *fakeStore) Enqueue(context.Context) (int64, error) { return 0, nil }
func (s *fakeStore) Claim(context.Context) (Claim, bool, error) {
	if len(s.claims) == 0 {
		return Claim{}, false, nil
	}
	c := s.claims[0]
	s.claims = s.claims[1:]
	return c, true, nil
}
func (s *fakeStore) ClaimUser(context.Context, uuid.UUID) (Claim, bool, error) {
	return s.Claim(context.Background())
}
func (s *fakeStore) Candidates(context.Context, Claim) ([]Candidate, error) { return s.candidates, nil }
func (s *fakeStore) Write(_ context.Context, in WriteInput) (Outcome, error) {
	s.writes = append(s.writes, in)
	return OutcomeWritten, nil
}
func (s *fakeStore) Fail(_ context.Context, _ Claim, _ string, next *time.Time) error {
	s.fails = append(s.fails, next)
	return nil
}
func (s *fakeStore) Release(_ context.Context, _ Claim, clear bool) error {
	s.releases = append(s.releases, clear)
	return nil
}

type fakeRanker struct{ err error }

func (r fakeRanker) Rank(_ context.Context, _ profile.Fields, cands []Candidate) ([]Result, error) {
	if r.err != nil {
		return nil, r.err
	}
	results := make([]Result, len(cands))
	for i, c := range cands {
		results[i] = Result{Candidate: c, Score: 80, Reason: "ok"}
	}
	return results, nil
}

func newTestService(store Store, ranker Ranker, configured bool) *Service {
	s := NewService(store, ranker, Config{LLMConfigured: configured, MinScore: 60, Location: time.UTC, Log: zerolog.Nop()})
	s.now = func() time.Time { return now }
	return s
}

func pendingCandidates(n int) []Candidate {
	var out []Candidate
	for i := 0; i < n; i++ {
		out = append(out, candidate(i, now, nil))
	}
	return out
}

func TestMatchLoopBacklogAndDailyCap(t *testing.T) {
	today := time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC)
	store := &fakeStore{
		claims:     []Claim{{UserID: uuid.New(), Eligible: true}, {UserID: uuid.New(), Eligible: true, BatchDate: &today, Batches: 2}},
		candidates: pendingCandidates(100),
	}
	if err := newTestService(store, fakeRanker{}, true).MatchLoop(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(store.writes) != 2 || len(store.writes[0].Results) != batchSize {
		t.Fatalf("writes = %d, first results %d", len(store.writes), len(store.writes[0].Results))
	}
	if store.writes[0].NextDue == nil || !store.writes[0].NextDue.Equal(now.Add(time.Hour)) {
		t.Fatalf("backlog left: next due = %v, want now+1h", store.writes[0].NextDue)
	}
	if store.writes[1].NextDue != nil {
		t.Fatal("third batch of the day must not queue another")
	}
}

func TestMatchLoopIneligibleFailuresAndSkips(t *testing.T) {
	store := &fakeStore{claims: []Claim{{UserID: uuid.New(), Eligible: false}}}
	_ = newTestService(store, fakeRanker{}, true).MatchLoop(context.Background())
	if len(store.releases) != 1 || !store.releases[0] || len(store.writes) != 0 {
		t.Fatalf("ineligible: releases %v writes %d", store.releases, len(store.writes))
	}

	failing := &fakeStore{claims: []Claim{{UserID: uuid.New(), Eligible: true}, {UserID: uuid.New(), Eligible: true, Attempts: 3}}, candidates: pendingCandidates(3)}
	_ = newTestService(failing, fakeRanker{err: errors.New("llm down")}, true).MatchLoop(context.Background())
	if len(failing.fails) != 2 || failing.fails[0] == nil || !failing.fails[0].Equal(now.Add(15*time.Minute)) || failing.fails[1] != nil {
		t.Fatalf("failure backoff = %v", failing.fails)
	}

	unconfigured := &fakeStore{claims: []Claim{{UserID: uuid.New(), Eligible: true}}}
	_ = newTestService(unconfigured, fakeRanker{}, false).MatchLoop(context.Background())
	if len(unconfigured.claims) != 1 {
		t.Fatal("students claimed without an LLM provider")
	}

	dry := &fakeStore{claims: []Claim{{UserID: uuid.New(), Eligible: true}}, candidates: pendingCandidates(2)}
	_ = newTestService(dry, fakeRanker{}, true).MatchLoop(worker.WithDryRun(context.Background()))
	if len(dry.writes) != 0 || len(dry.releases) != 1 || dry.releases[0] {
		t.Fatalf("dry run: writes %d releases %v", len(dry.writes), dry.releases)
	}
}

func TestSearchNowRules(t *testing.T) {
	recent := now.Add(-time.Hour)
	old := now.Add(-7 * time.Hour)
	cases := map[string]struct {
		claim      Claim
		configured bool
		want       error
	}{
		"first search":     {Claim{UserID: uuid.New(), Eligible: true}, true, nil},
		"profile changed":  {Claim{UserID: uuid.New(), Eligible: true, LastMatchedAt: &recent, DueAt: &recent}, true, nil},
		"cooldown passed":  {Claim{UserID: uuid.New(), Eligible: true, LastMatchedAt: &old}, true, nil},
		"no consent":       {Claim{UserID: uuid.New(), Eligible: false}, true, ErrNotEligible},
		"provider not set": {Claim{UserID: uuid.New(), Eligible: true}, false, ErrUnavailable},
	}
	for name, tc := range cases {
		store := &fakeStore{claims: []Claim{tc.claim}, candidates: pendingCandidates(150)}
		result, err := newTestService(store, fakeRanker{}, tc.configured).SearchNow(context.Background(), tc.claim.UserID)
		if !errors.Is(err, tc.want) {
			t.Errorf("%s: err = %v, want %v", name, err, tc.want)
			continue
		}
		if tc.want == nil {
			if result.Ranked != 2*batchSize || result.Pending != 150-2*batchSize || len(store.writes) != 1 || store.writes[0].InAppNotify {
				t.Errorf("%s: result %+v writes %d", name, result, len(store.writes))
			}
		}
	}

	store := &fakeStore{claims: []Claim{{UserID: uuid.New(), Eligible: true, LastMatchedAt: &recent}}, candidates: pendingCandidates(3)}
	_, err := newTestService(store, fakeRanker{}, true).SearchNow(context.Background(), uuid.New())
	var tooSoon *TooSoonError
	if !errors.As(err, &tooSoon) || !tooSoon.NextAt.Equal(recent.Add(SearchCooldown)) || len(store.releases) != 1 || store.releases[0] {
		t.Fatalf("cooldown: err %v releases %v", err, store.releases)
	}

	busy := &fakeStore{}
	if _, err := newTestService(busy, fakeRanker{}, true).SearchNow(context.Background(), uuid.New()); !errors.Is(err, ErrSearchRunning) {
		t.Fatalf("no claim: %v", err)
	}
}
