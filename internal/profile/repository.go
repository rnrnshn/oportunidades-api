package profile

import (
	"context"

	"github.com/google/uuid"
)

// UpdateFunc receives the locked current profile (exists is false for a new one)
// and returns the profile to store and whether pending digests must be cancelled.
type UpdateFunc func(current Profile, exists bool) (next Profile, cancelDigests bool, err error)

// Repository methods that change several tables run in one transaction.
type Repository interface {
	Get(ctx context.Context, userID uuid.UUID) (Profile, bool, error)
	Update(ctx context.Context, userID uuid.UUID, apply UpdateFunc) (Profile, error)
	GiveConsent(ctx context.Context, userID uuid.UUID, version string) (Profile, error)
	// WithdrawConsent returns false when the user has no profile.
	WithdrawConsent(ctx context.Context, userID uuid.UUID) (Profile, bool, error)
	Delete(ctx context.Context, userID uuid.UUID) error
	GivePartnerConsent(ctx context.Context, userID uuid.UUID, version string) (Profile, error)
	// WithdrawPartnerConsent returns false when the user has no profile.
	WithdrawPartnerConsent(ctx context.Context, userID uuid.UUID) (Profile, bool, error)
}
