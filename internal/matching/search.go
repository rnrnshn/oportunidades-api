package matching

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
)

// SearchCooldown is how long a student waits between searches unless their profile changed.
const SearchCooldown = 6 * time.Hour

// searchBatches caps one on-site search at two batches (up to 120 jobs, four model calls).
const searchBatches = 2

var (
	ErrUnavailable    = errors.New("matching: model provider not configured")
	ErrNotEligible    = errors.New("matching: consent or matching setting missing")
	ErrSearchRunning  = errors.New("matching: a search is already running or there is no profile")
	ErrProfileChanged = errors.New("matching: profile changed during the search")
)

// TooSoonError means the cooldown has not passed; NextAt is when a new search is allowed.
type TooSoonError struct{ NextAt time.Time }

func (e *TooSoonError) Error() string { return "matching: search allowed again at " + e.NextAt.Format(time.RFC3339) }

type SearchResult struct {
	Ranked  int `json:"ranked"`
	Pending int `json:"pending"`
}

// SearchNow runs a search for one student while they wait on the site. It is allowed
// on the first search, after a profile change (match_due_at set by the profile API),
// or once SearchCooldown has passed since the last search.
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
	now := s.now()
	if claim.DueAt == nil && claim.LastMatchedAt != nil {
		if next := claim.LastMatchedAt.Add(SearchCooldown); now.Before(next) {
			release(false)
			return SearchResult{}, &TooSoonError{NextAt: next}
		}
	}

	candidates, err := s.store.Candidates(ctx, claim)
	if err != nil {
		release(false)
		return SearchResult{}, err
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
			release(false)
			return SearchResult{}, err
		}
	}

	local := now.In(s.cfg.Location)
	outcome, err := s.store.Write(ctx, WriteInput{
		Claim: claim, Results: results, MinScore: s.cfg.MinScore,
		BatchDate:   time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, time.UTC),
		DayStart:    time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, s.cfg.Location),
		InAppNotify: false,
	})
	if err != nil {
		release(false)
		return SearchResult{}, err
	}
	switch outcome {
	case OutcomeWritten:
		s.cfg.Log.Info().Str("user_id", userID.String()).Int("ranked", len(results)).Int("left", len(remaining)).Msg("on-site search done")
		return SearchResult{Ranked: len(results), Pending: len(remaining)}, nil
	case OutcomeStale:
		return SearchResult{}, ErrProfileChanged
	default:
		return SearchResult{}, ErrNotEligible
	}
}
