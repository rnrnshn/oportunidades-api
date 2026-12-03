package matching

import (
	"context"
	"errors"
	"strconv"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	appauth "github.com/rnrnshn/oportunidades-api/internal/auth"
	"github.com/rnrnshn/oportunidades-api/pkg/apierror"
	"github.com/rnrnshn/oportunidades-api/pkg/db/queries"
	"github.com/rnrnshn/oportunidades-api/pkg/validation"
)

// statusFilters maps the ?status= values to stored statuses. "active" (default) is new + seen.
var statusFilters = map[string][]string{
	"active":    {"new", "seen"},
	"new":       {"new"},
	"seen":      {"seen"},
	"dismissed": {"dismissed"},
}

type Queries interface {
	ListUserMatches(ctx context.Context, arg queries.ListUserMatchesParams) ([]queries.ListUserMatchesRow, error)
	CountUserMatches(ctx context.Context, arg queries.CountUserMatchesParams) (int64, error)
	UpdateMatchStatus(ctx context.Context, arg queries.UpdateMatchStatusParams) (queries.UpdateMatchStatusRow, error)
	RequestMatchRefresh(ctx context.Context, userID pgtype.UUID) (int64, error)
}

type Handler struct {
	queries  Queries
	minScore int
}

func NewHandler(q Queries, minScore int) *Handler {
	return &Handler{queries: q, minScore: minScore}
}

type matchItem struct {
	Kind         string     `json:"kind"`
	ID           string     `json:"id"`
	Slug         string     `json:"slug,omitempty"`
	URL          string     `json:"url,omitempty"`
	Source       string     `json:"source,omitempty"`
	Title        string     `json:"title"`
	Organization string     `json:"organization"`
	Location     string     `json:"location"`
	IsRemote     bool       `json:"is_remote"`
	Deadline     *time.Time `json:"deadline"`
}

type matchResponse struct {
	ID         string    `json:"id"`
	Score      int16     `json:"score"`
	Reason     string    `json:"reason"`
	Status     string    `json:"status"`
	ComputedAt time.Time `json:"computed_at"`
	Item       matchItem `json:"item"`
}

func (h *Handler) List(c *fiber.Ctx) error {
	user, err := currentUser(c)
	if err != nil {
		return err
	}
	status := c.Query("status", "active")
	errs := validation.New()
	errs.Enum("status", status, []string{"active", "new", "seen", "dismissed"}, "Estado inválido.")
	errs.IntRange("page", c.Query("page"), 1, 100000, "page deve ser um inteiro >= 1.")
	errs.IntRange("per_page", c.Query("per_page"), 1, 100, "per_page deve estar entre 1 e 100.")
	if errs.HasAny() {
		return apierror.Validation("Parâmetros inválidos.", errs.Details())
	}
	page, _ := strconv.Atoi(c.Query("page", "1"))
	perPage, _ := strconv.Atoi(c.Query("per_page", "20"))
	statuses := statusFilters[status]

	rows, err := h.queries.ListUserMatches(c.UserContext(), queries.ListUserMatchesParams{
		UserID: user, MinScore: int32(h.minScore), Statuses: statuses, RowOffset: int32((page - 1) * perPage), RowLimit: int32(perPage),
	})
	if err != nil {
		return err
	}
	total, err := h.queries.CountUserMatches(c.UserContext(), queries.CountUserMatchesParams{UserID: user, MinScore: int32(h.minScore), Statuses: statuses})
	if err != nil {
		return err
	}
	data := make([]matchResponse, len(rows))
	for i, row := range rows {
		item := matchItem{Title: row.Title, Organization: row.Organization, Location: row.Location, IsRemote: row.IsRemote, Deadline: timePtr(row.Deadline)}
		if row.OpportunityID.Valid {
			item.Kind, item.ID, item.Slug = KindOpportunity, uuid.UUID(row.OpportunityID.Bytes).String(), row.OpportunitySlug.String
		} else {
			item.Kind, item.ID, item.URL, item.Source = KindExternal, uuid.UUID(row.ExternalVacancyID.Bytes).String(), row.ExternalUrl.String, row.SourceKey.String
		}
		data[i] = matchResponse{ID: uuid.UUID(row.ID.Bytes).String(), Score: row.Score, Reason: row.Reason, Status: row.Status, ComputedAt: row.ComputedAt.Time, Item: item}
	}
	totalPages := (total + int64(perPage) - 1) / int64(perPage)
	return c.JSON(fiber.Map{"data": data, "meta": fiber.Map{"page": page, "per_page": perPage, "total": total, "total_pages": totalPages}})
}

func (h *Handler) UpdateStatus(c *fiber.Ctx) error {
	user, err := currentUser(c)
	if err != nil {
		return err
	}
	id, err := uuid.Parse(c.Params("id"))
	if err != nil {
		return apierror.NotFound("Recomendação não encontrada.")
	}
	var input struct {
		Status string `json:"status"`
	}
	if err := c.BodyParser(&input); err != nil {
		return apierror.Validation("Corpo do pedido inválido.", nil)
	}
	errs := validation.New()
	errs.Enum("status", input.Status, []string{"new", "seen", "dismissed"}, "Estado inválido.")
	if errs.HasAny() {
		return apierror.Validation("Dados inválidos.", errs.Details())
	}
	row, err := h.queries.UpdateMatchStatus(c.UserContext(), queries.UpdateMatchStatusParams{ID: pgUUID(id), UserID: user, Status: input.Status})
	if errors.Is(err, pgx.ErrNoRows) {
		return apierror.NotFound("Recomendação não encontrada.")
	}
	if err != nil {
		return err
	}
	return c.JSON(fiber.Map{"data": fiber.Map{"id": uuid.UUID(row.ID.Bytes).String(), "status": row.Status}})
}

// Refresh queues the student now. The route is rate-limited to once per 6 hours.
func (h *Handler) Refresh(c *fiber.Ctx) error {
	user, err := currentUser(c)
	if err != nil {
		return err
	}
	queued, err := h.queries.RequestMatchRefresh(c.UserContext(), user)
	if err != nil {
		return err
	}
	if queued == 0 {
		return apierror.New(fiber.StatusForbidden, "CONSENT_REQUIRED", "Activa as recomendações no teu perfil primeiro.", nil)
	}
	return c.JSON(fiber.Map{"data": fiber.Map{"match_pending": true}})
}

func currentUser(c *fiber.Ctx) (pgtype.UUID, error) {
	user, ok := appauth.CurrentUser(c)
	if !ok {
		return pgtype.UUID{}, apierror.Unauthorized("Token inválido.")
	}
	id, err := uuid.Parse(user.ID)
	if err != nil {
		return pgtype.UUID{}, apierror.Unauthorized("Token inválido.")
	}
	return pgUUID(id), nil
}
