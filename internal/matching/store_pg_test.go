package matching

import (
	"context"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/rnrnshn/oportunidades-api/internal/profile"
	"github.com/rnrnshn/oportunidades-api/pkg/db"
	"github.com/rnrnshn/oportunidades-api/pkg/db/queries"
)

// TestPostgresStore runs only when TEST_DATABASE_URL points to a migrated, disposable database.
func TestPostgresStore(t *testing.T) {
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
	store := NewPostgresStore(pool)
	q := queries.New(pool)
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("exec %q: %v", sql, err)
		}
	}
	mustExec(t, pool, `DELETE FROM matches; DELETE FROM notifications; DELETE FROM student_profiles`)

	userID := uuid.New()
	exec(`INSERT INTO users (id, email, password_hash, name) VALUES ($1, $2, 'x', 'Ana')`, userID, userID.String()+"@t.local")
	exec(`INSERT INTO student_profiles (user_id, country_code, course, consent_at, consent_version, matching_enabled) VALUES ($1, 'MZ', 'Economia', NOW(), 'v', TRUE)`, userID)
	oppID, extID := uuid.New(), uuid.New()
	exec(`INSERT INTO opportunities (id, slug, title, type, entity_name, description, country, is_active, verified) VALUES ($1, $2, 'Contabilista', 'emprego', 'BCI', 'd', 'Moçambique', TRUE, TRUE)`, oppID, oppID.String())
	exec(`INSERT INTO opportunities (id, slug, title, type, entity_name, description, country, is_active, verified) VALUES ($1, $2, 'Bolsa', 'bolsa', 'X', 'd', 'Moçambique', TRUE, TRUE)`, uuid.New(), uuid.NewString())
	exec(`INSERT INTO job_sources (key, name, base_url, allowed_hosts) VALUES ('njobs', 'nJOBS', 'https://njobs.co.mz', '{njobs.co.mz}') ON CONFLICT DO NOTHING`)
	exec(`INSERT INTO external_vacancies (id, source_key, url, title, description, country_code, content_hash) VALUES ($1, 'njobs', $2, 'Analista', 'd', 'MZ', 'hash-1')`, extID, "https://njobs.co.mz/vaga/"+extID.String())

	if n, _ := store.Enqueue(ctx); n != 1 {
		t.Fatalf("enqueue = %d, want 1", n)
	}
	if n, _ := store.Enqueue(ctx); n != 0 {
		t.Fatalf("second enqueue = %d, want 0 (already queued)", n)
	}

	claimAndWrite := func(scores map[uuid.UUID]int16, beforeWrite func()) (Outcome, Claim) {
		t.Helper()
		claim, ok, err := store.Claim(ctx)
		if err != nil || !ok {
			t.Fatalf("claim: ok=%v err=%v", ok, err)
		}
		candidates, err := store.Candidates(ctx, claim)
		if err != nil {
			t.Fatal(err)
		}
		var results []Result
		for _, c := range candidates {
			if score, ok := scores[c.ID]; ok {
				results = append(results, Result{Candidate: c, Score: score, Reason: "r"})
			}
		}
		if beforeWrite != nil {
			beforeWrite()
		}
		day := time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC)
		// InAppNotify covers the notice path; on-site searches pass false (no notices in release 1).
		outcome, err := store.Write(ctx, WriteInput{Claim: claim, Results: results, MinScore: 60, BatchDate: day, DayStart: day, InAppNotify: true})
		if err != nil {
			t.Fatal(err)
		}
		return outcome, claim
	}
	scoreOf := func(id uuid.UUID) int16 {
		var s int16
		_ = pool.QueryRow(ctx, `SELECT score FROM matches WHERE user_id = $1 AND (opportunity_id = $2 OR external_vacancy_id = $2)`, userID, id).Scan(&s)
		return s
	}
	due := func() bool {
		var d *time.Time
		_ = pool.QueryRow(ctx, `SELECT match_due_at FROM student_profiles WHERE user_id = $1`, userID).Scan(&d)
		return d != nil
	}

	// Normal run: catalogue job via country_names, external job; the scholarship is not a candidate.
	outcome, _ := claimAndWrite(map[uuid.UUID]int16{oppID: 80, extID: 40}, nil)
	if outcome != OutcomeWritten || scoreOf(oppID) != 80 || scoreOf(extID) != 40 || due() {
		t.Fatalf("normal: outcome %s scores %d/%d due %v", outcome, scoreOf(oppID), scoreOf(extID), due())
	}
	visible, _ := q.ListUserMatches(ctx, queries.ListUserMatchesParams{UserID: pgUUID(userID), MinScore: 60, MaxScore: 100, Statuses: []string{"new", "seen"}, RowLimit: 10})
	var body string
	_ = pool.QueryRow(ctx, `SELECT body FROM notifications WHERE user_id = $1 AND dedupe_key = 'matches:2026-12-04'`, userID).Scan(&body)
	if len(visible) != 1 || visible[0].Title != "Contabilista" || body == "" {
		t.Fatalf("visible %d, notification %q", len(visible), body)
	}
	// The external job scored 40: a close match (40–59), listed apart from the visible ones.
	closeRows, _ := q.ListUserMatches(ctx, queries.ListUserMatchesParams{UserID: pgUUID(userID), MinScore: 40, MaxScore: 59, Statuses: []string{"new", "seen"}, RowLimit: 10})
	if len(closeRows) != 1 || uuid.UUID(closeRows[0].ExternalVacancyID.Bytes) != extID {
		t.Fatalf("close matches = %d, want the 40-point external job", len(closeRows))
	}

	// A refresh during the call is not erased.
	_, _ = q.RequestMatchRefresh(ctx, pgUUID(userID))
	outcome, _ = claimAndWrite(nil, func() { _, _ = q.RequestMatchRefresh(ctx, pgUUID(userID)) })
	if outcome != OutcomeWritten || !due() {
		t.Fatalf("refresh during call: outcome %s due %v", outcome, due())
	}

	// A profile edit during the call discards results and keeps the student queued.
	outcome, _ = claimAndWrite(map[uuid.UUID]int16{oppID: 99}, func() {
		exec(`UPDATE student_profiles SET profile_version = profile_version + 1, match_request_seq = match_request_seq + 1, match_due_at = NOW() WHERE user_id = $1`, userID)
	})
	if outcome != OutcomeStale || scoreOf(oppID) != 80 || !due() {
		t.Fatalf("edit during call: outcome %s score %d due %v", outcome, scoreOf(oppID), due())
	}

	// A dismissed match is never updated.
	exec(`UPDATE matches SET status = 'dismissed' WHERE user_id = $1 AND opportunity_id = $2`, userID, oppID)
	claim, _, _ := store.Claim(ctx)
	cands, _ := store.Candidates(ctx, claim)
	for _, c := range cands {
		if c.ID == oppID {
			t.Fatal("dismissed item returned as a candidate")
		}
	}
	_ = store.Release(ctx, claim, false)
	exec(`UPDATE student_profiles SET match_due_at = NOW() WHERE user_id = $1`, userID)

	// Withdrawal during the call: nothing written.
	outcome, _ = claimAndWrite(map[uuid.UUID]int16{extID: 95}, func() {
		exec(`UPDATE student_profiles SET consent_at = NULL, consent_version = NULL, matching_enabled = FALSE, match_due_at = NULL, match_request_seq = match_request_seq + 1 WHERE user_id = $1`, userID)
	})
	if outcome != OutcomeIneligible || scoreOf(extID) != 40 {
		t.Fatalf("withdraw during call: outcome %s score %d", outcome, scoreOf(extID))
	}

	// Profile deleted during the call.
	exec(`UPDATE student_profiles SET consent_at = NOW(), consent_version = 'v', matching_enabled = TRUE, match_due_at = NOW() WHERE user_id = $1`, userID)
	outcome, _ = claimAndWrite(map[uuid.UUID]int16{extID: 95}, func() { exec(`DELETE FROM student_profiles WHERE user_id = $1`, userID) })
	if outcome != OutcomeGone {
		t.Fatalf("delete during call: outcome %s", outcome)
	}

	// Two workers never claim the same student.
	exec(`INSERT INTO student_profiles (user_id, country_code, consent_at, consent_version, matching_enabled, match_due_at) VALUES ($1, 'MZ', NOW(), 'v', TRUE, NOW())`, userID)
	var wg sync.WaitGroup
	var mu sync.Mutex
	claimed := 0
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, ok, _ := store.Claim(ctx); ok {
				mu.Lock()
				claimed++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if claimed != 1 {
		t.Fatalf("concurrent claims succeeded %d times, want 1", claimed)
	}
}

