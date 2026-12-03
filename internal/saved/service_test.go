package saved

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	appauth "github.com/rnrnshn/oportunidades-api/internal/auth"
	"github.com/rnrnshn/oportunidades-api/pkg/apierror"
	"github.com/rnrnshn/oportunidades-api/pkg/db/queries"
)

type mockRepository struct {
	published bool
	saved     []queries.SaveOpportunityParams
	unsaved   []queries.UnsaveOpportunityParams
	rows      []queries.ListSavedItemsRow
	listArgs  queries.ListSavedItemsParams
	total     int64
	ids       []pgtype.UUID
	external  []pgtype.UUID
	active    bool
	savedExt  []queries.SaveExternalVacancyParams
}

func (m *mockRepository) IsPublishedOpportunity(context.Context, pgtype.UUID) (bool, error) {
	return m.published, nil
}
func (m *mockRepository) SaveOpportunity(_ context.Context, p queries.SaveOpportunityParams) error {
	m.saved = append(m.saved, p)
	return nil
}
func (m *mockRepository) UnsaveOpportunity(_ context.Context, p queries.UnsaveOpportunityParams) error {
	m.unsaved = append(m.unsaved, p)
	return nil
}
func (m *mockRepository) ListSavedItems(_ context.Context, p queries.ListSavedItemsParams) ([]queries.ListSavedItemsRow, error) {
	m.listArgs = p
	return m.rows, nil
}
func (m *mockRepository) CountSavedItems(context.Context, pgtype.UUID) (int64, error) {
	return m.total, nil
}
func (m *mockRepository) IsActiveExternalVacancy(context.Context, pgtype.UUID) (bool, error) {
	return m.active, nil
}
func (m *mockRepository) SaveExternalVacancy(_ context.Context, p queries.SaveExternalVacancyParams) error {
	m.savedExt = append(m.savedExt, p)
	return nil
}
func (m *mockRepository) UnsaveExternalVacancy(context.Context, queries.UnsaveExternalVacancyParams) error {
	return nil
}
func (m *mockRepository) ListSavedExternalVacancyIDs(context.Context, pgtype.UUID) ([]pgtype.UUID, error) {
	return m.external, nil
}
func (m *mockRepository) ListSavedOpportunityIDs(context.Context, pgtype.UUID) ([]pgtype.UUID, error) {
	return m.ids, nil
}

func pgID(id uuid.UUID) pgtype.UUID { return pgtype.UUID{Bytes: id, Valid: true} }

func TestSavePublishedOpportunity(t *testing.T) {
	repo := &mockRepository{published: true}
	userID, oppID := uuid.New(), uuid.New()

	if err := NewService(repo).Save(context.Background(), userID.String(), oppID.String()); err != nil {
		t.Fatalf("save returned error: %v", err)
	}
	if len(repo.saved) != 1 || repo.saved[0].UserID != pgID(userID) || repo.saved[0].OpportunityID != pgID(oppID) {
		t.Fatalf("unexpected save calls: %+v", repo.saved)
	}
}

func TestSaveRejectsUnpublishedOrInvalid(t *testing.T) {
	repo := &mockRepository{published: false}
	service := NewService(repo)

	if err := service.Save(context.Background(), uuid.NewString(), uuid.NewString()); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected not found for unpublished, got %v", err)
	}
	if err := service.Save(context.Background(), uuid.NewString(), "not-a-uuid"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected not found for invalid id, got %v", err)
	}
	if len(repo.saved) != 0 {
		t.Fatal("nothing should have been saved")
	}
}

