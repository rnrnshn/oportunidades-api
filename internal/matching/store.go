package matching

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

	"github.com/rnrnshn/oportunidades-api/internal/profile"
	"github.com/rnrnshn/oportunidades-api/pkg/db/queries"
	"github.com/rnrnshn/oportunidades-api/pkg/itemhash"
)

// Claim is a leased student and the token the write-time check compares against.
type Claim struct {
	UserID         uuid.UUID
	Profile        profile.Fields
	ConsentVersion string
	Eligible       bool
	ProfileVersion int32
	Seq            int64
	Attempts       int32
	BatchDate      *time.Time
	Batches        int32
	// Set by ClaimUser only: a pending request (profile changed, first run) and the last search time.
	DueAt         *time.Time
	LastMatchedAt *time.Time
}

type Outcome string

const (
	OutcomeWritten    Outcome = "written"
	OutcomeGone       Outcome = "profile_gone"
	OutcomeIneligible Outcome = "ineligible"
	OutcomeStale      Outcome = "stale_profile"
)

type WriteInput struct {
	Claim     Claim
	Results   []Result
	MinScore  int
	BatchDate time.Time // Maputo date, stored as a date
	DayStart  time.Time // start of that date, for the in-app count
	NextDue   *time.Time
	// InAppNotify creates the bell notice for new matches; off for searches the student runs on the page.
	InAppNotify bool
}

type Store interface {
	Enqueue(ctx context.Context) (int64, error)
	Claim(ctx context.Context) (Claim, bool, error)
	// ClaimUser leases one student for an on-site search. False means no profile or a search already running.
	ClaimUser(ctx context.Context, userID uuid.UUID) (Claim, bool, error)
	Candidates(ctx context.Context, claim Claim) ([]Candidate, error)
	// Write runs the write-time check and, only if the claim still holds, stores the results.
	Write(ctx context.Context, input WriteInput) (Outcome, error)
	Fail(ctx context.Context, claim Claim, errText string, nextDue *time.Time) error
	Release(ctx context.Context, claim Claim, clearDue bool) error
	// ReserveSearch takes one of today's searches (day = Africa/Maputo date). False means the quota is used.
	ReserveSearch(ctx context.Context, userID uuid.UUID, day time.Time) (bool, error)
	// RefundSearch gives back a reserved search that failed on our side.
	RefundSearch(ctx context.Context, userID uuid.UUID, day time.Time) error
	// CompanyCandidates lists companies hiring in the student's areas since `since`.
	CompanyCandidates(ctx context.Context, claim Claim, minScore int, since time.Time) ([]CompanyCandidate, error)
	// WriteCompanies stores company rankings if the profile version still matches; it returns how many were stored.
	WriteCompanies(ctx context.Context, claim Claim, results []CompanyResult) (int, error)
}

type PostgresStore struct {
	pool    *pgxpool.Pool
	queries *queries.Queries
}

func NewPostgresStore(pool *pgxpool.Pool) *PostgresStore {
	return &PostgresStore{pool: pool, queries: queries.New(pool)}
}

func (s *PostgresStore) Enqueue(ctx context.Context) (int64, error) {
	return s.queries.EnqueueEligibleStudents(ctx)
}

func (s *PostgresStore) Claim(ctx context.Context) (Claim, bool, error) {
	row, err := s.queries.ClaimDueStudent(ctx)
	if errors.Is(err, pgx.ErrNoRows) {
		return Claim{}, false, nil
	}
	if err != nil {
		return Claim{}, false, err
	}
	claim, err := buildClaim(queries.ClaimStudentRow{
		UserID: row.UserID, Location: row.Location, CountryCode: row.CountryCode, OpenToRemote: row.OpenToRemote,
		DegreeLevel: row.DegreeLevel, Institution: row.Institution, Course: row.Course, GraduationYear: row.GraduationYear,
		Areas: row.Areas, Skills: row.Skills, Languages: row.Languages, Experience: row.Experience, Summary: row.Summary,
		ConsentAt: row.ConsentAt, MatchingEnabled: row.MatchingEnabled, ProfileVersion: row.ProfileVersion,
		MatchRequestSeq: row.MatchRequestSeq, MatchAttempts: row.MatchAttempts, MatchBatchDate: row.MatchBatchDate,
		MatchBatches: row.MatchBatches, DeletedAt: row.DeletedAt, SuspendedAt: row.SuspendedAt,
	})
	return claim, err == nil, err
}

