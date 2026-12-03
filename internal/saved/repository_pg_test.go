package saved

import (
	"context"
	"os"
	"testing"

	"github.com/google/uuid"

	"github.com/rnrnshn/oportunidades-api/pkg/db"
	"github.com/rnrnshn/oportunidades-api/pkg/db/queries"
)

// TestPostgresSavedItems runs only when TEST_DATABASE_URL points to a migrated, disposable database.
func TestPostgresSavedItems(t *testing.T) {
	databaseURL := os.Getenv("TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	pool, err := db.Connect(ctx, databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("exec %q: %v", sql, err)
		}
	}
	userID, oppID, activeID, expiredID, hiddenID := uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New()
	exec(`INSERT INTO users (id, email, password_hash, name) VALUES ($1, $2, 'x', 'T')`, userID, userID.String()+"@t.local")
	exec(`INSERT INTO opportunities (id, slug, title, type, entity_name, description, country, is_active, verified) VALUES ($1, $2, 'Bolsa X', 'bolsa', 'Fundação', 'd', 'Moçambique', TRUE, TRUE)`, oppID, oppID.String())
	exec(`INSERT INTO job_sources (key, name, base_url, allowed_hosts) VALUES ('njobs', 'nJOBS', 'https://njobs.co.mz', '{njobs.co.mz}') ON CONFLICT DO NOTHING`)
	for _, v := range []struct {
		id     uuid.UUID
		status string
	}{{activeID, "active"}, {expiredID, "expired"}, {hiddenID, "hidden"}} {
		exec(`INSERT INTO external_vacancies (id, source_key, url, title, description, country_code, status, content_hash) VALUES ($1, 'njobs', $2, 'Vaga', 'd', 'MZ', $3, 'h')`, v.id, "https://njobs.co.mz/vaga/"+v.id.String(), v.status)
	}

	service := NewService(queries.New(pool))
	user := userID.String()
	if err := service.Save(ctx, user, oppID.String()); err != nil {
		t.Fatal(err)
	}
	if err := service.SaveExternal(ctx, user, activeID.String()); err != nil {
		t.Fatal(err)
	}
	if err := service.SaveExternal(ctx, user, expiredID.String()); err != ErrNotFound {
		t.Fatalf("saving an expired vacancy: %v", err)
	}
	// Saved while active, then expired or hidden by an editor.
	exec(`INSERT INTO saved_external_vacancies (user_id, external_vacancy_id) VALUES ($1, $2), ($1, $3)`, userID, expiredID, hiddenID)

	result, err := service.List(ctx, user, 1, 10)
	if err != nil {
		t.Fatal(err)
	}
	if result.Meta.Total != 3 || len(result.Data) != 3 {
		t.Fatalf("total %d items %d, want 3 (hidden left out)", result.Meta.Total, len(result.Data))
	}
	kinds := map[string]int{}
	for _, item := range result.Data {
		kinds[item.Kind]++
		if item.Kind == "external" && (item.URL == "" || item.Country != "Moçambique" || item.Type != "emprego") {
			t.Fatalf("external item = %+v", item)
		}
	}
	if kinds["opportunity"] != 1 || kinds["external"] != 2 {
		t.Fatalf("kinds = %v", kinds)
	}
	ids, _ := service.IDs(ctx, user)
	if len(ids.Data) != 1 || len(ids.External) != 2 {
		t.Fatalf("ids = %+v", ids)
	}
	if err := service.UnsaveExternal(ctx, user, activeID.String()); err != nil {
		t.Fatal(err)
	}
	if result, _ = service.List(ctx, user, 1, 10); result.Meta.Total != 2 {
		t.Fatalf("after unsave total = %d", result.Meta.Total)
	}
}
