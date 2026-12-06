package profile

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/rnrnshn/oportunidades-api/internal/events"
)

var (
	ErrInvalidUser     = errors.New("profile: invalid user id")
	ErrConsentRequired = errors.New("profile: active consent required")
	ErrConsentVersion  = errors.New("profile: consent version is not current")
)

type Settings struct {
	MatchingEnabled bool `json:"matching_enabled"`
	NotifyEmail     bool `json:"notify_email"`
}

type UpdateInput struct {
	Fields
	Settings
}

type Service struct {
	repo   Repository
	parser CVParser
	now    func() time.Time
	events events.Recorder
}

// SetEvents makes the service record profile_ready when a save makes the profile ready to search.
func (s *Service) SetEvents(r events.Recorder) { s.events = r }

func NewService(repo Repository, parser CVParser) *Service {
	return &Service{repo: repo, parser: parser, now: time.Now}
}

func (s *Service) Get(ctx context.Context, userID string) (Profile, bool, error) {
	id, err := parseUser(userID)
	if err != nil {
		return Profile{}, false, err
	}
	return s.repo.Get(ctx, id)
}

// Update replaces the editable fields and settings. It increments profile_version
// when a matching field changes, queues the student for matching (match_due_at,
// match_request_seq) when that matters, and cancels pending digests when matching
// or email is turned off.
func (s *Service) Update(ctx context.Context, userID string, input UpdateInput) (Profile, error) {
	id, err := parseUser(userID)
	if err != nil {
		return Profile{}, err
	}
	fields := input.Fields.Normalize()
	wasReady := false
	saved, err := s.repo.Update(ctx, id, func(current Profile, exists bool) (Profile, bool, error) {
		wasReady, _ = current.Readiness()
		if input.MatchingEnabled && !current.HasConsent() {
			return Profile{}, false, ErrConsentRequired
		}
		now := s.now()
		next := current
		next.Fields = fields
		next.MatchingEnabled = input.MatchingEnabled
		next.NotifyEmail = input.NotifyEmail

		queue, cancelDigests, bumpSeq := false, false, false
		if exists && !current.Fields.Equal(fields) {
			next.ProfileVersion = current.ProfileVersion + 1
			queue = true
		}
		if input.MatchingEnabled && !current.MatchingEnabled {
			queue = true
		}
		if !input.MatchingEnabled {
			queue = false
			if current.MatchingEnabled || current.MatchDueAt != nil {
				next.MatchDueAt = nil
				bumpSeq = true
				cancelDigests = true
			}
		}
		if queue {
			next.MatchDueAt = &now
			bumpSeq = true
		}
		if bumpSeq {
			next.MatchRequestSeq = current.MatchRequestSeq + 1
		}

		if input.NotifyEmail && !current.NotifyEmail {
			next.NotifyEmailEnabledAt = &now
		}
		if !input.NotifyEmail && current.NotifyEmail {
			cancelDigests = true
		}
		return next, cancelDigests, nil
	})
	if err != nil {
		return Profile{}, err
	}
	if ready, _ := saved.Readiness(); ready && !wasReady {
		events.Record(s.events, ctx, id, events.ProfileReady, nil)
	}
	return saved, nil
}

func (s *Service) GiveConsent(ctx context.Context, userID string, version string) (Profile, error) {
	id, err := parseUser(userID)
	if err != nil {
		return Profile{}, err
	}
	if version != CurrentConsentVersion {
		return Profile{}, ErrConsentVersion
	}
	return s.repo.GiveConsent(ctx, id, version)
}

// WithdrawConsent clears active consent, turns matching off, dequeues the student
// and cancels pending digests. Profile fields, matches and saved items stay.
func (s *Service) WithdrawConsent(ctx context.Context, userID string) (Profile, bool, error) {
	id, err := parseUser(userID)
	if err != nil {
		return Profile{}, false, err
	}
	return s.repo.WithdrawConsent(ctx, id)
}

// GivePartnerConsent records the optional partner consent (partners may see, search and contact the profile).
func (s *Service) GivePartnerConsent(ctx context.Context, userID string, version string) (Profile, error) {
	id, err := parseUser(userID)
	if err != nil {
		return Profile{}, err
	}
	if version != CurrentPartnerConsentVersion {
		return Profile{}, ErrConsentVersion
	}
	return s.repo.GivePartnerConsent(ctx, id, version)
}

// WithdrawPartnerConsent clears the partner consent; recommendations are not affected.
func (s *Service) WithdrawPartnerConsent(ctx context.Context, userID string) (Profile, bool, error) {
	id, err := parseUser(userID)
	if err != nil {
		return Profile{}, false, err
	}
	return s.repo.WithdrawPartnerConsent(ctx, id)
}

// Delete removes the profile, matches, match notifications and digest rows.
// Saved items stay because they are the student's own bookmarks.
func (s *Service) Delete(ctx context.Context, userID string) error {
	id, err := parseUser(userID)
	if err != nil {
		return err
	}
	return s.repo.Delete(ctx, id)
}

// ParseCV checks consent and the file, then returns a draft for the student to
// confirm. The PDF bytes are never stored.
func (s *Service) ParseCV(ctx context.Context, userID string, pdf []byte) (Fields, error) {
	profile, _, err := s.Get(ctx, userID)
	if err != nil {
		return Fields{}, err
	}
	if !profile.HasConsent() {
		return Fields{}, ErrConsentRequired
	}
	if err := ValidatePDF(pdf); err != nil {
		return Fields{}, err
	}
	draft, err := s.parser.Parse(ctx, pdf)
	if err != nil {
		return Fields{}, err
	}
	return draft.Normalize(), nil
}

func parseUser(userID string) (uuid.UUID, error) {
	id, err := uuid.Parse(userID)
	if err != nil {
		return uuid.UUID{}, fmt.Errorf("%w: %v", ErrInvalidUser, err)
	}
	return id, nil
}
