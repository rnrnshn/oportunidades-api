package matching

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/rs/zerolog"

	"github.com/rnrnshn/oportunidades-api/internal/events"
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
	// Search quota per Maputo day, as ReserveSearch/RefundSearch keep it in the database.
	quotaDay  time.Time
	quotaUsed int
	refunds   int
	// Company matches.
	companies      []CompanyCandidate
	companyErr     error
	companyWrites  []CompanyResult
	companiesSince time.Time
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
func (s *fakeStore) ReserveSearch(_ context.Context, _ uuid.UUID, day time.Time) (bool, error) {
	if !s.quotaDay.Equal(day) {
		s.quotaDay, s.quotaUsed = day, 0
	}
	if s.quotaUsed >= profile.SearchesPerDay {
		return false, nil
	}
	s.quotaUsed++
	return true, nil
}
func (s *fakeStore) RefundSearch(_ context.Context, _ uuid.UUID, day time.Time) error {
	if s.quotaDay.Equal(day) && s.quotaUsed > 0 {
		s.quotaUsed--
		s.refunds++
	}
	return nil
}

func (s *fakeStore) CompanyCandidates(_ context.Context, _ Claim, _ int, since time.Time) ([]CompanyCandidate, error) {
	s.companiesSince = since
	return s.companies, s.companyErr
}
func (s *fakeStore) WriteCompanies(_ context.Context, _ Claim, results []CompanyResult) (int, error) {
	s.companyWrites = append(s.companyWrites, results...)
	return len(results), nil
}

// readyClaim is a claim whose profile passes profile.Readiness.
func readyClaim() Claim {
	return Claim{
		UserID: uuid.New(), Eligible: true, ConsentVersion: profile.CurrentConsentVersion,
		Profile: profile.Fields{
			Areas: []string{"Economia, Gestão e Finanças"}, Course: "Economia", Skills: []string{"Excel", "SAP", "Contabilidade"},
			CountryCode: "MZ", Experience: []profile.Experience{{Title: "Estagiário", Organization: "BCI"}},
		},
	}
}

type fakeRanker struct{ err, companyErr error }

func (r fakeRanker) RankCompanies(_ context.Context, _ profile.Fields, companies []CompanyCandidate) ([]CompanyResult, error) {
	if r.companyErr != nil {
		return nil, r.companyErr
	}
	results := make([]CompanyResult, len(companies))
	for i, c := range companies {
		results[i] = CompanyResult{Candidate: c, Score: 70, Reason: "tem publicado vagas na sua área"}
	}
	return results, nil
}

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
	incomplete := readyClaim()
	incomplete.Profile.Skills = []string{"Excel"}
	oldConsent := readyClaim()
	oldConsent.ConsentVersion = "2020-01-01"
	notEligible := readyClaim()
	notEligible.Eligible = false
	cases := map[string]struct {
		claim      Claim
		configured bool
		want       error
		missing    []string
	}{
		"ready":            {readyClaim(), true, nil, nil},
		"no consent":       {notEligible, true, ErrNotEligible, nil},
		"provider not set": {readyClaim(), false, ErrUnavailable, nil},
		"too few skills":   {incomplete, true, nil, []string{profile.MissingSkills}},
		"old consent text": {oldConsent, true, nil, []string{profile.MissingConsent}},
	}
	for name, tc := range cases {
		store := &fakeStore{claims: []Claim{tc.claim}, candidates: pendingCandidates(150)}
		result, err := newTestService(store, fakeRanker{}, tc.configured).SearchNow(context.Background(), tc.claim.UserID)
		if tc.missing != nil {
			var inc *IncompleteError
			if !errors.As(err, &inc) || !slices.Equal(inc.Missing, tc.missing) || store.quotaUsed != 0 {
				t.Errorf("%s: err = %v used = %d, want missing %v and no search used", name, err, store.quotaUsed, tc.missing)
			}
			continue
		}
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

	busy := &fakeStore{}
	if _, err := newTestService(busy, fakeRanker{}, true).SearchNow(context.Background(), uuid.New()); !errors.Is(err, ErrSearchRunning) {
		t.Fatalf("no claim: %v", err)
	}
}

