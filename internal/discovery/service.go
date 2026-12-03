package discovery

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/rs/zerolog"

	"github.com/rnrnshn/oportunidades-api/internal/cms"
	"github.com/rnrnshn/oportunidades-api/internal/worker"
	"github.com/rnrnshn/oportunidades-api/pkg/db/queries"
	"github.com/rnrnshn/oportunidades-api/pkg/itemhash"
	"github.com/rnrnshn/oportunidades-api/pkg/llm"
)

var (
	ErrUnknownSource = errors.New("discovery: unknown source")
	ErrTermsRequired = errors.New("discovery: terms review required before activation")
	ErrNotFound      = errors.New("discovery: vacancy not found")
)

type Repository interface {
	ListJobSources(ctx context.Context) ([]queries.JobSource, error)
	RecordJobSourceTermsReview(ctx context.Context, arg queries.RecordJobSourceTermsReviewParams) (queries.JobSource, error)
	SetJobSourceActive(ctx context.Context, arg queries.SetJobSourceActiveParams) (queries.JobSource, error)
	RecordJobSourceSuccess(ctx context.Context, key string) error
	RecordJobSourceFailure(ctx context.Context, arg queries.RecordJobSourceFailureParams) error
	ListKnownVacancyURLs(ctx context.Context, urls []string) ([]queries.ListKnownVacancyURLsRow, error)
	RecordSkippedVacancyURL(ctx context.Context, arg queries.RecordSkippedVacancyURLParams) error
	PurgeSkippedVacancyURLs(ctx context.Context) (int64, error)
	TouchExternalVacancies(ctx context.Context, arg queries.TouchExternalVacanciesParams) error
	UpsertExternalVacancy(ctx context.Context, arg queries.UpsertExternalVacancyParams) error
	ExpireExternalVacancies(ctx context.Context) (int64, error)
	PurgeExternalVacancies(ctx context.Context) (int64, error)
	ListExternalVacancies(ctx context.Context, arg queries.ListExternalVacanciesParams) ([]queries.ExternalVacancy, error)
	CountExternalVacancies(ctx context.Context, arg queries.CountExternalVacanciesParams) (int64, error)
	GetExternalVacancy(ctx context.Context, id pgtype.UUID) (queries.ExternalVacancy, error)
	HideExternalVacancy(ctx context.Context, id pgtype.UUID) (queries.ExternalVacancy, error)
	MarkExternalVacancyPromoted(ctx context.Context, arg queries.MarkExternalVacancyPromotedParams) (queries.ExternalVacancy, error)
	GetCountryNameByCode(ctx context.Context, code string) (string, error)
}

// DraftCreator is the cms service; promote creates an unverified catalogue draft through it.
type DraftCreator interface {
	CreateOpportunity(ctx context.Context, actor cms.Actor, input cms.CreateOpportunityInput) (*cms.OpportunityResult, error)
}

type Service struct {
	repo          Repository
	llm           llm.Client
	llmConfigured bool
	drafts        DraftCreator
	httpClient    *http.Client
	sources       []Source
	now           func() time.Time
	pace          func(time.Duration)
	log           zerolog.Logger
}

type Config struct {
	LLM           llm.Client
	LLMConfigured bool
	Drafts        DraftCreator
	HTTPClient    *http.Client
	Log           zerolog.Logger
}

func NewService(repo Repository, cfg Config) *Service {
	return &Service{repo: repo, llm: cfg.LLM, llmConfigured: cfg.LLMConfigured, drafts: cfg.Drafts, httpClient: cfg.HTTPClient, sources: Sources, now: time.Now, pace: time.Sleep, log: cfg.Log}
}

