package matching

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"

	"github.com/rnrnshn/oportunidades-api/internal/events"
	"github.com/rnrnshn/oportunidades-api/internal/profile"
)

// searchBatches caps one on-site search at two batches (up to 120 jobs, four model calls).
const searchBatches = 2

var (
	ErrUnavailable    = errors.New("matching: model provider not configured")
	ErrNotEligible    = errors.New("matching: consent or matching setting missing")
	ErrSearchRunning  = errors.New("matching: a search is already running or there is no profile")
	ErrProfileChanged = errors.New("matching: profile changed during the search")
)

// LimitError means today's searches are used (profile.SearchesPerDay); NextAt is the next Maputo midnight.
type LimitError struct{ NextAt time.Time }

func (e *LimitError) Error() string {
	return "matching: search limit reached until " + e.NextAt.Format(time.RFC3339)
}

// IncompleteError means the profile is not ready to search; Missing names what blocks it.
type IncompleteError struct{ Missing []string }

func (e *IncompleteError) Error() string { return "matching: profile not ready to search" }

type SearchResult struct {
	Ranked  int `json:"ranked"`
	Pending int `json:"pending"`
	// Companies is how many company matches this search stored or refreshed.
	Companies int `json:"companies"`
}

// SearchNow runs a search for one student while they wait on the site. The profile must be
// ready (profile.Readiness), and each search takes one of the day's profile.SearchesPerDay
// before any model call. A search that fails on our side is given back; a completed search
// counts even when it finds nothing new.
func (s *Service) SearchNow(ctx context.Context, userID uuid.UUID) (SearchResult, error) {
	if !s.cfg.LLMConfigured {
		return SearchResult{}, ErrUnavailable
	}
	claim, ok, err := s.store.ClaimUser(ctx, userID)
	if err != nil {
		return SearchResult{}, err
	}
	if !ok {
		return SearchResult{}, ErrSearchRunning
	}
	release := func(clearDue bool) { _ = s.store.Release(context.WithoutCancel(ctx), claim, clearDue) }
	if !claim.Eligible {
		release(true)
		return SearchResult{}, ErrNotEligible
	}
	if ready, missing := profile.Readiness(claim.ConsentVersion, true, true, claim.Profile); !ready {
		release(false)
		return SearchResult{}, &IncompleteError{Missing: missing}
	}
	now := s.now()
	day := profile.SearchDay(now)
	reserved, err := s.store.ReserveSearch(ctx, userID, day)
	if err != nil {
		release(false)
		return SearchResult{}, err
	}
	if !reserved {
		release(false)
		return SearchResult{}, &LimitError{NextAt: profile.NextSearchDay(now)}
	}
	events.Record(s.cfg.Events, ctx, userID, events.SearchStarted, nil)
	// fail gives the search back: the student got no answer through no fault of theirs.
	fail := func(err error) (SearchResult, error) {
		release(false)
		if refundErr := s.store.RefundSearch(context.WithoutCancel(ctx), userID, day); refundErr != nil {
			s.cfg.Log.Error().Err(refundErr).Str("user_id", userID.String()).Msg("search refund failed")
		}
		return SearchResult{}, err
	}

	candidates, err := s.store.Candidates(ctx, claim)
	if err != nil {
		return fail(err)
	}
	var pending []Candidate
	for _, c := range candidates {
		if c.NeedsRanking(claim.ProfileVersion) {
			pending = append(pending, c)
		}
	}
	var selected []Candidate
	remaining := pending
	for i := 0; i < searchBatches && len(remaining) > 0; i++ {
		batch := SelectBatch(remaining, now)
		selected = append(selected, batch...)
		taken := make(map[uuid.UUID]bool, len(batch))
		for _, c := range batch {
			taken[c.ID] = true
		}
		var rest []Candidate
		for _, c := range remaining {
			if !taken[c.ID] {
				rest = append(rest, c)
			}
		}
		remaining = rest
	}

	var results []Result
	if len(selected) > 0 {
		results, err = s.ranker.Rank(ctx, claim.Profile, selected)
		if err != nil {
			return fail(err)
		}
		BoostPartners(results)
	}

	local := now.In(s.cfg.Location)
	outcome, err := s.store.Write(ctx, WriteInput{
		Claim: claim, Results: results, MinScore: s.cfg.MinScore,
		BatchDate:   time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, time.UTC),
		DayStart:    time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, s.cfg.Location),
		InAppNotify: false,
	})
	if err != nil {
		return fail(err)
	}
	switch outcome {
	case OutcomeWritten:
		events.Record(s.cfg.Events, ctx, userID, events.SearchCompleted, nil)
		companies := s.searchCompanies(ctx, claim, now)
		s.cfg.Log.Info().Str("user_id", userID.String()).Int("ranked", len(results)).Int("left", len(remaining)).Int("companies", companies).Msg("on-site search done")
		return SearchResult{Ranked: len(results), Pending: len(remaining), Companies: companies}, nil
	case OutcomeStale:
		return fail(ErrProfileChanged)
	default:
		return fail(ErrNotEligible)
	}
}

// searchCompanies ranks companies hiring in the student's areas. The vacancy results are already
// stored, so a failure here is logged and the search still counts as done.
func (s *Service) searchCompanies(ctx context.Context, claim Claim, now time.Time) int {
	candidates, err := s.store.CompanyCandidates(ctx, claim, s.cfg.MinScore, now.Add(-companyWindow))
	if err != nil {
		s.cfg.Log.Error().Err(err).Str("user_id", claim.UserID.String()).Msg("company candidates failed")
		return 0
	}
	var pending []CompanyCandidate
	for _, c := range candidates {
		if c.NeedsRanking(claim.ProfileVersion) {
			pending = append(pending, c)
		}
	}
	if len(pending) == 0 {
		return 0
	}
	results, err := s.ranker.RankCompanies(ctx, claim.Profile, pending)
	if err != nil {
		s.cfg.Log.Error().Err(err).Str("user_id", claim.UserID.String()).Msg("company ranking failed")
		return 0
	}
	stored, err := s.store.WriteCompanies(ctx, claim, results)
	if err != nil {
		s.cfg.Log.Error().Err(err).Str("user_id", claim.UserID.String()).Msg("company write failed")
	}
	return stored
}
