package profile

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/rnrnshn/oportunidades-api/pkg/db"
	"github.com/rnrnshn/oportunidades-api/pkg/llm"
)

// TestPostgresRepository runs only when TEST_DATABASE_URL points to a migrated, disposable database.
func TestPostgresRepository(t *testing.T) {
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

	userID := uuid.New()
	mustExec(t, pool, `INSERT INTO users (id, email, password_hash, name) VALUES ($1, $2, 'x', 'Test')`, userID, userID.String()+"@test.local")
	opportunityID := uuid.New()
	mustExec(t, pool, `INSERT INTO opportunities (id, slug, title, type, entity_name, description, country) VALUES ($1, $2, 'Dev', 'emprego', 'Empresa', 'd', 'Moçambique')`, opportunityID, opportunityID.String())

	service := NewService(NewPostgresRepository(pool), NewLLMParser(llm.Unconfigured{}))
	user := userID.String()

	if _, err := service.GiveConsent(ctx, user, CurrentConsentVersion); err != nil {
		t.Fatalf("give consent: %v", err)
	}
	input := baseInput()
	input.MatchingEnabled, input.NotifyEmail = true, true
	saved, err := service.Update(ctx, user, input)
	if err != nil {
		t.Fatalf("update: %v", err)
	}
	if saved.MatchDueAt == nil || saved.NotifyEmailEnabledAt == nil || saved.MatchRequestSeq != 1 {
		t.Fatalf("saved = %+v", saved)
	}

	// A planned digest that includes one match.
	var matchID uuid.UUID
	if err := pool.QueryRow(ctx, `INSERT INTO matches (user_id, opportunity_id, score, reason, item_hash, profile_version, digest_date) VALUES ($1, $2, 80, 'r', 'h', 1, CURRENT_DATE) RETURNING id`, userID, opportunityID).Scan(&matchID); err != nil {
		t.Fatal(err)
	}
	mustExec(t, pool, `INSERT INTO digest_deliveries (user_id, digest_date, match_ids, subject, html, text, idempotency_key) VALUES ($1, CURRENT_DATE, ARRAY[$2::uuid], 's', 'h', 't', $3)`, userID, matchID, "match-digest/"+user)

	input.NotifyEmail = false
	if _, err := service.Update(ctx, user, input); err != nil {
		t.Fatalf("email off: %v", err)
	}
	var digestStatus string
	var digestDate *time.Time
	_ = pool.QueryRow(ctx, `SELECT status FROM digest_deliveries WHERE user_id = $1`, userID).Scan(&digestStatus)
	_ = pool.QueryRow(ctx, `SELECT digest_date FROM matches WHERE id = $1`, matchID).Scan(&digestDate)
	if digestStatus != "cancelled" || digestDate != nil {
		t.Fatalf("after email off: digest %q, match digest_date %v", digestStatus, digestDate)
	}

	withdrawn, exists, err := service.WithdrawConsent(ctx, user)
	if err != nil || !exists || withdrawn.HasConsent() || withdrawn.MatchingEnabled || withdrawn.MatchDueAt != nil {
		t.Fatalf("withdraw: exists=%v err=%v profile=%+v", exists, err, withdrawn)
	}
	if _, err := service.Update(ctx, user, input); err != ErrConsentRequired {
		t.Fatalf("re-enable after withdrawal: err = %v", err)
	}

	// Partner consent is separate: giving and withdrawing it leaves the recommendations consent alone.
	if p, err := service.GivePartnerConsent(ctx, user, CurrentPartnerConsentVersion); err != nil || p.PartnerConsentAt == nil {
		t.Fatalf("give partner consent: %+v %v", p, err)
	}
	if p, _, err := service.WithdrawPartnerConsent(ctx, user); err != nil || p.PartnerConsentAt != nil {
		t.Fatalf("withdraw partner consent: %+v %v", p, err)
	}
	var partnerEvents int
	_ = pool.QueryRow(ctx, `SELECT COUNT(*) FROM consent_events WHERE user_id = $1 AND purpose = 'partner_discovery'`, userID).Scan(&partnerEvents)
	if partnerEvents != 2 {
		t.Fatalf("partner consent events = %d, want 2", partnerEvents)
	}
	mustExec(t, pool, `INSERT INTO company_matches (user_id, company_key, display_name, score, reason, profile_version) VALUES ($1, 'bci', 'BCI', 70, 'r', 1)`, userID)

	if err := service.Delete(ctx, user); err != nil {
		t.Fatalf("delete: %v", err)
	}
	var profiles, matches, digests, companies int
	_ = pool.QueryRow(ctx, `SELECT (SELECT COUNT(*) FROM student_profiles WHERE user_id = $1), (SELECT COUNT(*) FROM matches WHERE user_id = $1), (SELECT COUNT(*) FROM digest_deliveries WHERE user_id = $1), (SELECT COUNT(*) FROM company_matches WHERE user_id = $1)`, userID).Scan(&profiles, &matches, &digests, &companies)
	if profiles+matches+digests+companies != 0 {
		t.Fatalf("after delete: profiles %d matches %d digests %d companies %d", profiles, matches, digests, companies)
	}
	var events []string
	rows, _ := pool.Query(ctx, `SELECT action FROM consent_events WHERE user_id = $1 AND purpose = 'recommendations' ORDER BY created_at, action`, userID)
	for rows.Next() {
		var action string
		_ = rows.Scan(&action)
		events = append(events, action)
	}
	rows.Close()
	if len(events) != 3 {
		t.Fatalf("consent events = %v, want given, withdrawn, deleted", events)
	}
}

func mustExec(t *testing.T, pool *pgxpool.Pool, sql string, args ...any) {
	t.Helper()
	if _, err := pool.Exec(context.Background(), sql, args...); err != nil {
		t.Fatalf("exec %q: %v", sql, err)
	}
}