// Discover is the daily worker step. A failing source is recorded on the source
// and does not fail the step; the other sources continue.
func (s *Service) Discover(ctx context.Context, _ time.Time) error {
	if !s.llmConfigured {
		s.log.Info().Msg("discover skipped: LLM provider not configured")
		return nil
	}
	rows, err := s.repo.ListJobSources(ctx)
	if err != nil {
		return err
	}
	dryRun := worker.IsDryRun(ctx)
	for _, source := range s.sources {
		if !isActive(rows, source.Key) {
			continue
		}
		stats, err := s.discoverSource(ctx, source, dryRun)
		log := s.log.With().Str("source", source.Key).Int("requests", stats.requests).Int("saved", stats.saved).Int("skipped", stats.skipped).Logger()
		if dryRun {
			log.Info().Err(err).Msg("dry run: source checked")
			continue
		}
		if err != nil {
			log.Warn().Err(err).Msg("source failed")
			if recordErr := s.repo.RecordJobSourceFailure(ctx, queries.RecordJobSourceFailureParams{Key: source.Key, LastError: pgtype.Text{String: clip(err.Error(), 500), Valid: true}}); recordErr != nil {
				return recordErr
			}
			continue
		}
		log.Info().Msg("source done")
		if err := s.repo.RecordJobSourceSuccess(ctx, source.Key); err != nil {
			return err
		}
	}
	return nil
}

type sourceStats struct{ requests, saved, skipped int }

func (s *Service) discoverSource(ctx context.Context, source Source, dryRun bool) (stats sourceStats, err error) {
	fetcher := NewFetcher(s.httpClient, source.AllowedHosts)
	fetcher.sleep = s.pace
	defer func() { stats.requests = fetcher.Requests() }()
	if len(source.Sitemaps) == 0 || source.Vacancy == nil {
		return stats, errors.New("no sitemap rule configured for this source")
	}
	if err := fetcher.LoadRobots(ctx, source.BaseURL); err != nil {
		return stats, fmt.Errorf("robots.txt: %w", err)
	}
	entries, err := s.collectVacancyURLs(ctx, fetcher, source)
	if err != nil {
		return stats, err
	}
	urls := make([]string, len(entries))
	for i, entry := range entries {
		urls[i] = entry.URL
	}
	if !dryRun && len(urls) > 0 {
		if err := s.repo.TouchExternalVacancies(ctx, queries.TouchExternalVacanciesParams{SourceKey: source.Key, Urls: urls}); err != nil {
			return stats, err
		}
	}
	known, err := s.repo.ListKnownVacancyURLs(ctx, urls)
	if err != nil {
		return stats, err
	}
	updated := make(map[string]time.Time, len(known))
	for _, row := range known {
		if row.CheckedAt.Time.After(updated[row.Url]) {
			updated[row.Url] = row.CheckedAt.Time
		}
	}

	pageErrors := 0
	for _, entry := range entries {
		if last, ok := updated[entry.URL]; ok && (entry.LastMod == nil || !entry.LastMod.After(last)) {
			continue
		}
		body, err := fetcher.Get(ctx, entry.URL)
		if errors.Is(err, ErrBudgetExhausted) {
			break
		}
		if err != nil {
			pageErrors++
			continue
		}
		vacancy, err := Extract(ctx, s.llm, PageText(body))
		if errors.Is(err, ErrNotAJob) || errors.Is(err, ErrInvalidVacancy) {
			stats.skipped++
			if !dryRun {
				reason := "not_a_job"
				if errors.Is(err, ErrInvalidVacancy) {
					reason = "invalid"
				}
				if err := s.repo.RecordSkippedVacancyURL(ctx, queries.RecordSkippedVacancyURLParams{Url: entry.URL, SourceKey: source.Key, Reason: reason}); err != nil {
					return stats, err
				}
			}
			continue
		}
		if err != nil {
			return stats, fmt.Errorf("extract %s: %w", entry.URL, err)
		}
		if !dryRun {
			if err := s.repo.UpsertExternalVacancy(ctx, upsertParams(source.Key, entry.URL, vacancy)); err != nil {
				return stats, err
			}
		}
		stats.saved++
	}
	if pageErrors > 0 && stats.saved == 0 && stats.skipped == 0 {
		return stats, fmt.Errorf("all %d page requests failed", pageErrors)
	}
	return stats, nil
}