func TestListMapsBothKindsAndClampsPagination(t *testing.T) {
	oppID, extID := uuid.New(), uuid.New()
	repo := &mockRepository{
		rows: []queries.ListSavedItemsRow{
			{Kind: "opportunity", ID: pgID(oppID), Slug: "bolsa", Title: "Bolsa", Type: "bolsa", Status: "active"},
			{Kind: "external", ID: pgID(extID), Title: "Analista", Type: "emprego", Url: "https://njobs.co.mz/vaga/a/", Status: "expired"},
		},
		total: 2,
	}

	result, err := NewService(repo).List(context.Background(), uuid.NewString(), 0, 500)
	if err != nil {
		t.Fatalf("list returned error: %v", err)
	}
	if len(result.Data) != 2 || result.Data[0].ID != oppID.String() || result.Data[0].Slug != "bolsa" || result.Data[1].Kind != "external" || result.Data[1].URL == "" || result.Data[1].Status != "expired" {
		t.Fatalf("unexpected data: %+v", result.Data)
	}
	if repo.listArgs.RowLimit != maxPerPage || repo.listArgs.RowOffset != 0 || result.Meta.Page != 1 || result.Meta.TotalPages != 1 {
		t.Fatalf("unexpected pagination: args=%+v meta=%+v", repo.listArgs, result.Meta)
	}
}

func TestIDs(t *testing.T) {
	a, b, e := uuid.New(), uuid.New(), uuid.New()
	result, err := NewService(&mockRepository{ids: []pgtype.UUID{pgID(a), pgID(b)}, external: []pgtype.UUID{pgID(e)}}).IDs(context.Background(), uuid.NewString())
	if err != nil {
		t.Fatalf("ids returned error: %v", err)
	}
	if len(result.Data) != 2 || result.Data[0] != a.String() || result.Data[1] != b.String() || len(result.External) != 1 || result.External[0] != e.String() {
		t.Fatalf("unexpected ids: %+v", result.Data)
	}
}

func TestHandlerSaveStatusCodes(t *testing.T) {
	cases := map[string]struct {
		published bool
		want      int
	}{
		"published":   {true, http.StatusNoContent},
		"unpublished": {false, http.StatusNotFound},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			handler := NewHandler(NewService(&mockRepository{published: tc.published}))
			app := fiber.New(fiber.Config{ErrorHandler: apierror.Handler})
			app.Put("/saved/:opportunityId", func(c *fiber.Ctx) error {
				c.Locals("auth_user", appauth.AuthenticatedUser{ID: uuid.NewString(), Role: "user"})
				return handler.Save(c)
			})
			res, err := app.Test(httptest.NewRequest(http.MethodPut, "/saved/"+uuid.NewString(), nil))
			if err != nil {
				t.Fatalf("request failed: %v", err)
			}
			if res.StatusCode != tc.want {
				t.Fatalf("expected %d, got %d", tc.want, res.StatusCode)
			}
		})
	}
}

func TestSaveExternalRequiresActiveVacancy(t *testing.T) {
	cases := map[string]struct {
		active bool
		id     string
		want   int
	}{
		"active":   {true, uuid.NewString(), http.StatusNoContent},
		"inactive": {false, uuid.NewString(), http.StatusNotFound},
		"bad id":   {true, "not-a-uuid", http.StatusNotFound},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			repo := &mockRepository{active: tc.active}
			handler := NewHandler(NewService(repo))
			app := fiber.New(fiber.Config{ErrorHandler: apierror.Handler})
			app.Put("/saved/external/:vacancyId", func(c *fiber.Ctx) error {
				c.Locals("auth_user", appauth.AuthenticatedUser{ID: uuid.NewString(), Role: "user"})
				return handler.SaveExternal(c)
			})
			res, err := app.Test(httptest.NewRequest(http.MethodPut, "/saved/external/"+tc.id, nil))
			if err != nil {
				t.Fatalf("request failed: %v", err)
			}
			if res.StatusCode != tc.want {
				t.Fatalf("expected %d, got %d", tc.want, res.StatusCode)
			}
			if tc.want == http.StatusNoContent && len(repo.savedExt) != 1 {
				t.Fatal("vacancy not saved")
			}
		})
	}
}
