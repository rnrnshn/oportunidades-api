package discovery

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/rnrnshn/oportunidades-api/internal/cms"
	"github.com/rnrnshn/oportunidades-api/pkg/db/queries"
)

const failingThreshold = 5

type SourceStatus struct {
	Key                 string     `json:"key"`
	Name                string     `json:"name"`
	BaseURL             string     `json:"base_url"`
	AllowedHosts        []string   `json:"allowed_hosts"`
	Unverified          bool       `json:"rules_unverified"`
	Active              bool       `json:"active"`
	TermsReviewedAt     *time.Time `json:"terms_reviewed_at"`
	TermsNotes          string     `json:"terms_notes"`
	LastSuccessAt       *time.Time `json:"last_success_at"`
	LastError           string     `json:"last_error"`
	ConsecutiveFailures int32      `json:"consecutive_failures"`
	Failing             bool       `json:"failing"`
}

// ListSources merges the code-defined sources with their stored state.
func (s *Service) ListSources(ctx context.Context) ([]SourceStatus, error) {
	rows, err := s.repo.ListJobSources(ctx)
	if err != nil {
		return nil, err
	}
	byKey := map[string]queries.JobSource{}
	for _, row := range rows {
		byKey[row.Key] = row
	}
	result := make([]SourceStatus, 0, len(s.sources))
	for _, source := range s.sources {
		status := SourceStatus{Key: source.Key, Name: source.Name, BaseURL: source.BaseURL, AllowedHosts: source.AllowedHosts, Unverified: source.Unverified}
		if row, ok := byKey[source.Key]; ok {
			status.Active = row.Active
			status.TermsReviewedAt = timePtr(row.TermsReviewedAt)
			status.TermsNotes = row.TermsNotes.String
			status.LastSuccessAt = timePtr(row.LastSuccessAt)
			status.LastError = row.LastError.String
			status.ConsecutiveFailures = row.ConsecutiveFailures
			status.Failing = row.ConsecutiveFailures >= failingThreshold
		}
		result = append(result, status)
	}
	return result, nil
}

func (s *Service) RecordTermsReview(ctx context.Context, key, notes string) error {
	source, ok := s.sourceByKey(key)
	if !ok {
		return ErrUnknownSource
	}
	_, err := s.repo.RecordJobSourceTermsReview(ctx, queries.RecordJobSourceTermsReviewParams{
		Key: source.Key, Name: source.Name, BaseUrl: source.BaseURL, AllowedHosts: source.AllowedHosts, TermsNotes: text(strings.TrimSpace(notes)),
	})
	return err
}

func (s *Service) SetActive(ctx context.Context, key string, active bool) error {
	if _, ok := s.sourceByKey(key); !ok {
		return ErrUnknownSource
	}
	_, err := s.repo.SetJobSourceActive(ctx, queries.SetJobSourceActiveParams{Key: key, Active: active})
	if errors.Is(err, pgx.ErrNoRows) {
		if active {
			return ErrTermsRequired
		}
		return nil
	}
	return err
}

type VacancyList struct {
	Data  []queries.ExternalVacancy `json:"data"`
	Total int64                     `json:"total"`
}

func (s *Service) ListVacancies(ctx context.Context, status, search string, page, perPage int) (VacancyList, error) {
	filter, q := text(status), text(strings.TrimSpace(search))
	rows, err := s.repo.ListExternalVacancies(ctx, queries.ListExternalVacanciesParams{Limit: int32(perPage), Offset: int32((page - 1) * perPage), Status: filter, Q: q})
	if err != nil {
		return VacancyList{}, err
	}
	total, err := s.repo.CountExternalVacancies(ctx, queries.CountExternalVacanciesParams{Status: filter, Q: q})
	return VacancyList{Data: rows, Total: total}, err
}

func (s *Service) Hide(ctx context.Context, id string) (queries.ExternalVacancy, error) {
	parsed, err := uuid.Parse(id)
	if err != nil {
		return queries.ExternalVacancy{}, ErrNotFound
	}
	row, err := s.repo.HideExternalVacancy(ctx, pgUUID(parsed))
	if errors.Is(err, pgx.ErrNoRows) {
		return queries.ExternalVacancy{}, ErrNotFound
	}
	return row, err
}

// Promote creates an unverified catalogue draft from an external vacancy; an editor reviews and publishes it.
func (s *Service) Promote(ctx context.Context, actor cms.Actor, id string) (queries.ExternalVacancy, string, error) {
	parsed, err := uuid.Parse(id)
	if err != nil {
		return queries.ExternalVacancy{}, "", ErrNotFound
	}
	vacancy, err := s.repo.GetExternalVacancy(ctx, pgUUID(parsed))
	if errors.Is(err, pgx.ErrNoRows) {
		return queries.ExternalVacancy{}, "", ErrNotFound
	}
	if err != nil {
		return queries.ExternalVacancy{}, "", err
	}
	country := "Moçambique"
	if vacancy.CountryCode.Valid {
		if name, err := s.repo.GetCountryNameByCode(ctx, vacancy.CountryCode.String); err == nil {
			country = name
		}
	}
	deadline := ""
	if vacancy.Deadline.Valid {
		deadline = vacancy.Deadline.Time.Format(time.RFC3339)
	}
	entity := vacancy.Company.String
	if entity == "" {
		entity = "Empresa não indicada"
	}
	created, err := s.drafts.CreateOpportunity(ctx, actor, cms.CreateOpportunityInput{
		PublishedBy: actor.UserID, Title: vacancy.Title, Type: "emprego", EntityName: entity,
		Description: vacancy.Description, Deadline: deadline, ApplyURL: vacancy.Url, ExternalURLLabel: "Ver anúncio original",
		Country: country, Location: vacancy.Location.String, IsRemote: vacancy.IsRemote, Area: vacancy.Area.String,
	})
	if err != nil {
		return queries.ExternalVacancy{}, "", fmt.Errorf("discovery: create draft: %w", err)
	}
	draftID, err := uuid.Parse(created.Data.ID)
	if err != nil {
		return queries.ExternalVacancy{}, "", fmt.Errorf("discovery: draft id: %w", err)
	}
	row, err := s.repo.MarkExternalVacancyPromoted(ctx, queries.MarkExternalVacancyPromotedParams{ID: vacancy.ID, PromotedOpportunityID: pgUUID(draftID)})
	return row, created.Data.ID, err
}

func (s *Service) sourceByKey(key string) (Source, bool) {
	for _, source := range s.sources {
		if source.Key == key {
			return source, true
		}
	}
	return Source{}, false
}

func timePtr(value pgtype.Timestamptz) *time.Time {
	if !value.Valid {
		return nil
	}
	t := value.Time
	return &t
}
