package saved

import (
	"context"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/rnrnshn/oportunidades-api/internal/opportunities"
	"github.com/rnrnshn/oportunidades-api/pkg/db/queries"
)

var ErrNotFound = errors.New("saved: opportunity not found")

const (
	defaultPerPage = 20
	maxPerPage     = 100
)

type Service struct {
	repo Repository
}

type ListResult struct {
	Data []SavedItem                  `json:"data"`
	Meta opportunities.PaginationMeta `json:"meta"`
}

// SavedItem is a saved catalogue opportunity (kind "opportunity") or external vacancy (kind "external").
type SavedItem struct {
	Kind       string `json:"kind"`
	ID         string `json:"id"`
	Slug       string `json:"slug"`
	Title      string `json:"title"`
	Type       string `json:"type"`
	EntityName string `json:"entity_name"`
	Deadline   string `json:"deadline,omitempty"`
	Country    string `json:"country,omitempty"`
	Location   string `json:"location,omitempty"`
	URL        string `json:"url,omitempty"`
	Status     string `json:"status"`
}

type IDsResult struct {
	Data     []string `json:"data"`
	External []string `json:"external"`
}

func NewService(repo Repository) *Service {
	return &Service{repo: repo}
}

func (s *Service) Save(ctx context.Context, userID string, opportunityID string) error {
	user, opportunity, err := parseIDs(userID, opportunityID)
	if err != nil {
		return err
	}
	published, err := s.repo.IsPublishedOpportunity(ctx, opportunity)
	if err != nil {
		return fmt.Errorf("saved: check opportunity: %w", err)
	}
	if !published {
		return ErrNotFound
	}
	if err := s.repo.SaveOpportunity(ctx, queries.SaveOpportunityParams{UserID: user, OpportunityID: opportunity}); err != nil {
		return fmt.Errorf("saved: save opportunity: %w", err)
	}
	return nil
}

func (s *Service) Unsave(ctx context.Context, userID string, opportunityID string) error {
	user, opportunity, err := parseIDs(userID, opportunityID)
	if err != nil {
		return err
	}
	if err := s.repo.UnsaveOpportunity(ctx, queries.UnsaveOpportunityParams{UserID: user, OpportunityID: opportunity}); err != nil {
		return fmt.Errorf("saved: unsave opportunity: %w", err)
	}
	return nil
}

// SaveExternal saves an active external vacancy found by the matching worker.
func (s *Service) SaveExternal(ctx context.Context, userID string, vacancyID string) error {
	user, vacancy, err := parseIDs(userID, vacancyID)
	if err != nil {
		return err
	}
	active, err := s.repo.IsActiveExternalVacancy(ctx, vacancy)
	if err != nil {
		return fmt.Errorf("saved: check external vacancy: %w", err)
	}
	if !active {
		return ErrNotFound
	}
	if err := s.repo.SaveExternalVacancy(ctx, queries.SaveExternalVacancyParams{UserID: user, ExternalVacancyID: vacancy}); err != nil {
		return fmt.Errorf("saved: save external vacancy: %w", err)
	}
	return nil
}

func (s *Service) UnsaveExternal(ctx context.Context, userID string, vacancyID string) error {
	user, vacancy, err := parseIDs(userID, vacancyID)
	if err != nil {
		return err
	}
	if err := s.repo.UnsaveExternalVacancy(ctx, queries.UnsaveExternalVacancyParams{UserID: user, ExternalVacancyID: vacancy}); err != nil {
		return fmt.Errorf("saved: unsave external vacancy: %w", err)
	}
	return nil
}

// List returns saved catalogue opportunities and external vacancies together, newest first.
// Opportunity items keep the fields the public site already reads; kind tells them apart.
func (s *Service) List(ctx context.Context, userID string, page int, perPage int) (*ListResult, error) {
	user, err := parseID(userID)
	if err != nil {
		return nil, err
	}
	if page < 1 {
		page = 1
	}
	if perPage < 1 {
		perPage = defaultPerPage
	}
	if perPage > maxPerPage {
		perPage = maxPerPage
	}

	rows, err := s.repo.ListSavedItems(ctx, queries.ListSavedItemsParams{
		UserID:    user,
		RowLimit:  int32(perPage),
		RowOffset: int32((page - 1) * perPage),
	})
	if err != nil {
		return nil, fmt.Errorf("saved: list: %w", err)
	}
	total, err := s.repo.CountSavedItems(ctx, user)
	if err != nil {
		return nil, fmt.Errorf("saved: count: %w", err)
	}

	data := make([]SavedItem, 0, len(rows))
	for _, row := range rows {
		item := SavedItem{
			Kind: row.Kind, ID: uuid.UUID(row.ID.Bytes).String(), Slug: row.Slug, Title: row.Title, Type: row.Type,
			EntityName: row.Organization, Country: row.Country, Location: row.Location, URL: row.Url, Status: row.Status,
		}
		if row.Deadline.Valid {
			item.Deadline = row.Deadline.Time.Format(time.RFC3339)
		}
		data = append(data, item)
	}

	return &ListResult{
		Data: data,
		Meta: opportunities.PaginationMeta{
			Total:      total,
			Page:       page,
			PerPage:    perPage,
			TotalPages: int(math.Ceil(float64(total) / float64(perPage))),
		},
	}, nil
}

// IDs keeps opportunity IDs in data and lists saved external vacancy IDs separately.
func (s *Service) IDs(ctx context.Context, userID string) (*IDsResult, error) {
	user, err := parseID(userID)
	if err != nil {
		return nil, err
	}
	ids, err := s.repo.ListSavedOpportunityIDs(ctx, user)
	if err != nil {
		return nil, fmt.Errorf("saved: list ids: %w", err)
	}
	external, err := s.repo.ListSavedExternalVacancyIDs(ctx, user)
	if err != nil {
		return nil, fmt.Errorf("saved: list external ids: %w", err)
	}
	return &IDsResult{Data: uuidStrings(ids), External: uuidStrings(external)}, nil
}

func uuidStrings(ids []pgtype.UUID) []string {
	result := make([]string, 0, len(ids))
	for _, id := range ids {
		result = append(result, uuid.UUID(id.Bytes).String())
	}
	return result
}

func parseIDs(userID string, opportunityID string) (pgtype.UUID, pgtype.UUID, error) {
	user, err := parseID(userID)
	if err != nil {
		return pgtype.UUID{}, pgtype.UUID{}, err
	}
	opportunity, err := parseID(opportunityID)
	if err != nil {
		return pgtype.UUID{}, pgtype.UUID{}, ErrNotFound
	}
	return user, opportunity, nil
}

func parseID(value string) (pgtype.UUID, error) {
	id, err := uuid.Parse(value)
	if err != nil {
		return pgtype.UUID{}, fmt.Errorf("saved: invalid id: %w", err)
	}
	return pgtype.UUID{Bytes: id, Valid: true}, nil
}