func TestSearchNowQuota(t *testing.T) {
	claims := func(n int, edit func(*Claim)) []Claim {
		out := make([]Claim, n)
		for i := range out {
			out[i] = readyClaim()
			if edit != nil {
				edit(&out[i])
			}
		}
		return out
	}

	t.Run("three per day, then the limit until the next Maputo midnight", func(t *testing.T) {
		store := &fakeStore{claims: claims(4, nil), candidates: pendingCandidates(3)}
		service := newTestService(store, fakeRanker{}, true)
		for i := 0; i < profile.SearchesPerDay; i++ {
			if _, err := service.SearchNow(context.Background(), uuid.New()); err != nil {
				t.Fatalf("search %d: %v", i+1, err)
			}
		}
		_, err := service.SearchNow(context.Background(), uuid.New())
		var limit *LimitError
		// now is 10:00 UTC on 4 Dec = 12:00 in Maputo; the next Maputo midnight is 22:00 UTC.
		if !errors.As(err, &limit) || !limit.NextAt.Equal(time.Date(2026, 12, 4, 22, 0, 0, 0, time.UTC)) {
			t.Fatalf("4th search: err %v", err)
		}
	})

	t.Run("a profile change does not bypass the limit", func(t *testing.T) {
		changed := now.Add(-time.Minute)
		store := &fakeStore{claims: claims(1, func(c *Claim) { c.DueAt = &changed }), quotaDay: profile.SearchDay(now), quotaUsed: profile.SearchesPerDay}
		var limit *LimitError
		if _, err := newTestService(store, fakeRanker{}, true).SearchNow(context.Background(), uuid.New()); !errors.As(err, &limit) {
			t.Fatalf("err %v, want limit", err)
		}
	})

	t.Run("a model failure gives the search back", func(t *testing.T) {
		store := &fakeStore{claims: claims(1, nil), candidates: pendingCandidates(3)}
		if _, err := newTestService(store, fakeRanker{err: errors.New("model down")}, true).SearchNow(context.Background(), uuid.New()); err == nil {
			t.Fatal("want error")
		}
		if store.quotaUsed != 0 || store.refunds != 1 {
			t.Fatalf("used %d refunds %d, want 0 and 1", store.quotaUsed, store.refunds)
		}
	})

	t.Run("a completed search with nothing new still counts", func(t *testing.T) {
		store := &fakeStore{claims: claims(1, nil)}
		result, err := newTestService(store, fakeRanker{}, true).SearchNow(context.Background(), uuid.New())
		if err != nil || result.Ranked != 0 || store.quotaUsed != 1 || store.refunds != 0 {
			t.Fatalf("result %+v err %v used %d refunds %d", result, err, store.quotaUsed, store.refunds)
		}
	})

	t.Run("a new Maputo day resets the count", func(t *testing.T) {
		store := &fakeStore{claims: claims(1, nil), quotaDay: profile.SearchDay(now), quotaUsed: profile.SearchesPerDay}
		service := newTestService(store, fakeRanker{}, true)
		service.now = func() time.Time { return time.Date(2026, 12, 4, 22, 30, 0, 0, time.UTC) } // 00:30 on 5 Dec in Maputo
		if _, err := service.SearchNow(context.Background(), uuid.New()); err != nil || store.quotaUsed != 1 {
			t.Fatalf("err %v used %d", err, store.quotaUsed)
		}
	})
}

func TestCompanyNeedsRanking(t *testing.T) {
	ranked := now.Add(-time.Hour)
	cases := map[string]struct {
		c    CompanyCandidate
		want bool
	}{
		"never ranked":                  {CompanyCandidate{LatestSeen: now}, true},
		"ranked, nothing new":           {CompanyCandidate{HasMatch: true, MatchProfileVersion: 2, MatchComputedAt: &ranked, LatestSeen: ranked.Add(-time.Hour)}, false},
		"new vacancy since the ranking": {CompanyCandidate{HasMatch: true, MatchProfileVersion: 2, MatchComputedAt: &ranked, LatestSeen: now}, true},
		"profile changed since ranking": {CompanyCandidate{HasMatch: true, MatchProfileVersion: 1, MatchComputedAt: &ranked, LatestSeen: ranked.Add(-time.Hour)}, true},
	}
	for name, tc := range cases {
		if got := tc.c.NeedsRanking(2); got != tc.want {
			t.Errorf("%s: NeedsRanking = %v, want %v", name, got, tc.want)
		}
	}
}

func TestSearchNowCompanies(t *testing.T) {
	ranked := now.Add(-time.Hour)
	companies := []CompanyCandidate{
		{Key: "bci", Name: "BCI", LatestSeen: now},
		{Key: "cmc", Name: "CMC", HasMatch: true, MatchProfileVersion: 0, MatchComputedAt: &ranked, LatestSeen: ranked.Add(-time.Hour)},
	}
	store := &fakeStore{claims: []Claim{readyClaim()}, candidates: pendingCandidates(3), companies: companies}
	result, err := newTestService(store, fakeRanker{}, true).SearchNow(context.Background(), uuid.New())
	if err != nil || result.Companies != 1 || len(store.companyWrites) != 1 || store.companyWrites[0].Candidate.Key != "bci" {
		t.Fatalf("result %+v err %v writes %+v, want only the unranked company", result, err, store.companyWrites)
	}
	if !store.companiesSince.Equal(now.Add(-companyWindow)) {
		t.Fatalf("since = %v, want 90 days ago", store.companiesSince)
	}

	failing := &fakeStore{claims: []Claim{readyClaim()}, candidates: pendingCandidates(3), companies: companies[:1]}
	result, err = newTestService(failing, fakeRanker{companyErr: errors.New("model down")}, true).SearchNow(context.Background(), uuid.New())
	if err != nil || result.Ranked != 3 || result.Companies != 0 || failing.refunds != 0 {
		t.Fatalf("company failure must not fail the search: result %+v err %v refunds %d", result, err, failing.refunds)
	}
}