func mustExec(t *testing.T, pool *pgxpool.Pool, sql string) {
	t.Helper()
	if _, err := pool.Exec(context.Background(), sql); err != nil {
		t.Fatal(err)
	}
}

// TestReserveSearchConcurrent checks the quota holds under parallel requests. Needs TEST_DATABASE_URL.
func TestReserveSearchConcurrent(t *testing.T) {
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
	store := NewPostgresStore(pool)
	userID := uuid.New()
	mustExec(t, pool, `INSERT INTO users (id, email, password_hash, name) VALUES ('`+userID.String()+`', '`+userID.String()+`@t.local', 'x', 'Quota')`)
	mustExec(t, pool, `INSERT INTO student_profiles (user_id) VALUES ('`+userID.String()+`')`)
	day := time.Date(2026, 12, 6, 0, 0, 0, 0, time.UTC)

	var mu sync.Mutex
	granted := 0
	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ok, err := store.ReserveSearch(ctx, userID, day)
			if err != nil {
				t.Error(err)
				return
			}
			if ok {
				mu.Lock()
				granted++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if granted != 3 {
		t.Fatalf("granted %d of 10 parallel reservations, want 3", granted)
	}
	if err := store.RefundSearch(ctx, userID, day); err != nil {
		t.Fatal(err)
	}
	if ok, _ := store.ReserveSearch(ctx, userID, day); !ok {
		t.Fatal("a refunded search must be available again")
	}
	if ok, _ := store.ReserveSearch(ctx, userID, day); ok {
		t.Fatal("quota must be full again after using the refunded search")
	}
	if ok, _ := store.ReserveSearch(ctx, userID, day.AddDate(0, 0, 1)); !ok {
		t.Fatal("a new day must reset the quota")
	}
	if err := store.RefundSearch(ctx, userID, day); err != nil { // yesterday: must not change today's count
		t.Fatal(err)
	}
	var used int16
	if err := pool.QueryRow(ctx, `SELECT searches_used FROM student_profiles WHERE user_id = $1`, userID).Scan(&used); err != nil || used != 1 {
		t.Fatalf("used = %d (%v), want 1: a refund for an old day must not touch today", used, err)
	}
}

// TestCompanyMatchesPostgres covers company keys, candidates, the write check, dismissal and listing.
// Needs TEST_DATABASE_URL.
func TestCompanyMatchesPostgres(t *testing.T) {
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
	store := NewPostgresStore(pool)
	q := queries.New(pool)

	for name, want := range map[string]string{
		"Banco Comercial e de Investimentos, S.A.":  "banco comercial e de investimentos",
		"BANCO COMERCIAL E DE INVESTIMENTOS SA":     "banco comercial e de investimentos",
		"Construções Moçambique, Lda.":              "construcoes mocambique",
		"PRI - Precision Recruitment International": "pri precision recruitment international",
		"ProX Consultoria e Serviços, Lda.":         "prox consultoria e servicos",
		"  ":                                        "",
	} {
		var key *string
		if err := pool.QueryRow(ctx, `SELECT company_key_of($1)`, name).Scan(&key); err != nil {
			t.Fatal(err)
		}
		if got := ""; key != nil {
			got = *key
			if got != want {
				t.Errorf("company_key_of(%q) = %q, want %q", name, got, want)
			}
		} else if want != "" {
			t.Errorf("company_key_of(%q) = NULL, want %q", name, want)
		}
	}

	userID := uuid.New()
	mustExec(t, pool, `INSERT INTO users (id, email, password_hash, name) VALUES ('`+userID.String()+`', '`+userID.String()+`@t.local', 'x', 'Empresas')`)
	mustExec(t, pool, `INSERT INTO student_profiles (user_id, areas, profile_version) VALUES ('`+userID.String()+`', '{"Economia, Gestão e Finanças"}', 1)`)
	mustExec(t, pool, `INSERT INTO job_sources (key, name, base_url, allowed_hosts) VALUES ('cotest', 'Teste', 'https://example.test', '{example.test}') ON CONFLICT DO NOTHING`)
	// Other packages' database tests share this database; leave no vacancies behind.
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM company_matches WHERE user_id = $1`, userID)
		_, _ = pool.Exec(context.Background(), `DELETE FROM matches WHERE user_id = $1`, userID)
		_, _ = pool.Exec(context.Background(), `DELETE FROM external_vacancies WHERE source_key = 'cotest'`)
	})
	vacancy := func(company, area string, age time.Duration, status string) uuid.UUID {
		t.Helper()
		id := uuid.New()
		if _, err := pool.Exec(ctx, `INSERT INTO external_vacancies (id, source_key, url, title, company, area, description, content_hash, status, first_seen_at, last_seen_at)
			VALUES ($1, 'cotest', $2, 'Vaga', $3, $4, 'd', $2, $5, NOW() - $6::interval, NOW() - $6::interval)`, id, "https://example.test/"+id.String(), company, area, status, age.String()); err != nil {
			t.Fatal(err)
		}
		return id
	}
	econ := "Economia, Gestão e Finanças"
	bciOpen := vacancy("BCI, S.A.", econ, 24*time.Hour, "active")
	vacancy("BCI SA", econ, 48*time.Hour, "expired")
	vacancy("Clínica Exemplo", "Saúde e Medicina", 24*time.Hour, "active") // other area
	vacancy("Antiga Lda", econ, 120*24*time.Hour, "active")                // too old
	shownID := vacancy("Já Mostrada", econ, 24*time.Hour, "active")        // already shown as a vacancy match
	mustExec(t, pool, `INSERT INTO matches (user_id, external_vacancy_id, score, reason, item_hash, profile_version) VALUES ('`+userID.String()+`', '`+shownID.String()+`', 80, 'r', 'h', 1)`)

	claim := Claim{UserID: userID, ProfileVersion: 1, Profile: profileFields(econ)}
	since := time.Now().Add(-companyWindow)
	candidates, err := store.CompanyCandidates(ctx, claim, 60, since)
	if err != nil {
		t.Fatal(err)
	}
	if len(candidates) != 1 || candidates[0].Key != "bci" || candidates[0].VacancyCount != 2 || len(candidates[0].OpenVacancyIDs) != 1 || candidates[0].OpenVacancyIDs[0] != bciOpen {
		t.Fatalf("candidates = %+v, want only BCI with 2 vacancies and 1 open", candidates)
	}

	stale := claim
	stale.ProfileVersion = 9
	if n, _ := store.WriteCompanies(ctx, stale, []CompanyResult{{Candidate: candidates[0], Score: 75, Reason: "r"}}); n != 0 {
		t.Fatalf("stale profile wrote %d company matches, want 0", n)
	}
	if n, err := store.WriteCompanies(ctx, claim, []CompanyResult{{Candidate: candidates[0], Score: 75, Reason: "Tem publicado vagas na sua área."}}); err != nil || n != 1 {
		t.Fatalf("write: n=%d err=%v", n, err)
	}
	listed, err := q.ListUserCompanyMatches(ctx, queries.ListUserCompanyMatchesParams{UserID: pgUUID(userID), MinScore: 60, MaxScore: 100, Statuses: []string{"new", "seen"}, RowLimit: 20})
	if err != nil || len(listed) != 1 || listed[0].DisplayName == "" {
		t.Fatalf("listed = %+v err %v", listed, err)
	}
	open, _ := q.ListOpenCompanyVacancies(ctx, []string{"bci"})
	if len(open) != 1 || uuid.UUID(open[0].ID.Bytes) != bciOpen {
		t.Fatalf("open vacancies = %+v", open)
	}

	if _, err := q.UpdateCompanyMatchStatus(ctx, queries.UpdateCompanyMatchStatusParams{ID: listed[0].ID, UserID: pgUUID(userID), Status: "dismissed"}); err != nil {
		t.Fatal(err)
	}
	if again, _ := store.CompanyCandidates(ctx, claim, 60, since); len(again) != 0 {
		t.Fatalf("a dismissed company must not come back within 90 days: %+v", again)
	}
	mustExec(t, pool, `UPDATE company_matches SET dismissed_at = NOW() - INTERVAL '91 days' WHERE user_id = '`+userID.String()+`'`)
	back, _ := store.CompanyCandidates(ctx, claim, 60, since)
	if len(back) != 1 {
		t.Fatalf("after 90 days the company must be a candidate again: %+v", back)
	}
	if _, err := store.WriteCompanies(ctx, claim, []CompanyResult{{Candidate: back[0], Score: 70, Reason: "r"}}); err != nil {
		t.Fatal(err)
	}
	var status string
	if err := pool.QueryRow(ctx, `SELECT status FROM company_matches WHERE user_id = $1`, userID).Scan(&status); err != nil || status != "new" {
		t.Fatalf("status after re-ranking = %q (%v), want new", status, err)
	}

	mustExec(t, pool, `UPDATE external_vacancies SET last_seen_at = NOW() - INTERVAL '100 days' WHERE company_key = 'bci'`)
	if gone, _ := q.ListUserCompanyMatches(ctx, queries.ListUserCompanyMatchesParams{UserID: pgUUID(userID), MinScore: 60, MaxScore: 100, Statuses: []string{"new", "seen"}, RowLimit: 20}); len(gone) != 0 {
		t.Fatalf("a company with no vacancy seen in 90 days must be hidden: %+v", gone)
	}
}

func profileFields(area string) profile.Fields {
	return profile.Fields{Areas: []string{area}}
}

// TestPartnerVacanciesPostgres checks that cms_partner vacancies are flagged in candidates and matches.
func TestPartnerVacanciesPostgres(t *testing.T) {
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
	store := NewPostgresStore(pool)
	q := queries.New(pool)

	student, partner, admin := uuid.New(), uuid.New(), uuid.New()
	for id, role := range map[uuid.UUID]string{student: "user", partner: "cms_partner", admin: "admin"} {
		mustExec(t, pool, `INSERT INTO users (id, email, password_hash, name, role) VALUES ('`+id.String()+`', '`+id.String()+`@t.local', 'x', 'U', '`+role+`')`)
	}
	mustExec(t, pool, `INSERT INTO student_profiles (user_id, country_code, profile_version) VALUES ('`+student.String()+`', 'MZ', 1)`)
	partnerJob, adminJob := uuid.New(), uuid.New()
	for id, by := range map[uuid.UUID]uuid.UUID{partnerJob: partner, adminJob: admin} {
		mustExec(t, pool, `INSERT INTO opportunities (id, slug, title, type, entity_name, description, country, is_active, verified, published_by)
			VALUES ('`+id.String()+`', '`+id.String()+`', 'Contabilista', 'emprego', 'X', 'd', 'Moçambique', TRUE, TRUE, '`+by.String()+`')`)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM matches WHERE user_id = $1`, student)
		_, _ = pool.Exec(context.Background(), `DELETE FROM opportunities WHERE id = ANY($1)`, []uuid.UUID{partnerJob, adminJob})
	})

	candidates, err := store.Candidates(ctx, Claim{UserID: student, Profile: profile.Fields{CountryCode: "MZ"}})
	if err != nil {
		t.Fatal(err)
	}
	flags := map[uuid.UUID]bool{}
	for _, c := range candidates {
		flags[c.ID] = c.Partner
	}
	if !flags[partnerJob] || flags[adminJob] {
		t.Fatalf("partner flags = %v, want only the cms_partner vacancy", flags)
	}

	for _, id := range []uuid.UUID{partnerJob, adminJob} {
		mustExec(t, pool, `INSERT INTO matches (user_id, opportunity_id, score, reason, item_hash, profile_version) VALUES ('`+student.String()+`', '`+id.String()+`', 70, 'r', 'h', 1)`)
	}
	rows, err := q.ListUserMatches(ctx, queries.ListUserMatchesParams{UserID: pgUUID(student), MinScore: 60, MaxScore: 100, Statuses: []string{"new"}, RowLimit: 10})
	if err != nil || len(rows) != 2 {
		t.Fatalf("rows %d err %v", len(rows), err)
	}
	for _, row := range rows {
		if want := uuid.UUID(row.OpportunityID.Bytes) == partnerJob; row.Partner != want {
			t.Fatalf("match %v partner = %v, want %v", row.OpportunityID, row.Partner, want)
		}
	}
}
