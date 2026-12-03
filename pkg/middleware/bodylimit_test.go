package middleware

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gofiber/fiber/v2"

	"github.com/rnrnshn/oportunidades-api/pkg/apierror"
)

func TestBodyLimitExemptsOnlyListedPaths(t *testing.T) {
	app := fiber.New(fiber.Config{ErrorHandler: apierror.Handler, BodyLimit: 1024})
	app.Use(BodyLimit(10, "/upload"))
	ok := func(c *fiber.Ctx) error { return c.SendStatus(fiber.StatusOK) }
	app.Post("/upload", ok)
	app.Post("/other", ok)

	send := func(path string, size int) int {
		res, err := app.Test(httptest.NewRequest(http.MethodPost, path, bytes.NewReader(make([]byte, size))))
		if err != nil {
			t.Fatalf("request failed: %v", err)
		}
		return res.StatusCode
	}

	if got := send("/other", 10); got != http.StatusOK {
		t.Fatalf("body at the limit: got %d, want 200", got)
	}
	if got := send("/other", 11); got != http.StatusRequestEntityTooLarge {
		t.Fatalf("body over the limit: got %d, want 413", got)
	}
	if got := send("/upload", 500); got != http.StatusOK {
		t.Fatalf("exempt path: got %d, want 200", got)
	}
}