func (s *PostgresStore) ClaimUser(ctx context.Context, userID uuid.UUID) (Claim, bool, error) {
	row, err := s.queries.ClaimStudent(ctx, pgUUID(userID))
	if errors.Is(err, pgx.ErrNoRows) {
		return Claim{}, false, nil
	}
	if err != nil {
		return Claim{}, false, err
	}
	claim, err := buildClaim(row)
	claim.DueAt = timePtr(row.MatchDueAt)
	claim.LastMatchedAt = timePtr(row.LastMatchedAt)
	return claim, err == nil, err
}

func buildClaim(row queries.ClaimStudentRow) (Claim, error) {
	experience := []profile.Experience{}
	if len(row.Experience) > 0 {
		if err := json.Unmarshal(row.Experience, &experience); err != nil {
			return Claim{}, fmt.Errorf("matching: decode experience: %w", err)
		}
	}
	var year *int
	if row.GraduationYear.Valid {
		y := int(row.GraduationYear.Int32)
		year = &y
	}
	claim := Claim{
		UserID: uuid.UUID(row.UserID.Bytes),
		Profile: profile.Fields{
			Location: row.Location.String, CountryCode: row.CountryCode.String, OpenToRemote: row.OpenToRemote,
			DegreeLevel: row.DegreeLevel.String, Institution: row.Institution.String, Course: row.Course.String,
			GraduationYear: year, Areas: row.Areas, Skills: row.Skills, Languages: row.Languages,
			Experience: experience, Summary: row.Summary.String,
		},
		ConsentVersion: row.ConsentVersion.String,
		Eligible:       row.ConsentAt.Valid && row.MatchingEnabled && !row.DeletedAt.Valid && !row.SuspendedAt.Valid,
		ProfileVersion: row.ProfileVersion,
		Seq:            row.MatchRequestSeq,
		Attempts:       row.MatchAttempts,
		Batches:        row.MatchBatches,
	}
	if row.MatchBatchDate.Valid {
		d := row.MatchBatchDate.Time
		claim.BatchDate = &d
	}
	return claim, nil
}

func (s *PostgresStore) Candidates(ctx context.Context, claim Claim) ([]Candidate, error) {
	country := claim.Profile.CountryCode
	if country == "" {
		country = defaultCountry
	}
	user := pgUUID(claim.UserID)
	catalogue, err := s.queries.ListCatalogueCandidates(ctx, queries.ListCatalogueCandidatesParams{UserID: user, CountryCode: country, OpenToRemote: claim.Profile.OpenToRemote})
	if err != nil {
		return nil, err
	}
	external, err := s.queries.ListExternalCandidates(ctx, queries.ListExternalCandidatesParams{UserID: user, CountryCode: country, OpenToRemote: claim.Profile.OpenToRemote})
	if err != nil {
		return nil, err
	}
	candidates := make([]Candidate, 0, len(catalogue)+len(external))
	for _, row := range catalogue {
		c := Candidate{
			Kind: KindOpportunity, ID: uuid.UUID(row.ID.Bytes), Title: row.Title, Organization: row.EntityName,
			Description: row.Description, Requirements: row.Requirements.String, Area: row.Area.String,
			Location: row.Location.String, CountryCode: row.CountryCode.String, Remote: row.IsRemote,
			Deadline: timePtr(row.Deadline), Seen: row.CreatedAt.Time, Partner: row.Partner,
			HasMatch: row.MatchStatus.Valid, MatchHash: row.MatchItemHash.String, MatchProfileVersion: row.MatchProfileVersion.Int32,
		}
		c.Hash = itemhash.Compute(itemhash.Item{
			Title: c.Title, Organization: c.Organization, Description: c.Description, Requirements: c.Requirements,
			Area: c.Area, Location: c.Location, CountryCode: c.CountryCode, Remote: c.Remote, Deadline: c.Deadline,
		})
		candidates = append(candidates, c)
	}
	for _, row := range external {
		candidates = append(candidates, Candidate{
			Kind: KindExternal, ID: uuid.UUID(row.ID.Bytes), Title: row.Title, Organization: row.Company.String,
			Description: row.Description, Area: row.Area.String, Location: row.Location.String,
			CountryCode: row.CountryCode.String, Remote: row.IsRemote, Deadline: timePtr(row.Deadline),
			Seen: row.FirstSeenAt.Time, Hash: row.ContentHash,
			HasMatch: row.MatchStatus.Valid, MatchHash: row.MatchItemHash.String, MatchProfileVersion: row.MatchProfileVersion.Int32,
		})
	}
	return candidates, nil
}