func TestLLMRankerCompanies(t *testing.T) {
	fake := &llmtest.Fake{Handler: func(_ context.Context, req llm.Request) (json.RawMessage, error) {
		if !strings.Contains(req.System, "Nunca prometas contratação") {
			t.Error("company prompt must forbid hiring promises")
		}
		return json.RawMessage(`{"results":[{"id":"c1","score":88,"reason":"Tem publicado vagas de contabilidade."},{"id":"c9","score":50,"reason":"x"},{"id":"c1","score":1,"reason":"duplicate"}]}`), nil
	}}
	companies := []CompanyCandidate{{Key: "contact", Name: "CONTACT"}, {Key: "b", Name: "B", Titles: []string{"1", "2", "3", "4", "5", "6"}}}
	results, err := NewLLMRanker(fake).RankCompanies(context.Background(), profile.Fields{Course: "Economia"}, companies)
	if err != nil || len(results) != 1 || results[0].Candidate.Key != "b" || results[0].Score != 88 {
		t.Fatalf("results %+v err %v", results, err)
	}
	var in struct {
		Empresas []struct {
			Titles []string `json:"titulos_recentes"`
			Agency bool     `json:"agencia_recrutamento"`
		} `json:"empresas"`
	}
	_ = json.Unmarshal([]byte(fake.Calls()[0].Input), &in)
	if len(in.Empresas) != 2 || len(in.Empresas[1].Titles) != companyTitles || !in.Empresas[0].Agency || in.Empresas[1].Agency {
		t.Fatalf("input %+v, want 2 companies with at most %d titles", in, companyTitles)
	}
	if results, err := NewLLMRanker(fake).RankCompanies(context.Background(), profile.Fields{}, nil); err != nil || results != nil || len(fake.Calls()) != 1 {
		t.Fatal("no companies must mean no model call")
	}
}

func TestBoostPartners(t *testing.T) {
	results := []Result{
		{Candidate: Candidate{Partner: true}, Score: 57},
		{Candidate: Candidate{Partner: true}, Score: 98},
		{Candidate: Candidate{Kind: KindExternal}, Score: 57},
	}
	BoostPartners(results)
	if results[0].Score != 62 || results[1].Score != 100 || results[2].Score != 57 {
		t.Fatalf("scores = %d %d %d, want 62 100 57", results[0].Score, results[1].Score, results[2].Score)
	}
}

type searchEvents struct{ names []string }

func (l *searchEvents) Record(_ context.Context, _ uuid.UUID, name string, _ *events.Subject) {
	l.names = append(l.names, name)
}

func TestSearchNowEvents(t *testing.T) {
	log := &searchEvents{}
	store := &fakeStore{claims: []Claim{readyClaim(), readyClaim()}, candidates: pendingCandidates(3)}
	service := newTestService(store, fakeRanker{}, true)
	service.cfg.Events = log
	if _, err := service.SearchNow(context.Background(), uuid.New()); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(log.names, []string{events.SearchStarted, events.SearchCompleted}) {
		t.Fatalf("events = %v", log.names)
	}
	failing := newTestService(&fakeStore{claims: []Claim{readyClaim()}, candidates: pendingCandidates(3)}, fakeRanker{err: errors.New("down")}, true)
	log.names = nil
	failing.cfg.Events = log
	_, _ = failing.SearchNow(context.Background(), uuid.New())
	if !slices.Equal(log.names, []string{events.SearchStarted}) {
		t.Fatalf("failed search events = %v, want only search_started", log.names)
	}
}

func TestLLMRankerRunsChunksInParallel(t *testing.T) {
	var cands []Candidate
	for i := 0; i < 4*chunkSize; i++ {
		cands = append(cands, candidate(i, now, nil))
	}
	fake := &llmtest.Fake{Handler: func(_ context.Context, req llm.Request) (json.RawMessage, error) {
		time.Sleep(200 * time.Millisecond)
		return json.RawMessage(`{"results":[{"id":"v0","score":70,"reason":"ok"}]}`), nil
	}}
	start := time.Now()
	results, err := NewLLMRanker(fake).Rank(context.Background(), profile.Fields{}, cands)
	if err != nil || len(results) != 4 {
		t.Fatalf("results %d err %v", len(results), err)
	}
	if elapsed := time.Since(start); elapsed > 600*time.Millisecond {
		t.Fatalf("4 chunks took %v; they must run in parallel", elapsed)
	}
	for i, r := range results {
		if r.Candidate.ID != cands[i*chunkSize].ID {
			t.Fatalf("result %d is not from chunk %d: order must follow the chunks", i, i)
		}
	}
}
