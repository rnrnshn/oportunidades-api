package profile

import (
	"bytes"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/google/uuid"

	appauth "github.com/rnrnshn/oportunidades-api/internal/auth"
	"github.com/rnrnshn/oportunidades-api/pkg/apierror"
	"github.com/rnrnshn/oportunidades-api/pkg/llm"
)

func newTestApp(service *Service, userID string) *fiber.App {
	handler := NewHandler(service)
	app := fiber.New(fiber.Config{ErrorHandler: apierror.Handler, BodyLimit: 6 * 1024 * 1024})
	app.Use(func(c *fiber.Ctx) error {
		c.Locals("auth_user", appauth.AuthenticatedUser{ID: userID, Role: "user"})
		return c.Next()
	})
	app.Get("/profile", handler.Get)
	app.Put("/profile", handler.Update)
	app.Delete("/profile", handler.Delete)
	app.Post("/profile/consent", handler.GiveConsent)
	app.Delete("/profile/consent", handler.WithdrawConsent)
	app.Post("/profile/cv/parse", handler.ParseCV)
	return app
}

func doJSON(t *testing.T, app *fiber.App, method, path, body string) (int, map[string]any) {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set(fiber.HeaderContentType, fiber.MIMEApplicationJSON)
	return send(t, app, req)
}

func send(t *testing.T, app *fiber.App, req *http.Request) (int, map[string]any) {
	t.Helper()
	res, err := app.Test(req, -1)
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}
	raw, _ := io.ReadAll(res.Body)
	payload := map[string]any{}
	_ = json.Unmarshal(raw, &payload)
	return res.StatusCode, payload
}

func errorCode(payload map[string]any) string {
	if e, ok := payload["error"].(map[string]any); ok {
		code, _ := e["code"].(string)
		return code
	}
	return ""
}

func uploadRequest(t *testing.T, data []byte) *http.Request {
	t.Helper()
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	part, err := writer.CreateFormFile("file", "cv.pdf")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = part.Write(data)
	_ = writer.Close()
	req := httptest.NewRequest(http.MethodPost, "/profile/cv/parse", &body)
	req.Header.Set(fiber.HeaderContentType, writer.FormDataContentType())
	return req
}

func TestHandlerGetReturnsDefaultsForNewStudent(t *testing.T) {
	app := newTestApp(newTestService(newMemoryRepository(), llm.Unconfigured{}), uuid.NewString())

	status, payload := doJSON(t, app, http.MethodGet, "/profile", "")
	data, _ := payload["data"].(map[string]any)
	if status != http.StatusOK || data["exists"] != false {
		t.Fatalf("status %d payload %v", status, payload)
	}
	if skills, ok := data["skills"].([]any); !ok || len(skills) != 0 {
		t.Fatalf("skills = %v, want []", data["skills"])
	}
	consent, _ := data["consent"].(map[string]any)
	if consent["given"] != false || consent["current_version"] != CurrentConsentVersion {
		t.Fatalf("consent = %v", consent)
	}
}

func TestHandlerConsentFlowAndMatchingToggle(t *testing.T) {
	app := newTestApp(newTestService(newMemoryRepository(), llm.Unconfigured{}), uuid.NewString())

	if status, payload := doJSON(t, app, http.MethodPut, "/profile", `{"course":"Direito","matching_enabled":true}`); status != http.StatusForbidden || errorCode(payload) != "CONSENT_REQUIRED" {
		t.Fatalf("enable without consent: %d %v", status, payload)
	}
	if status, payload := doJSON(t, app, http.MethodPost, "/profile/consent", `{"version":"old"}`); status != http.StatusConflict || errorCode(payload) != "CONSENT_VERSION_MISMATCH" {
		t.Fatalf("old consent version: %d %v", status, payload)
	}
	if status, _ := doJSON(t, app, http.MethodPost, "/profile/consent", `{"version":"`+CurrentConsentVersion+`"}`); status != http.StatusOK {
		t.Fatalf("give consent: %d", status)
	}
	status, payload := doJSON(t, app, http.MethodPut, "/profile", `{"course":"Direito","matching_enabled":true}`)
	data, _ := payload["data"].(map[string]any)
	if status != http.StatusOK || data["matching_enabled"] != true || data["match_pending"] != true {
		t.Fatalf("enable with consent: %d %v", status, payload)
	}

	status, payload = doJSON(t, app, http.MethodDelete, "/profile/consent", "")
	data, _ = payload["data"].(map[string]any)
	if status != http.StatusOK || data["matching_enabled"] != false {
		t.Fatalf("withdraw: %d %v", status, payload)
	}
	if status, payload := send(t, app, uploadRequest(t, samplePDF(1))); status != http.StatusForbidden || errorCode(payload) != "CONSENT_REQUIRED" {
		t.Fatalf("parse after withdrawal: %d %v", status, payload)
	}
}

func TestHandlerValidatesProfile(t *testing.T) {
	app := newTestApp(newTestService(newMemoryRepository(), llm.Unconfigured{}), uuid.NewString())

	status, payload := doJSON(t, app, http.MethodPut, "/profile", `{"country_code":"Mozambique","graduation_year":1800,"skills":["`+strings.Repeat("a", 81)+`"]}`)
	if status != http.StatusBadRequest || errorCode(payload) != "VALIDATION_ERROR" {
		t.Fatalf("status %d payload %v", status, payload)
	}
	fields := payload["error"].(map[string]any)["details"].(map[string]any)["fields"].([]any)
	if len(fields) != 3 {
		t.Fatalf("field errors = %v, want 3", fields)
	}
}

func TestHandlerParseCV(t *testing.T) {
	userID := uuid.NewString()
	service := newTestService(newMemoryRepository(), llm.Unconfigured{})
	app := newTestApp(service, userID)
	doJSON(t, app, http.MethodPost, "/profile/consent", `{"version":"`+CurrentConsentVersion+`"}`)

	if status, payload := send(t, app, uploadRequest(t, []byte("not a pdf"))); status != http.StatusBadRequest || errorCode(payload) != "INVALID_FILE" {
		t.Fatalf("not a pdf: %d %v", status, payload)
	}
	if status, payload := send(t, app, uploadRequest(t, append([]byte("%PDF-1.7"), make([]byte, MaxCVBytes)...))); status != http.StatusRequestEntityTooLarge || errorCode(payload) != "FILE_TOO_LARGE" {
		t.Fatalf("too large: %d %v", status, payload)
	}
	if status, payload := send(t, app, uploadRequest(t, samplePDF(1))); status != http.StatusServiceUnavailable || errorCode(payload) != "CV_PARSE_UNAVAILABLE" {
		t.Fatalf("unconfigured parser: %d %v", status, payload)
	}
	req := httptest.NewRequest(http.MethodPost, "/profile/cv/parse", nil)
	if status, _ := send(t, app, req); status != http.StatusBadRequest {
		t.Fatalf("missing file: %d", status)
	}
}

func TestHandlerDelete(t *testing.T) {
	app := newTestApp(newTestService(newMemoryRepository(), llm.Unconfigured{}), uuid.NewString())

	if status, _ := doJSON(t, app, http.MethodDelete, "/profile", ""); status != http.StatusNoContent {
		t.Fatalf("delete: %d", status)
	}
}