func (s *PostgresStore) Write(ctx context.Context, input WriteInput) (Outcome, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := s.queries.WithTx(tx)
	user := pgUUID(input.Claim.UserID)

	state, err := q.LockStudentForWrite(ctx, user)
	if errors.Is(err, pgx.ErrNoRows) {
		return OutcomeGone, nil
	}
	if err != nil {
		return "", err
	}
	if state.DeletedAt.Valid || state.SuspendedAt.Valid {
		return OutcomeGone, s.release(ctx, q, tx, input.Claim, false)
	}
	if !state.ConsentAt.Valid || !state.MatchingEnabled {
		return OutcomeIneligible, s.release(ctx, q, tx, input.Claim, true)
	}
	if state.ProfileVersion != input.Claim.ProfileVersion {
		// The results used an old profile; the edit already queued a new run.
		return OutcomeStale, s.release(ctx, q, tx, input.Claim, false)
	}

	for _, result := range input.Results {
		reason := result.Reason
		if err := upsert(ctx, q, user, result, reason, input.Claim.ProfileVersion); err != nil {
			return "", err
		}
	}
	var marked int64
	if input.InAppNotify {
		marked, err = q.MarkInAppNotified(ctx, queries.MarkInAppNotifiedParams{UserID: user, MinScore: int32(input.MinScore)})
		if err != nil {
			return "", err
		}
	}
	if marked > 0 {
		today, err := q.CountInAppNotifiedSince(ctx, queries.CountInAppNotifiedSinceParams{UserID: user, InAppNotifiedAt: pgtype.Timestamptz{Time: input.DayStart, Valid: true}})
		if err != nil {
			return "", err
		}
		if err := q.UpsertMatchNotification(ctx, queries.UpsertMatchNotificationParams{
			UserID: user, Title: "Novas vagas para ti", Body: notificationBody(today),
			DedupeKey: "matches:" + input.BatchDate.Format(time.DateOnly),
		}); err != nil {
			return "", err
		}
	}
	if err := q.CompleteStudentMatch(ctx, queries.CompleteStudentMatchParams{
		BatchDate: pgtype.Date{Time: input.BatchDate, Valid: true}, ClaimedSeq: input.Claim.Seq,
		NextDue: pgTime(input.NextDue), UserID: user,
	}); err != nil {
		return "", err
	}
	return OutcomeWritten, tx.Commit(ctx)
}

func (s *PostgresStore) release(ctx context.Context, q *queries.Queries, tx pgx.Tx, claim Claim, clearDue bool) error {
	if err := q.ReleaseStudent(ctx, queries.ReleaseStudentParams{ClearDue: clearDue, ClaimedSeq: claim.Seq, UserID: pgUUID(claim.UserID)}); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *PostgresStore) Fail(ctx context.Context, claim Claim, errText string, nextDue *time.Time) error {
	return s.queries.FailStudentMatch(ctx, queries.FailStudentMatchParams{Error: errText, ClaimedSeq: claim.Seq, NextDue: pgTime(nextDue), UserID: pgUUID(claim.UserID)})
}

func (s *PostgresStore) Release(ctx context.Context, claim Claim, clearDue bool) error {
	return s.queries.ReleaseStudent(ctx, queries.ReleaseStudentParams{ClearDue: clearDue, ClaimedSeq: claim.Seq, UserID: pgUUID(claim.UserID)})
}

