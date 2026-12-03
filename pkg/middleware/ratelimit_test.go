package middleware

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"

	"github.com/rnrnshn/oportunidades-api/pkg/apierror"
)

func TestRateLimitPerIPAndPath(t *testing.T) {
	app := fiber.New(fiber.Config{ErrorHandler: apierror.Handler, ProxyHeader: "CF-Connecting-IP"})
	limit := RateLimit(2, time.Minute)
	ok := func(c *fiber.Ctx) error { return c.SendStatus(fiber.StatusOK) }
	app.Post("/login", limit, ok)
	app.Post("/register", limit, ok)

	send := func(path, ip string) *http.Response {
		req := httptest.NewRequest(http.MethodPost, path, nil)
		req.Header.Set("CF-Connecting-IP", ip)
		res, err := app.Test(req)
		if err != nil {
			t.Fatalf("request failed: %v", err)
		}
		return res
	}

	for i := 0; i < 2; i++ {
		if res := send("/login", "1.1.1.1"); res.StatusCode != http.StatusOK {
			t.Fatalf("request %d: expected 200, got %d", i+1, res.StatusCode)
		}
	}

	res := send("/login", "1.1.1.1")
	if res.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("expected 429, got %d", res.StatusCode)
	}
	var body apierror.Response
	if err := json.NewDecoder(res.Body).Decode(&body); err != nil {
		t.Fatalf("decode body: %v", err)
	}
	if body.Error.Code != "RATE_LIMITED" {
		t.Fatalf("expected RATE_LIMITED, got %+v", body)
	}

	if res := send("/login", "2.2.2.2"); res.StatusCode != http.StatusOK {
		t.Fatalf("other IP: expected 200, got %d", res.StatusCode)
	}
	if res := send("/register", "1.1.1.1"); res.StatusCode != http.StatusOK {
		t.Fatalf("other path: expected 200, got %d", res.StatusCode)
	}
}

func TestRateLimitByCustomKey(t *testing.T) {
	app := fiber.New(fiber.Config{ErrorHandler: apierror.Handler})
	limit := RateLimitBy(1, time.Minute, func(c *fiber.Ctx) string { return c.Get("X-User") })
	app.Post("/parse", limit, func(c *fiber.Ctx) error { return c.SendStatus(fiber.StatusOK) })

	send := func(user string) int {
		req := httptest.NewRequest(http.MethodPost, "/parse", nil)
		req.Header.Set("X-User", user)
		res, err := app.Test(req)
		if err != nil {
			t.Fatalf("request failed: %v", err)
		}
		return res.StatusCode
	}

	if got := send("a"); got != http.StatusOK {
		t.Fatalf("first request for a: got %d", got)
	}
	if got := send("a"); got != http.StatusTooManyRequests {
		t.Fatalf("second request for a: got %d, want 429", got)
	}
	if got := send("b"); got != http.StatusOK {
		t.Fatalf("first request for b: got %d", got)
	}
}

func TestRateLimitBySkipsFailedRequests(t *testing.T) {
	app := fiber.New(fiber.Config{ErrorHandler: apierror.Handler})
	fail := true
	app.Post("/refresh", RateLimitBy(1, time.Minute, func(*fiber.Ctx) string { return "u" }), WriteErrors, func(c *fiber.Ctx) error {
		if fail {
			return apierror.Forbidden("no consent")
		}
		return c.SendStatus(fiber.StatusOK)
	})
	send := func() int {
		res, err := app.Test(httptest.NewRequest(http.MethodPost, "/refresh", nil))
		if err != nil {
			t.Fatal(err)
		}
		return res.StatusCode
	}
	if got := send(); got != http.StatusForbidden {
		t.Fatalf("failed request: %d", got)
	}
	fail = false
	if got := send(); got != http.StatusOK {
		t.Fatalf("after a failed request the allowance must remain: %d", got)
	}
	if got := send(); got != http.StatusTooManyRequests {
		t.Fatalf("second success: %d, want 429", got)
	}
}
