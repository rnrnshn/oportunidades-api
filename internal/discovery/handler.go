package discovery

import (
	"errors"
	"strconv"
	"strings"

	"github.com/gofiber/fiber/v2"

	appauth "github.com/rnrnshn/oportunidades-api/internal/auth"
	"github.com/rnrnshn/oportunidades-api/internal/cms"
	"github.com/rnrnshn/oportunidades-api/pkg/apierror"
	"github.com/rnrnshn/oportunidades-api/pkg/validation"
)

var vacancyStatuses = []string{"active", "expired", "hidden", "promoted"}

type Handler struct {
	service *Service
}

func NewHandler(service *Service) *Handler {
	return &Handler{service: service}
}

func (h *Handler) ListSources(c *fiber.Ctx) error {
	sources, err := h.service.ListSources(c.UserContext())
	if err != nil {
		return err
	}
	return c.JSON(fiber.Map{"data": sources})
}

func (h *Handler) RecordTermsReview(c *fiber.Ctx) error {
	var input struct {
		Notes string `json:"notes"`
	}
	if err := c.BodyParser(&input); err != nil {
		return apierror.Validation("Corpo do pedido inválido.", nil)
	}
	errs := validation.New()
	errs.Required("notes", input.Notes, "Resume o que os termos de utilização permitem.")
	errs.MaxLength("notes", input.Notes, 2000, "Máximo de 2000 caracteres.")
	if errs.HasAny() {
		return apierror.Validation("Dados inválidos.", errs.Details())
	}
	if err := h.service.RecordTermsReview(c.UserContext(), c.Params("key"), input.Notes); err != nil {
		return handleError(err)
	}
	return h.ListSources(c)
}

func (h *Handler) Activate(c *fiber.Ctx) error   { return h.setActive(c, true) }
func (h *Handler) Deactivate(c *fiber.Ctx) error { return h.setActive(c, false) }

func (h *Handler) setActive(c *fiber.Ctx, active bool) error {
	if err := h.service.SetActive(c.UserContext(), c.Params("key"), active); err != nil {
		return handleError(err)
	}
	return h.ListSources(c)
}

func (h *Handler) ListVacancies(c *fiber.Ctx) error {
	status := strings.TrimSpace(c.Query("status"))
	errs := validation.New()
	if status != "" {
		errs.Enum("status", status, vacancyStatuses, "Estado inválido.")
	}
	errs.IntRange("page", c.Query("page"), 1, 100000, "page deve ser um inteiro >= 1.")
	errs.IntRange("per_page", c.Query("per_page"), 1, 100, "per_page deve estar entre 1 e 100.")
	errs.MaxLength("q", c.Query("q"), 100, "Pesquisa com no máximo 100 caracteres.")
	if errs.HasAny() {
		return apierror.Validation("Parâmetros inválidos.", errs.Details())
	}
	page, _ := strconv.Atoi(c.Query("page", "1"))
	perPage, _ := strconv.Atoi(c.Query("per_page", "20"))
	result, err := h.service.ListVacancies(c.UserContext(), status, c.Query("q"), page, perPage)
	if err != nil {
		return err
	}
	totalPages := (result.Total + int64(perPage) - 1) / int64(perPage)
	return c.JSON(fiber.Map{"data": result.Data, "meta": fiber.Map{"page": page, "per_page": perPage, "total": result.Total, "total_pages": totalPages}})
}

func (h *Handler) Hide(c *fiber.Ctx) error {
	row, err := h.service.Hide(c.UserContext(), c.Params("id"))
	if err != nil {
		return handleError(err)
	}
	return c.JSON(fiber.Map{"data": row})
}

func (h *Handler) Promote(c *fiber.Ctx) error {
	user, ok := appauth.CurrentUser(c)
	if !ok {
		return apierror.Unauthorized("Token inválido.")
	}
	row, draftID, err := h.service.Promote(c.UserContext(), cms.Actor{UserID: user.ID, Role: user.Role}, c.Params("id"))
	if err != nil {
		return handleError(err)
	}
	return c.JSON(fiber.Map{"data": row, "meta": fiber.Map{"opportunity_id": draftID}})
}

func handleError(err error) error {
	switch {
	case errors.Is(err, ErrUnknownSource):
		return apierror.NotFound("Fonte de vagas não encontrada.")
	case errors.Is(err, ErrTermsRequired):
		return apierror.New(fiber.StatusConflict, "TERMS_REVIEW_REQUIRED", "Regista a revisão dos termos de utilização antes de activar esta fonte.", nil)
	case errors.Is(err, ErrNotFound):
		return apierror.NotFound("Vaga externa não encontrada.")
	}
	return err
}