// collectVacancyURLs reads the source sitemaps (following an index one level) and
// returns recent vacancy URLs on allowed hosts, newest first.
func (s *Service) collectVacancyURLs(ctx context.Context, fetcher *Fetcher, source Source) ([]SitemapEntry, error) {
	cutoff := s.now().Add(-source.MaxAge)
	recent := func(entry SitemapEntry) bool { return entry.LastMod == nil || entry.LastMod.After(cutoff) }
	var pages []SitemapEntry
	for _, sitemapURL := range source.Sitemaps {
		body, err := fetcher.Get(ctx, sitemapURL)
		if err != nil {
			return nil, fmt.Errorf("sitemap %s: %w", sitemapURL, err)
		}
		entries, isIndex, err := ParseSitemap(body)
		if err != nil {
			return nil, fmt.Errorf("sitemap %s: %w", sitemapURL, err)
		}
		if !isIndex {
			pages = append(pages, entries...)
			continue
		}
		for _, child := range entries {
			if source.ChildSitemap == nil || !source.ChildSitemap.MatchString(child.URL) || !recent(child) || !onHosts(child.URL, source.AllowedHosts) {
				continue
			}
			childBody, err := fetcher.Get(ctx, child.URL)
			if err != nil {
				return nil, fmt.Errorf("sitemap %s: %w", child.URL, err)
			}
			childEntries, _, err := ParseSitemap(childBody)
			if err != nil {
				return nil, fmt.Errorf("sitemap %s: %w", child.URL, err)
			}
			pages = append(pages, childEntries...)
		}
	}
	var vacancies []SitemapEntry
	seen := map[string]bool{}
	for _, entry := range pages {
		if seen[entry.URL] || !source.Vacancy.MatchString(entry.URL) || !recent(entry) || !onHosts(entry.URL, source.AllowedHosts) {
			continue
		}
		seen[entry.URL] = true
		vacancies = append(vacancies, entry)
	}
	sort.SliceStable(vacancies, func(i, j int) bool {
		a, b := vacancies[i].LastMod, vacancies[j].LastMod
		return a != nil && (b == nil || a.After(*b))
	})
	return vacancies, nil
}

// Cleanup expires stale vacancies and deletes those expired over 90 days ago that nobody saved.
func (s *Service) Cleanup(ctx context.Context, _ time.Time) error {
	if worker.IsDryRun(ctx) {
		return nil
	}
	expired, err := s.repo.ExpireExternalVacancies(ctx)
	if err != nil {
		return err
	}
	purged, err := s.repo.PurgeExternalVacancies(ctx)
	if err != nil {
		return err
	}
	if _, err := s.repo.PurgeSkippedVacancyURLs(ctx); err != nil {
		return err
	}
	s.log.Info().Int64("expired", expired).Int64("purged", purged).Msg("external vacancies cleaned up")
	return nil
}

func upsertParams(sourceKey, pageURL string, v Vacancy) queries.UpsertExternalVacancyParams {
	var deadline pgtype.Timestamptz
	if v.Deadline != nil {
		deadline = pgtype.Timestamptz{Time: *v.Deadline, Valid: true}
	}
	return queries.UpsertExternalVacancyParams{
		SourceKey:   sourceKey,
		Url:         pageURL,
		Title:       v.Title,
		Company:     text(v.Company),
		Location:    text(v.Location),
		CountryCode: text(v.CountryCode),
		IsRemote:    v.IsRemote,
		Area:        text(v.Area),
		Description: v.Description,
		Deadline:    deadline,
		ContentHash: itemhash.Compute(itemhash.Item{
			Title: v.Title, Organization: v.Company, Description: v.Description, Area: v.Area,
			Location: v.Location, CountryCode: v.CountryCode, Remote: v.IsRemote, Deadline: v.Deadline,
		}),
	}
}

func isActive(rows []queries.JobSource, key string) bool {
	for _, row := range rows {
		if row.Key == key {
			return row.Active
		}
	}
	return false
}

func onHosts(rawURL string, hosts []string) bool {
	parsed, err := url.Parse(rawURL)
	return err == nil && parsed.Scheme == "https" && slices.Contains(hosts, parsed.Hostname())
}

func text(value string) pgtype.Text {
	return pgtype.Text{String: value, Valid: value != ""}
}

func pgUUID(id uuid.UUID) pgtype.UUID {
	return pgtype.UUID{Bytes: id, Valid: true}
}
