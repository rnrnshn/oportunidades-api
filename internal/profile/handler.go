package profile

import (
	"errors"
	"fmt"
	"io"
	"strconv"
	"time"

	"github.com/gofiber/fiber/v2"

	appauth "github.com/rnrnshn/oportunidades-api/internal/auth"
	"github.com/rnrnshn/oportunidades-api/pkg/apierror"
	"github.com/rnrnshn/oportunidades-api/pkg/validation"
)

type Handler struct {
	service *Service
}

func NewHandler(service *Service) *Handler {
	return &Handler{service: service}
}

type consentResponse struct {
	Given          bool       `json:"given"`
	Version        string     `json:"version"`
	At             *time.Time `json:"at"`
	CurrentVersion string     `json:"current_version"`
}

type profileResponse struct {
	Exists bool `json:"exists"`
	Fields
	Settings
	Consent        consentResponse `json:"consent"`
	PartnerConsent consentResponse `json:"partner_consent"`
	ProfileVersion int32           `json:"profile_version"`
	MatchPending   bool            `json:"match_pending"`
	LastMatchedAt  *time.Time      `json:"last_matched_at"`
	UpdatedAt      *time.Time      `json:"updated_at"`
	// Ready means the profile may search; Missing names what blocks it (see readiness.go).
	Ready        bool       `json:"ready"`
	Missing      []string   `json:"missing"`
	SearchesLeft int        `json:"searches_left"`
	NextSearchAt *time.Time `json:"next_search_at"`
}

func toResponse(p Profile, exists bool) fiber.Map {
	fields := p.Fields
	if fields.Areas == nil {
		fields = fields.Normalize()
	}
	now := time.Now()
	ready, missing := Readiness(p.ConsentVersion, p.HasConsent(), p.MatchingEnabled, fields)
	left := SearchesLeft(p.SearchDate, p.SearchesUsed, now)
	var nextSearch *time.Time
	if left == 0 {
		next := NextSearchDay(now)
		nextSearch = &next
	}
	return fiber.Map{"data": profileResponse{
		Ready:        ready,
		Missing:      missing,
		SearchesLeft: left,
		NextSearchAt: nextSearch,
		Exists:       exists,
		Fields:       fields,
		Settings:     Settings{MatchingEnabled: p.MatchingEnabled, NotifyEmail: p.NotifyEmail},
		Consent: consentResponse{
			Given:          p.HasConsent(),
			Version:        p.ConsentVersion,
			At:             p.ConsentAt,
			CurrentVersion: CurrentConsentVersion,
		},
		PartnerConsent: consentResponse{
			Given:          p.PartnerConsentAt != nil,
			Version:        p.PartnerConsentVersion,
			At:             p.PartnerConsentAt,
			CurrentVersion: CurrentPartnerConsentVersion,
		},
		ProfileVersion: p.ProfileVersion,
		MatchPending:   p.MatchDueAt != nil,
		LastMatchedAt:  p.LastMatchedAt,
		UpdatedAt:      p.UpdatedAt,
	}}
}

func (h *Handler) Get(c *fiber.Ctx) error {
	user, ok := appauth.CurrentUser(c)
	if !ok {
		return apierror.Unauthorized("Token inválido.")
	}
	profile, exists, err := h.service.Get(c.UserContext(), user.ID)
	if err != nil {
		return handleError(err)
	}
	return c.JSON(toResponse(profile, exists))
}

func (h *Handler) Update(c *fiber.Ctx) error {
	user, ok := appauth.CurrentUser(c)
	if !ok {
		return apierror.Unauthorized("Token inválido.")
	}
	var input UpdateInput
	if err := c.BodyParser(&input); err != nil {
		return apierror.Validation("Corpo do pedido inválido.", nil)
	}
	if errs := validateInput(input); errs.HasAny() {
		return apierror.Validation("Dados do perfil inválidos.", errs.Details())
	}
	profile, err := h.service.Update(c.UserContext(), user.ID, input)
	if err != nil {
		return handleError(err)
	}
	return c.JSON(toResponse(profile, true))
}

func (h *Handler) GiveConsent(c *fiber.Ctx) error {
	user, ok := appauth.CurrentUser(c)
	if !ok {
		return apierror.Unauthorized("Token inválido.")
	}
	var input struct {
		Version string `json:"version"`
	}
	if err := c.BodyParser(&input); err != nil {
		return apierror.Validation("Corpo do pedido inválido.", nil)
	}
	profile, err := h.service.GiveConsent(c.UserContext(), user.ID, input.Version)
	if err != nil {
		return handleError(err)
	}
	return c.JSON(toResponse(profile, true))
}

func (h *Handler) WithdrawConsent(c *fiber.Ctx) error {
	user, ok := appauth.CurrentUser(c)
	if !ok {
		return apierror.Unauthorized("Token inválido.")
	}
	profile, exists, err := h.service.WithdrawConsent(c.UserContext(), user.ID)
	if err != nil {
		return handleError(err)
	}
	return c.JSON(toResponse(profile, exists))
}

func (h *Handler) GivePartnerConsent(c *fiber.Ctx) error {
	user, ok := appauth.CurrentUser(c)
	if !ok {
		return apierror.Unauthorized("Token inválido.")
	}
	var input struct {
		Version string `json:"version"`
	}
	if err := c.BodyParser(&input); err != nil {
		return apierror.Validation("Corpo do pedido inválido.", nil)
	}
	profile, err := h.service.GivePartnerConsent(c.UserContext(), user.ID, input.Version)
	if err != nil {
		return handleError(err)
	}
	return c.JSON(toResponse(profile, true))
}

