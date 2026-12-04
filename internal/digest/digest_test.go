package digest

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/rs/zerolog"

	"github.com/rnrnshn/oportunidades-api/internal/worker"
	"github.com/rnrnshn/oportunidades-api/pkg/db/queries"
	"github.com/rnrnshn/oportunidades-api/pkg/email"
)

type fakeStore struct {
	recipients []Recipient
	matches    []queries.ListDigestMatchesRow
	planned    []PlannedDigest
	claims     []Claimed
	results    []Result
	expired    int
}

func (s *fakeStore) CountDue(context.Context) (int64, error) { return 0, nil }
func (s *fakeStore) Recipients(context.Context, time.Time, int) ([]Recipient, error) {
	return s.recipients, nil
}
func (s *fakeStore) DigestMatches(context.Context, uuid.UUID, int) ([]queries.ListDigestMatchesRow, error) {
	return s.matches, nil
}
func (s *fakeStore) Plan(_ context.Context, d PlannedDigest) (bool, error) {
	s.planned = append(s.planned, d)
	return true, nil
}
func (s *fakeStore) ExpireStale(context.Context) (int64, error) { s.expired++; return 0, nil }
func (s *fakeStore) ProcessNext(_ context.Context, send func(Claimed) Result) (bool, error) {
	if len(s.claims) == 0 {
		return false, nil
	}
	c := s.claims[0]
	s.claims = s.claims[1:]
	s.results = append(s.results, send(c))
	return true, nil
}
func (s *fakeStore) Cleanup(context.Context) error { return nil }

type fakeSender struct {
	errs []error
	keys []string
}

func (f *fakeSender) SendStored(_ context.Context, _ string, _ email.StoredEmail, key, unsubscribeURL string) (string, error) {
	f.keys = append(f.keys, key)
	if !strings.Contains(unsubscribeURL, "/v1/email/unsubscribe?token=") {
		return "", errors.New("missing unsubscribe url")
	}
	if len(f.errs) > 0 {
		err := f.errs[0]
		f.errs = f.errs[1:]
		if err != nil {
			return "", err
		}
	}
	return "email_1", nil
}

func testConfig() Config {
	return Config{MinScore: 60, AppPublicURL: "https://oportunidades.social/", APIPublicURL: "https://api.oportunidades.social", UnsubscribeSecret: "s", Log: zerolog.Nop()}
}

func TestPlanRendersOnceWithStableKey(t *testing.T) {
	userID := uuid.New()
	store := &fakeStore{
		recipients: []Recipient{{UserID: userID, Name: "Ana Mucavele"}},
		matches: []queries.ListDigestMatchesRow{
			{ID: pgtype.UUID{Bytes: uuid.New(), Valid: true}, Title: "Contabilista", Reason: "r", OpportunitySlug: pgtype.Text{String: "contabilista", Valid: true}},
			{ID: pgtype.UUID{Bytes: uuid.New(), Valid: true}, Title: "Analista", Reason: "r", ExternalUrl: pgtype.Text{String: "https://njobs.co.mz/vaga/a/", Valid: true}},
		},
	}
	service := NewService(store, &fakeSender{}, testConfig())
	day := time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC)

	if err := service.Plan(worker.WithDryRun(context.Background()), day); err != nil || len(store.planned) != 0 {
		t.Fatalf("dry run planned %d: %v", len(store.planned), err)
	}
	if err := service.Plan(context.Background(), day); err != nil {
		t.Fatal(err)
	}
	d := store.planned[0]
	if d.IdempotencyKey != "match-digest/"+userID.String()+"/2026-12-04" || len(d.MatchIDs) != 2 {
		t.Fatalf("planned = %+v", d)
	}
	for _, want := range []string{"Olá Ana,", "https://oportunidades.social/oportunidades/contabilista", "https://njobs.co.mz/vaga/a/", "https://oportunidades.social/recomendacoes", "unsubscribe?token="} {
		if !strings.Contains(d.Message.HTML, want) {
			t.Errorf("digest missing %q", want)
		}
	}
}

func TestSendLoopMapsOutcomes(t *testing.T) {
	store := &fakeStore{claims: []Claimed{
		{UserID: uuid.New(), CanSend: true, IdempotencyKey: "k1"},
		{UserID: uuid.New(), CanSend: true, IdempotencyKey: "k2"},
		{UserID: uuid.New(), CanSend: true, IdempotencyKey: "k3"},
		{UserID: uuid.New(), CanSend: false, IdempotencyKey: "k4"},
	}}
	sender := &fakeSender{errs: []error{
		nil,
		&email.SendError{Status: 500, Retryable: true},
		&email.SendError{Status: 409, Code: "invalid_idempotent_request"},
	}}
	if err := NewService(store, sender, testConfig()).SendLoop(context.Background()); err != nil {
		t.Fatal(err)
	}
	statuses := []string{}
	for _, r := range store.results {
		statuses = append(statuses, r.Status)
	}
	if strings.Join(statuses, ",") != "sent,retry,failed,cancelled" || store.results[0].ResendID != "email_1" {
		t.Fatalf("results = %+v", store.results)
	}
	if strings.Join(sender.keys, ",") != "k1,k2,k3" || store.expired != 1 {
		t.Fatalf("keys %v expired %d (the cancelled digest must not be sent)", sender.keys, store.expired)
	}

	idle := &fakeStore{claims: []Claimed{{CanSend: true}}}
	_ = NewService(idle, nil, testConfig()).SendLoop(context.Background())
	if len(idle.claims) != 1 {
		t.Fatal("claimed a digest without an email sender")
	}
}

type fakeUnsubscriber struct{ users []uuid.UUID }

func (f *fakeUnsubscriber) Unsubscribe(_ context.Context, id uuid.UUID) error {
	f.users = append(f.users, id)
	return nil
}

func TestUnsubscribeHandler(t *testing.T) {
	unsub := &fakeUnsubscriber{}
	handler := NewUnsubscribeHandler(unsub, "secret", "https://oportunidades.social")
	app := fiber.New()
	app.Get("/unsubscribe", handler.Page)
	app.Post("/unsubscribe", handler.OneClick)
	userID := uuid.New()
	token := email.UnsubscribeToken("secret", userID.String())

	for _, tc := range []struct {
		method, token string
		want          int
	}{
		{http.MethodGet, "forged.token", http.StatusBadRequest},
		{http.MethodGet, token, http.StatusOK},
		{http.MethodPost, token, http.StatusOK},
		{http.MethodPost, email.UnsubscribeToken("other", userID.String()), http.StatusBadRequest},
	} {
		res, err := app.Test(httptest.NewRequest(tc.method, "/unsubscribe?token="+tc.token, nil))
		if err != nil || res.StatusCode != tc.want {
			t.Fatalf("%s %s: status %d err %v, want %d", tc.method, tc.token, res.StatusCode, err, tc.want)
		}
	}
	if len(unsub.users) != 2 || unsub.users[0] != userID {
		t.Fatalf("unsubscribed = %v", unsub.users)
	}
}
