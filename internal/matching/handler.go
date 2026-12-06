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
	"github.com/rnrnshn/oportunidades-api/internal/profile"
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
	ListUserCompanyMatches(ctx context.Context, arg queries.ListUserCompanyMatchesParams) ([]queries.ListUserCompanyMatchesRow, error)
	ListOpenCompanyVacancies(ctx context.Context, companyKeys []string) ([]queries.ListOpenCompanyVacanciesRow, error)
	UpdateCompanyMatchStatus(ctx context.Context, arg queries.UpdateCompanyMatchStatusParams) (queries.UpdateCompanyMatchStatusRow, error)
}

// companyListLimit and companyVacanciesShown cap the companies section of GET /matches.
const (
	companyListLimit      = 20
	companyVacanciesShown = 5
	// closeBand: matches this many points below the minimum score are returned as "close" (a partial fit).
	closeBand  = 20
	closeLimit = 10
)

type companyVacancy struct {
	ID       string     `json:"id"`
	Title    string     `json:"title"`
	URL      string     `json:"url"`
	Deadline *time.Time `json:"deadline"`
}

type companyMatchResponse struct {
	ID         string           `json:"id"`
	Name       string           `json:"name"`
	Agency     bool             `json:"agency"`
	Score      int16            `json:"score"`
	Reason     string           `json:"reason"`
	Status     string           `json:"status"`
	ComputedAt time.Time        `json:"computed_at"`
	Vacancies  []companyVacancy `json:"vacancies"`
}

type Handler struct {
	queries  Queries
	minScore int
	search   *Service
}

// NewHandler serves the matches API; search runs on-site searches (POST /matches/refresh).
func NewHandler(q Queries, minScore int, search *Service) *Handler {
	return &Handler{queries: q, minScore: minScore, search: search}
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
	// Partner marks a verified vacancy from a partner ("Verificada · parceiro").
	Partner bool `json:"partner"`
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

	ctx := c.UserContext()
	rows, err := h.queries.ListUserMatches(ctx, queries.ListUserMatchesParams{
		UserID: user, MinScore: int32(h.minScore), MaxScore: 100, Statuses: statuses, RowOffset: int32((page - 1) * perPage), RowLimit: int32(perPage),
	})
	if err != nil {
		return err
	}
	total, err := h.queries.CountUserMatches(ctx, queries.CountUserMatchesParams{UserID: user, MinScore: int32(h.minScore), MaxScore: 100, Statuses: statuses})
	if err != nil {
		return err
	}
	totalPages := (total + int64(perPage) - 1) / int64(perPage)
	companies, err := h.companyMatches(ctx, user, statuses, h.minScore, 100)
	if err != nil {
		return err
	}
	// Close matches: a partial fit (closeBand points below the minimum), shown apart and labelled as such.
	closeMin, closeMax := max(h.minScore-closeBand, 0), h.minScore-1
	closeRows, err := h.queries.ListUserMatches(ctx, queries.ListUserMatchesParams{
		UserID: user, MinScore: int32(closeMin), MaxScore: int32(closeMax), Statuses: statuses, RowLimit: closeLimit,
	})
	if err != nil {
		return err
	}
	closeCompanies, err := h.companyMatches(ctx, user, statuses, closeMin, closeMax)
	if err != nil {
		return err
	}
	return c.JSON(fiber.Map{
		"data": toMatchResponses(rows), "meta": fiber.Map{"page": page, "per_page": perPage, "total": total, "total_pages": totalPages}, "companies": companies,
		"close": fiber.Map{"data": toMatchResponses(closeRows), "companies": closeCompanies},
	})
}

func toMatchResponses(rows []queries.ListUserMatchesRow) []matchResponse {
	data := make([]matchResponse, len(rows))
	for i, row := range rows {
		item := matchItem{Title: row.Title, Organization: row.Organization, Location: row.Location, IsRemote: row.IsRemote, Deadline: timePtr(row.Deadline), Partner: row.Partner}
		if row.OpportunityID.Valid {
			item.Kind, item.ID, item.Slug = KindOpportunity, uuid.UUID(row.OpportunityID.Bytes).String(), row.OpportunitySlug.String
		} else {
			item.Kind, item.ID, item.URL, item.Source = KindExternal, uuid.UUID(row.ExternalVacancyID.Bytes).String(), row.ExternalUrl.String, row.SourceKey.String
		}
		data[i] = matchResponse{ID: uuid.UUID(row.ID.Bytes).String(), Score: row.Score, Reason: row.Reason, Status: row.Status, ComputedAt: row.ComputedAt.Time, Item: item}
	}
	return data
}