func (h *Handler) WithdrawPartnerConsent(c *fiber.Ctx) error {
	user, ok := appauth.CurrentUser(c)
	if !ok {
		return apierror.Unauthorized("Token inválido.")
	}
	profile, exists, err := h.service.WithdrawPartnerConsent(c.UserContext(), user.ID)
	if err != nil {
		return handleError(err)
	}
	return c.JSON(toResponse(profile, exists))
}

func (h *Handler) Delete(c *fiber.Ctx) error {
	user, ok := appauth.CurrentUser(c)
	if !ok {
		return apierror.Unauthorized("Token inválido.")
	}
	if err := h.service.Delete(c.UserContext(), user.ID); err != nil {
		return handleError(err)
	}
	return c.SendStatus(fiber.StatusNoContent)
}

// ParseCV reads the multipart field "file" into memory, returns a draft and keeps nothing.
func (h *Handler) ParseCV(c *fiber.Ctx) error {
	user, ok := appauth.CurrentUser(c)
	if !ok {
		return apierror.Unauthorized("Token inválido.")
	}
	header, err := c.FormFile("file")
	if err != nil {
		return apierror.Validation("Envia o CV no campo \"file\".", nil)
	}
	if header.Size > MaxCVBytes {
		return handleError(ErrFileTooLarge)
	}
	file, err := header.Open()
	if err != nil {
		return apierror.Validation("Não foi possível ler o ficheiro.", nil)
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, MaxCVBytes+1))
	if err != nil {
		return apierror.Validation("Não foi possível ler o ficheiro.", nil)
	}
	draft, err := h.service.ParseCV(c.UserContext(), user.ID, data)
	if err != nil {
		return handleError(err)
	}
	return c.JSON(fiber.Map{"data": draft})
}

func validateInput(input UpdateInput) *validation.Errors {
	errs := validation.New()
	for field, value := range map[string]string{
		"location":     input.Location,
		"degree_level": input.DegreeLevel,
		"institution":  input.Institution,
		"course":       input.Course,
	} {
		errs.MaxLength(field, value, maxShortText, fmt.Sprintf("Máximo de %d caracteres.", maxShortText))
	}
	errs.MaxLength("summary", input.Summary, maxSummary, fmt.Sprintf("Máximo de %d caracteres.", maxSummary))
	if input.CountryCode != "" && !countryCodePattern.MatchString(input.CountryCode) {
		errs.Add("country_code", "invalid_format", "Usa um código de país ISO de 2 letras (ex.: MZ).")
	}
	if input.GraduationYear != nil {
		errs.IntRange("graduation_year", strconv.Itoa(*input.GraduationYear), minGraduationYear, maxGraduationYear, "Ano de conclusão inválido.")
	}
	for field, list := range map[string][]string{"areas": input.Areas, "skills": input.Skills, "languages": input.Languages} {
		if len(list) > maxListItems {
			errs.Add(field, "too_many_items", fmt.Sprintf("Máximo de %d itens.", maxListItems))
		}
		for i, item := range list {
			errs.MaxLength(fmt.Sprintf("%s[%d]", field, i), item, maxListItemLength, fmt.Sprintf("Máximo de %d caracteres.", maxListItemLength))
		}
	}
	if len(input.Experience) > maxExperience {
		errs.Add("experience", "too_many_items", fmt.Sprintf("Máximo de %d experiências.", maxExperience))
	}
	for i, item := range input.Experience {
		prefix := fmt.Sprintf("experience[%d].", i)
		errs.MaxLength(prefix+"title", item.Title, maxShortText, fmt.Sprintf("Máximo de %d caracteres.", maxShortText))
		errs.MaxLength(prefix+"organization", item.Organization, maxShortText, fmt.Sprintf("Máximo de %d caracteres.", maxShortText))
		errs.MaxLength(prefix+"start", item.Start, 20, "Máximo de 20 caracteres.")
		errs.MaxLength(prefix+"end", item.End, 20, "Máximo de 20 caracteres.")
		errs.MaxLength(prefix+"description", item.Description, maxExperienceText, fmt.Sprintf("Máximo de %d caracteres.", maxExperienceText))
	}
	return errs
}

func handleError(err error) error {
	switch {
	case errors.Is(err, ErrInvalidUser):
		return apierror.Unauthorized("Token inválido.")
	case errors.Is(err, ErrConsentRequired):
		return apierror.New(fiber.StatusForbidden, "CONSENT_REQUIRED", "Dá o teu consentimento antes de usar as recomendações.", nil)
	case errors.Is(err, ErrConsentVersion):
		return apierror.New(fiber.StatusConflict, "CONSENT_VERSION_MISMATCH", "O texto do consentimento mudou. Lê a versão actual e tenta novamente.", map[string]any{"current_version": CurrentConsentVersion})
	case errors.Is(err, ErrFileTooLarge):
		return apierror.New(fiber.StatusRequestEntityTooLarge, "FILE_TOO_LARGE", "O CV pode ter no máximo 5 MB.", nil)
	case errors.Is(err, ErrNotPDF):
		return apierror.New(fiber.StatusBadRequest, "INVALID_FILE", "O CV tem de ser um ficheiro PDF.", nil)
	case errors.Is(err, ErrTooManyPages):
		return apierror.New(fiber.StatusBadRequest, "TOO_MANY_PAGES", "O CV pode ter no máximo 10 páginas.", nil)
	case errors.Is(err, ErrParseUnavailable):
		return apierror.New(fiber.StatusServiceUnavailable, "CV_PARSE_UNAVAILABLE", "A leitura automática do CV ainda não está disponível. Preenche o perfil manualmente.", nil)
	case errors.Is(err, ErrParseFailed):
		return apierror.New(fiber.StatusBadGateway, "CV_PARSE_FAILED", "Não foi possível ler o CV. Preenche o perfil manualmente.", nil)
	}
	return err
}
