package profile

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/rnrnshn/oportunidades-api/pkg/db/queries"
)

type PostgresRepository struct {
	pool    *pgxpool.Pool
	queries *queries.Queries
}

func NewPostgresRepository(pool *pgxpool.Pool) *PostgresRepository {
	return &PostgresRepository{pool: pool, queries: queries.New(pool)}
}

func (r *PostgresRepository) Get(ctx context.Context, userID uuid.UUID) (Profile, bool, error) {
	row, err := r.queries.GetStudentProfile(ctx, pgUUID(userID))
	if errors.Is(err, pgx.ErrNoRows) {
		return Profile{ProfileVersion: 1}, false, nil
	}
	if err != nil {
		return Profile{}, false, err
	}
	profile, err := fromRow(row)
	return profile, true, err
}

func (r *PostgresRepository) Update(ctx context.Context, userID uuid.UUID, apply UpdateFunc) (Profile, error) {
	var saved Profile
	err := r.inTx(ctx, func(q *queries.Queries) error {
		current, exists := Profile{ProfileVersion: 1}, true
		row, err := q.GetStudentProfileForUpdate(ctx, pgUUID(userID))
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			exists = false
		case err != nil:
			return err
		default:
			if current, err = fromRow(row); err != nil {
				return err
			}
		}
		next, cancelDigests, err := apply(current, exists)
		if err != nil {
			return err
		}
		params, err := toUpsertParams(userID, next)
		if err != nil {
			return err
		}
		row, err = q.UpsertStudentProfile(ctx, params)
		if err != nil {
			return err
		}
		if cancelDigests {
			if err := q.CancelPendingDigests(ctx, pgUUID(userID)); err != nil {
				return err
			}
		}
		saved, err = fromRow(row)
		return err
	})
	return saved, err
}

func (r *PostgresRepository) GiveConsent(ctx context.Context, userID uuid.UUID, version string) (Profile, error) {
	var saved Profile
	err := r.inTx(ctx, func(q *queries.Queries) error {
		row, err := q.GiveConsent(ctx, queries.GiveConsentParams{UserID: pgUUID(userID), ConsentVersion: pgText(version)})
		if err != nil {
			return err
		}
		if err := q.InsertConsentEvent(ctx, queries.InsertConsentEventParams{UserID: pgUUID(userID), Action: "given", ConsentVersion: pgText(version), Purpose: PurposeRecommendations}); err != nil {
			return err
		}
		saved, err = fromRow(row)
		return err
	})
	return saved, err
}

func (r *PostgresRepository) WithdrawConsent(ctx context.Context, userID uuid.UUID) (Profile, bool, error) {
	var saved Profile
	exists := true
	err := r.inTx(ctx, func(q *queries.Queries) error {
		row, err := q.WithdrawConsent(ctx, pgUUID(userID))
		if errors.Is(err, pgx.ErrNoRows) {
			exists = false
			return nil
		}
		if err != nil {
			return err
		}
		if err := q.CancelPendingDigests(ctx, pgUUID(userID)); err != nil {
			return err
		}
		if err := q.InsertConsentEvent(ctx, queries.InsertConsentEventParams{UserID: pgUUID(userID), Action: "withdrawn", Purpose: PurposeRecommendations}); err != nil {
			return err
		}
		saved, err = fromRow(row)
		return err
	})
	return saved, exists, err
}

func (r *PostgresRepository) Delete(ctx context.Context, userID uuid.UUID) error {
	id := pgUUID(userID)
	return r.inTx(ctx, func(q *queries.Queries) error {
		for _, del := range []func(context.Context, pgtype.UUID) error{
			q.DeleteUserMatches,
			q.DeleteUserCompanyMatches,
			q.DeleteUserMatchNotifications,
			q.DeleteUserDigestDeliveries,
			q.DeleteStudentProfile,
		} {
			if err := del(ctx, id); err != nil {
				return err
			}
		}
		return q.InsertConsentEvent(ctx, queries.InsertConsentEventParams{UserID: id, Action: "deleted", Purpose: PurposeRecommendations})
	})
}

func (r *PostgresRepository) GivePartnerConsent(ctx context.Context, userID uuid.UUID, version string) (Profile, error) {
	var saved Profile
	err := r.inTx(ctx, func(q *queries.Queries) error {
		row, err := q.GivePartnerConsent(ctx, queries.GivePartnerConsentParams{UserID: pgUUID(userID), PartnerConsentVersion: pgText(version)})
		if err != nil {
			return err
		}
		if err := q.InsertConsentEvent(ctx, queries.InsertConsentEventParams{UserID: pgUUID(userID), Action: "given", ConsentVersion: pgText(version), Purpose: PurposePartnerDiscovery}); err != nil {
			return err
		}
		saved, err = fromRow(row)
		return err
	})
	return saved, err
}

