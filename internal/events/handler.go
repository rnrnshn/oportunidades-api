package events

import (
	"context"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	appauth "github.com/rnrnshn/oportunidades-api/internal/auth"
	"github.com/rnrnshn/oportunidades-api/pkg/apierror"
	"github.com/rnrnshn/oportunidades-api/pkg/db/queries"
	"github.com/rnrnshn/oportunidades-api/pkg/validation"
)

// clientEvents are the only events the site may send; the API writes the others itself.
var clientEvents = []string{ResultOpened, ApplyClicked}

var subjectTypes = []string{SubjectOpportunity, SubjectExternal, SubjectCompany}

type Queries interface {
	MetricsPerDay(ctx context.Context, since pgtype.Timestamptz) ([]queries.MetricsPerDayRow, error)
	MetricsTotals(ctx context.Context, since pgtype.Timestamptz) ([]queries.MetricsTotalsRow, error)
	MetricsTopVacancies(ctx context.Context, arg queries.MetricsTopVacanciesParams) ([]queries.MetricsTopVacanciesRow, error)
}

type Handler struct {
	recorder Recorder
	queries  Queries
	now      func() time.Time
}

func NewHandler(recorder Recorder, q Queries) *Handler {
	return &Handler{recorder: recorder, queries: q, now: time.Now}
}

// Track records a client event (POST /v1/account/events): result_opened or apply_clicked on a subject.
func (h *Handler) Track(c *fiber.Ctx) error {
	user, ok := appauth.CurrentUser(c)
	if !ok {
		return apierror.Unauthorized("Token inválido.")
	}
	userID, err := uuid.Parse(user.ID)
	if err != nil {
		return apierror.Unauthorized("Token inválido.")
	}
	var input struct {
		Name        string `json:"name"`
		SubjectType string `json:"subject_type"`
		SubjectID   string `json:"subject_id"`
	}
	if err := c.BodyParser(&input); err != nil {
		return apierror.Validation("Corpo do pedido inválido.", nil)
	}
	errs := validation.New()
	errs.Enum("name", input.Name, clientEvents, "Evento inválido.")
	errs.Enum("subject_type", input.SubjectType, subjectTypes, "Tipo inválido.")
	errs.UUID("subject_id", input.SubjectID, "subject_id deve ser um UUID válido.")
	if errs.HasAny() {
		return apierror.Validation("Dados inválidos.", errs.Details())
	}
	h.recorder.Record(c.UserContext(), userID, input.Name, &Subject{Type: input.SubjectType, ID: uuid.MustParse(input.SubjectID)})
	return c.SendStatus(fiber.StatusNoContent)
}

type topVacancy struct {
	SubjectType  string `json:"subject_type"`
	SubjectID    string `json:"subject_id"`
	Title        string `json:"title"`
	Organization string `json:"organization"`
	Opens        int32  `json:"opens"`
	ApplyClicks  int32  `json:"apply_clicks"`
	Saves        int32  `json:"saves"`
}

type dayCount struct {
	Day   string `json:"day"`
	Name  string `json:"name"`
	Total int32  `json:"total"`
}

type total struct {
	Name     string `json:"name"`
	Total    int32  `json:"total"`
	Accounts int32  `json:"accounts"`
}

// Metrics returns event counts for the admin dashboard (GET /v1/admin/metrics?days=30).
func (h *Handler) Metrics(c *fiber.Ctx) error {
	days := c.QueryInt("days", 30)
	if days < 1 || days > 365 {
		days = 30
	}
	since := pgtype.Timestamptz{Time: h.now().AddDate(0, 0, -days), Valid: true}
	ctx := c.UserContext()
	perDay, err := h.queries.MetricsPerDay(ctx, since)
	if err != nil {
		return err
	}
	totals, err := h.queries.MetricsTotals(ctx, since)
	if err != nil {
		return err
	}
	top, err := h.queries.MetricsTopVacancies(ctx, queries.MetricsTopVacanciesParams{Since: since, RowLimit: 10})
	if err != nil {
		return err
	}
	data := struct {
		Days         int          `json:"days"`
		Totals       []total      `json:"totals"`
		PerDay       []dayCount   `json:"per_day"`
		TopVacancies []topVacancy `json:"top_vacancies"`
	}{Days: days, Totals: []total{}, PerDay: []dayCount{}, TopVacancies: []topVacancy{}}
	for _, row := range totals {
		data.Totals = append(data.Totals, total{Name: row.Name, Total: row.Total, Accounts: row.Accounts})
	}
	for _, row := range perDay {
		data.PerDay = append(data.PerDay, dayCount{Day: row.Day.Time.Format(time.DateOnly), Name: row.Name, Total: row.Total})
	}
	for _, row := range top {
		data.TopVacancies = append(data.TopVacancies, topVacancy{
			SubjectType: row.SubjectType, SubjectID: uuid.UUID(row.SubjectID.Bytes).String(), Title: row.Title, Organization: row.Organization,
			Opens: row.Opens, ApplyClicks: row.ApplyClicks, Saves: row.Saves,
		})
	}
	return c.JSON(fiber.Map{"data": data})
}