func (s *PostgresStore) ReserveSearch(ctx context.Context, userID uuid.UUID, day time.Time) (bool, error) {
	_, err := s.queries.ReserveSearch(ctx, queries.ReserveSearchParams{
		Today: pgtype.Date{Time: day, Valid: true}, UserID: pgUUID(userID), DailyLimit: profile.SearchesPerDay,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("matching: reserve search: %w", err)
	}
	return true, nil
}

func (s *PostgresStore) RefundSearch(ctx context.Context, userID uuid.UUID, day time.Time) error {
	return s.queries.RefundSearch(ctx, queries.RefundSearchParams{UserID: pgUUID(userID), Today: pgtype.Date{Time: day, Valid: true}})
}

func (s *PostgresStore) CompanyCandidates(ctx context.Context, claim Claim, minScore int, since time.Time) ([]CompanyCandidate, error) {
	if len(claim.Profile.Areas) == 0 {
		return nil, nil
	}
	rows, err := s.queries.ListCompanyCandidates(ctx, queries.ListCompanyCandidatesParams{
		UserID: pgUUID(claim.UserID), Since: pgtype.Timestamptz{Time: since, Valid: true}, Areas: claim.Profile.Areas,
		MinScore: int32(minScore), RowLimit: companyCandidateLimit,
	})
	if err != nil {
		return nil, fmt.Errorf("matching: company candidates: %w", err)
	}
	out := make([]CompanyCandidate, len(rows))
	for i, row := range rows {
		ids := make([]uuid.UUID, 0, len(row.OpenVacancyIds))
		for _, id := range row.OpenVacancyIds {
			ids = append(ids, uuid.UUID(id.Bytes))
		}
		out[i] = CompanyCandidate{
			Key: row.CompanyKey, Name: row.DisplayName, VacancyCount: int(row.VacancyCount), LatestSeen: row.LatestSeen.Time,
			Titles: row.Titles, Areas: row.Areas, Locations: row.Locations, OpenVacancyIDs: ids,
			HasMatch: row.HasMatch, MatchProfileVersion: row.MatchProfileVersion, MatchComputedAt: timePtr(row.MatchComputedAt),
		}
	}
	return out, nil
}

func (s *PostgresStore) WriteCompanies(ctx context.Context, claim Claim, results []CompanyResult) (int, error) {
	stored := 0
	for _, result := range results {
		ids := make([]pgtype.UUID, len(result.Candidate.OpenVacancyIDs))
		for i, id := range result.Candidate.OpenVacancyIDs {
			ids[i] = pgUUID(id)
		}
		n, err := s.queries.UpsertCompanyMatch(ctx, queries.UpsertCompanyMatchParams{
			UserID: pgUUID(claim.UserID), CompanyKey: result.Candidate.Key, DisplayName: result.Candidate.Name,
			Score: result.Score, Reason: result.Reason, VacancyIds: ids, ProfileVersion: claim.ProfileVersion,
		})
		if err != nil {
			return stored, fmt.Errorf("matching: write company match: %w", err)
		}
		stored += int(n)
	}
	return stored, nil
}

func upsert(ctx context.Context, q *queries.Queries, user pgtype.UUID, result Result, reason string, version int32) error {
	item := pgUUID(result.Candidate.ID)
	if result.Candidate.Kind == KindExternal {
		return q.UpsertExternalMatch(ctx, queries.UpsertExternalMatchParams{UserID: user, ExternalVacancyID: item, Score: result.Score, Reason: reason, ItemHash: result.Candidate.Hash, ProfileVersion: version})
	}
	return q.UpsertOpportunityMatch(ctx, queries.UpsertOpportunityMatchParams{UserID: user, OpportunityID: item, Score: result.Score, Reason: reason, ItemHash: result.Candidate.Hash, ProfileVersion: version})
}

func notificationBody(count int64) string {
	if count == 1 {
		return "Encontrámos 1 vaga nova que combina com o teu perfil."
	}
	return fmt.Sprintf("Encontrámos %d vagas novas que combinam com o teu perfil.", count)
}

func pgUUID(id uuid.UUID) pgtype.UUID {
	return pgtype.UUID{Bytes: id, Valid: true}
}

func pgTime(t *time.Time) pgtype.Timestamptz {
	if t == nil {
		return pgtype.Timestamptz{}
	}
	return pgtype.Timestamptz{Time: *t, Valid: true}
}

func timePtr(value pgtype.Timestamptz) *time.Time {
	if !value.Valid {
		return nil
	}
	t := value.Time
	return &t
}
