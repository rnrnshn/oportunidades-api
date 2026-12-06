package events

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/google/uuid"

	appauth "github.com/rnrnshn/oportunidades-api/internal/auth"
	"github.com/rnrnshn/oportunidades-api/pkg/apierror"
)

type recorded struct {
	user    uuid.UUID
	name    string
	subject *Subject
}

type memoryRecorder struct{ events []recorded }

func (m *memoryRecorder) Record(_ context.Context, userID uuid.UUID, name string, subject *Subject) {
	m.events = append(m.events, recorded{userID, name, subject})
}

func TestTrackAllowsOnlyClientEvents(t *testing.T) {
	rec := &memoryRecorder{}
	user := uuid.New()
	app := fiber.New(fiber.Config{ErrorHandler: apierror.Handler})
	app.Use(func(c *fiber.Ctx) error {
		c.Locals("auth_user", appauth.AuthenticatedUser{ID: user.String(), Role: "user"})
		return c.Next()
	})
	app.Post("/events", NewHandler(rec, nil).Track)
	vacancy := uuid.New()

	cases := map[string]struct {
		body string
		want int
	}{
		"apply click":           {`{"name":"apply_clicked","subject_type":"external","subject_id":"` + vacancy.String() + `"}`, http.StatusNoContent},
		"opened company":        {`{"name":"result_opened","subject_type":"company","subject_id":"` + vacancy.String() + `"}`, http.StatusNoContent},
		"server-only event":     {`{"name":"signed_up","subject_type":"external","subject_id":"` + vacancy.String() + `"}`, http.StatusBadRequest},
		"unknown subject type":  {`{"name":"apply_clicked","subject_type":"user","subject_id":"` + vacancy.String() + `"}`, http.StatusBadRequest},
		"subject id not a uuid": {`{"name":"apply_clicked","subject_type":"external","subject_id":"x"}`, http.StatusBadRequest},
	}
	for name, tc := range cases {
		req := httptest.NewRequest(http.MethodPost, "/events", strings.NewReader(tc.body))
		req.Header.Set("Content-Type", "application/json")
		resp, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode != tc.want {
			t.Errorf("%s: status %d, want %d", name, resp.StatusCode, tc.want)
		}
	}
	if len(rec.events) != 2 || rec.events[0].user != user || rec.events[0].name != ApplyClicked || rec.events[0].subject.ID != vacancy {
		t.Fatalf("recorded %+v, want the two client events only", rec.events)
	}
}

func TestRecordWithoutRecorder(t *testing.T) {
	Record(nil, context.Background(), uuid.New(), SignedUp, nil) // must not panic
}
