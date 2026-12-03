package middleware

import (
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/gofiber/fiber/v2/middleware/limiter"

	"github.com/rnrnshn/oportunidades-api/pkg/apierror"
)

func RateLimit(max int, window time.Duration) fiber.Handler {
	return newLimiter(max, window, func(c *fiber.Ctx) string { return c.IP() }, false)
}

// RateLimitBy limits per key and path, for example per signed-in user instead of per IP.
// Failed requests (status 4xx/5xx) do not count, so a refused request does not use up the
// allowance. Put WriteErrors right after it so the status is known when the limiter checks it.
func RateLimitBy(max int, window time.Duration, key func(c *fiber.Ctx) string) fiber.Handler {
	return newLimiter(max, window, key, true)
}

func newLimiter(max int, window time.Duration, key func(c *fiber.Ctx) string, skipFailed bool) fiber.Handler {
	return limiter.New(limiter.Config{
		Max:                max,
		Expiration:         window,
		SkipFailedRequests: skipFailed,
		KeyGenerator: func(c *fiber.Ctx) string {
			return key(c) + "|" + c.Path()
		},
		LimitReached: func(c *fiber.Ctx) error {
			return apierror.New(fiber.StatusTooManyRequests, "RATE_LIMITED", "Demasiadas tentativas. Tenta novamente dentro de alguns minutos.", nil)
		},
	})
}

// WriteErrors turns a handler error into its response immediately, so middleware
// before it (such as RateLimitBy) sees the final status code.
func WriteErrors(c *fiber.Ctx) error {
	if err := c.Next(); err != nil {
		return c.App().ErrorHandler(c, err)
	}
	return nil
}