// companyMatches lists company matches in the same status filter, each with its open vacancies.
func (h *Handler) companyMatches(ctx context.Context, user pgtype.UUID, statuses []string, minScore, maxScore int) ([]companyMatchResponse, error) {
	rows, err := h.queries.ListUserCompanyMatches(ctx, queries.ListUserCompanyMatchesParams{UserID: user, MinScore: int32(minScore), MaxScore: int32(maxScore), Statuses: statuses, RowLimit: companyListLimit})
	if err != nil {
		return nil, err
	}
	out := make([]companyMatchResponse, len(rows))
	if len(rows) == 0 {
		return out, nil
	}
	keys := make([]string, len(rows))
	for i, row := range rows {
		keys[i] = row.CompanyKey
	}
	vacancies, err := h.queries.ListOpenCompanyVacancies(ctx, keys)
	if err != nil {
		return nil, err
	}
	byCompany := map[string][]companyVacancy{}
	for _, v := range vacancies {
		if len(byCompany[v.CompanyKey]) < companyVacanciesShown {
			byCompany[v.CompanyKey] = append(byCompany[v.CompanyKey], companyVacancy{ID: uuid.UUID(v.ID.Bytes).String(), Title: v.Title, URL: v.Url, Deadline: timePtr(v.Deadline)})
		}
	}
	for i, row := range rows {
		list := byCompany[row.CompanyKey]
		if list == nil {
			list = []companyVacancy{}
		}
		out[i] = companyMatchResponse{ID: uuid.UUID(row.ID.Bytes).String(), Name: row.DisplayName, Agency: IsRecruitmentAgency(row.CompanyKey), Score: row.Score, Reason: row.Reason, Status: row.Status, ComputedAt: row.ComputedAt.Time, Vacancies: list}
	}
	return out, nil
}

// UpdateCompanyStatus marks a company match seen or dismissed (a dismissal lasts 90 days).
func (h *Handler) UpdateCompanyStatus(c *fiber.Ctx) error {
	user, err := currentUser(c)
	if err != nil {
		return err
	}
	id, err := uuid.Parse(c.Params("id"))
	if err != nil {
		return apierror.NotFound("Empresa não encontrada.")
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
	row, err := h.queries.UpdateCompanyMatchStatus(c.UserContext(), queries.UpdateCompanyMatchStatusParams{ID: pgUUID(id), UserID: user, Status: input.Status})
	if errors.Is(err, pgx.ErrNoRows) {
		return apierror.NotFound("Empresa não encontrada.")
	}
	if err != nil {
		return err
	}
	return c.JSON(fiber.Map{"data": fiber.Map{"id": uuid.UUID(row.ID.Bytes).String(), "status": row.Status}})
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

// Refresh runs a search while the student waits. The profile must be ready, and each account
// has profile.SearchesPerDay searches per Africa/Maputo day.
func (h *Handler) Refresh(c *fiber.Ctx) error {
	user, err := currentUser(c)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(c.UserContext(), 90*time.Second)
	defer cancel()
	result, err := h.search.SearchNow(ctx, uuid.UUID(user.Bytes))
	var limit *LimitError
	var incomplete *IncompleteError
	switch {
	case err == nil:
		return c.JSON(fiber.Map{"data": result})
	case errors.As(err, &limit):
		return apierror.New(fiber.StatusTooManyRequests, "SEARCH_LIMIT", "Já usaste as 3 pesquisas de hoje. Podes pesquisar de novo amanhã.", map[string]any{"next_allowed_at": limit.NextAt, "used": profile.SearchesPerDay})
	case errors.As(err, &incomplete):
		return apierror.New(fiber.StatusConflict, "PROFILE_INCOMPLETE", "Completa o teu perfil para procurares vagas.", map[string]any{"missing": incomplete.Missing})
	case errors.Is(err, ErrNotEligible):
		return apierror.New(fiber.StatusForbidden, "CONSENT_REQUIRED", "Activa as recomendações no teu perfil primeiro.", nil)
	case errors.Is(err, ErrSearchRunning):
		return apierror.New(fiber.StatusConflict, "SEARCH_IN_PROGRESS", "Já está a decorrer uma pesquisa. Aguarda um momento.", nil)
	case errors.Is(err, ErrProfileChanged):
		return apierror.New(fiber.StatusConflict, "PROFILE_CHANGED", "O teu perfil mudou durante a pesquisa. Tenta novamente.", nil)
	case errors.Is(err, ErrUnavailable):
		return apierror.New(fiber.StatusServiceUnavailable, "SEARCH_UNAVAILABLE", "As recomendações não estão disponíveis de momento.", nil)
	default:
		return apierror.New(fiber.StatusBadGateway, "SEARCH_FAILED", "Não foi possível concluir a pesquisa. Tenta novamente dentro de alguns minutos.", nil)
	}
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