func (r *PostgresRepository) WithdrawPartnerConsent(ctx context.Context, userID uuid.UUID) (Profile, bool, error) {
	var saved Profile
	exists := true
	err := r.inTx(ctx, func(q *queries.Queries) error {
		row, err := q.WithdrawPartnerConsent(ctx, pgUUID(userID))
		if errors.Is(err, pgx.ErrNoRows) {
			exists = false
			return nil
		}
		if err != nil {
			return err
		}
		if err := q.InsertConsentEvent(ctx, queries.InsertConsentEventParams{UserID: pgUUID(userID), Action: "withdrawn", Purpose: PurposePartnerDiscovery}); err != nil {
			return err
		}
		saved, err = fromRow(row)
		return err
	})
	return saved, exists, err
}

func (r *PostgresRepository) inTx(ctx context.Context, fn func(q *queries.Queries) error) error {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := fn(r.queries.WithTx(tx)); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func fromRow(row queries.StudentProfile) (Profile, error) {
	experience := []Experience{}
	if len(row.Experience) > 0 {
		if err := json.Unmarshal(row.Experience, &experience); err != nil {
			return Profile{}, fmt.Errorf("profile: decode experience: %w", err)
		}
	}
	var graduationYear *int
	if row.GraduationYear.Valid {
		year := int(row.GraduationYear.Int32)
		graduationYear = &year
	}
	return Profile{
		Fields: Fields{
			Location:       row.Location.String,
			CountryCode:    row.CountryCode.String,
			OpenToRemote:   row.OpenToRemote,
			DegreeLevel:    row.DegreeLevel.String,
			Institution:    row.Institution.String,
			Course:         row.Course.String,
			GraduationYear: graduationYear,
			Areas:          nonNil(row.Areas),
			Skills:         nonNil(row.Skills),
			Languages:      nonNil(row.Languages),
			Experience:     experience,
			Summary:        row.Summary.String,
		},
		ConsentAt:             timePtr(row.ConsentAt),
		ConsentVersion:        row.ConsentVersion.String,
		MatchingEnabled:       row.MatchingEnabled,
		NotifyEmail:           row.NotifyEmail,
		NotifyEmailEnabledAt:  timePtr(row.NotifyEmailEnabledAt),
		ProfileVersion:        row.ProfileVersion,
		MatchDueAt:            timePtr(row.MatchDueAt),
		MatchRequestSeq:       row.MatchRequestSeq,
		LastMatchedAt:         timePtr(row.LastMatchedAt),
		PartnerConsentAt:      timePtr(row.PartnerConsentAt),
		PartnerConsentVersion: row.PartnerConsentVersion.String,
		SearchDate:            datePtr(row.SearchDate),
		SearchesUsed:          int(row.SearchesUsed),
		UpdatedAt:             timePtr(row.UpdatedAt),
	}, nil
}

func datePtr(value pgtype.Date) *time.Time {
	if !value.Valid {
		return nil
	}
	t := value.Time
	return &t
}

func toUpsertParams(userID uuid.UUID, p Profile) (queries.UpsertStudentProfileParams, error) {
	experience, err := json.Marshal(nonNilExperience(p.Experience))
	if err != nil {
		return queries.UpsertStudentProfileParams{}, fmt.Errorf("profile: encode experience: %w", err)
	}
	var graduationYear pgtype.Int4
	if p.GraduationYear != nil {
		graduationYear = pgtype.Int4{Int32: int32(*p.GraduationYear), Valid: true}
	}
	return queries.UpsertStudentProfileParams{
		UserID:               pgUUID(userID),
		Location:             pgText(p.Location),
		CountryCode:          pgText(p.CountryCode),
		OpenToRemote:         p.OpenToRemote,
		DegreeLevel:          pgText(p.DegreeLevel),
		Institution:          pgText(p.Institution),
		Course:               pgText(p.Course),
		GraduationYear:       graduationYear,
		Areas:                nonNil(p.Areas),
		Skills:               nonNil(p.Skills),
		Languages:            nonNil(p.Languages),
		Experience:           experience,
		Summary:              pgText(p.Summary),
		MatchingEnabled:      p.MatchingEnabled,
		NotifyEmail:          p.NotifyEmail,
		NotifyEmailEnabledAt: pgTime(p.NotifyEmailEnabledAt),
		ProfileVersion:       p.ProfileVersion,
		MatchDueAt:           pgTime(p.MatchDueAt),
		MatchRequestSeq:      p.MatchRequestSeq,
		ConsentAt:            pgTime(p.ConsentAt),
		ConsentVersion:       pgText(p.ConsentVersion),
	}, nil
}

func pgUUID(id uuid.UUID) pgtype.UUID {
	return pgtype.UUID{Bytes: id, Valid: true}
}

func pgText(value string) pgtype.Text {
	return pgtype.Text{String: value, Valid: value != ""}
}

func pgTime(value *time.Time) pgtype.Timestamptz {
	if value == nil {
		return pgtype.Timestamptz{}
	}
	return pgtype.Timestamptz{Time: *value, Valid: true}
}

func timePtr(value pgtype.Timestamptz) *time.Time {
	if !value.Valid {
		return nil
	}
	t := value.Time
	return &t
}

func nonNil(values []string) []string {
	if values == nil {
		return []string{}
	}
	return values
}

func nonNilExperience(values []Experience) []Experience {
	if values == nil {
		return []Experience{}
	}
	return values
}
