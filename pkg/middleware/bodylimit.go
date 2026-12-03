package middleware

import (
	"github.com/gofiber/fiber/v2"

	"github.com/rnrnshn/oportunidades-api/pkg/apierror"
)

// BodyLimit rejects request bodies larger than max bytes, except on the listed
// paths. The app-wide fiber.Config.BodyLimit must be at least as large as the
// biggest exempt route allows.
func BodyLimit(max int, exemptPaths ...string) fiber.Handler {
	exempt := make(map[string]bool, len(exemptPaths))
	for _, path := range exemptPaths {
		exempt[path] = true
	}
	return func(c *fiber.Ctx) error {
		if exempt[c.Path()] {
			return c.Next()
		}
		if c.Request().Header.ContentLength() > max || len(c.Body()) > max {
			return apierror.New(fiber.StatusRequestEntityTooLarge, "PAYLOAD_TOO_LARGE", "O pedido é demasiado grande.", nil)
		}
		return c.Next()
	}
}
