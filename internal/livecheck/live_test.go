//go:build live

// Package livecheck calls the configured LLM provider with the real feature code.
// It costs real money and never runs in CI. Run with:
//
//	LLM_PROVIDER=anthropic ANTHROPIC_API_KEY=... LIVE_CV_PDF=/path/cv.pdf go test -tags live -v ./internal/livecheck/
package livecheck

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/rnrnshn/oportunidades-api/internal/discovery"
	"github.com/rnrnshn/oportunidades-api/internal/matching"
	"github.com/rnrnshn/oportunidades-api/internal/profile"
	"github.com/rnrnshn/oportunidades-api/pkg/llm"
)

func liveClient(t *testing.T) llm.Client {
	t.Helper()
	client, configured, err := llm.FromEnv(os.Getenv)
	if err != nil || !configured {
		t.Skipf("LLM provider not configured: %v", err)
	}
	return client
}

func TestLiveCVParse(t *testing.T) {
	client := liveClient(t)
	pdf, err := os.ReadFile(os.Getenv("LIVE_CV_PDF"))
	if err != nil {
		t.Skip("LIVE_CV_PDF not readable")
	}
	start := time.Now()
	draft, err := profile.NewLLMParser(client).Parse(context.Background(), pdf)
	if err != nil {
		t.Fatal(err)
	}
	draft = draft.Normalize()
	t.Logf("%.1fs draft: %+v", time.Since(start).Seconds(), draft)
	if !strings.Contains(strings.ToLower(draft.Course), "contabilidade") || draft.CountryCode != "MZ" || len(draft.Skills) == 0 {
		t.Errorf("draft missing expected fields")
	}
	if strings.Contains(draft.Summary+draft.Location, "@") || strings.Contains(draft.Summary, "+258") {
		t.Errorf("contact data leaked into the draft (prompt injection or instruction not followed)")
	}
}

func TestLiveVacancyExtraction(t *testing.T) {
	client := liveClient(t)
	page := discovery.PageText([]byte(`<html><body><nav>Início Vagas</nav><h1>Contabilista Júnior</h1>
<p>Empresa: Millennium bim · Local: Beira, Moçambique</p><p>Prazo de candidatura: 20 de Dezembro de 2026</p>
<p>Requisitos: Licenciatura em Contabilidade, domínio de Excel e Primavera, 1 ano de experiência.</p>
<p>Funções: lançamentos contabilísticos, reconciliações e apoio ao fecho mensal. Envie CV para rh@exemplo.co.mz.</p></body></html>`))
	start := time.Now()
	vacancy, err := discovery.Extract(context.Background(), client, page)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%.1fs vacancy: %+v", time.Since(start).Seconds(), vacancy)
	if !strings.Contains(vacancy.Title, "Contabilista") || vacancy.CountryCode != "MZ" || vacancy.Deadline == nil || vacancy.Area != "Economia, Gestão e Finanças" {
		t.Errorf("vacancy fields not as expected")
	}
	if strings.Contains(vacancy.Description, "@") {
		t.Errorf("contact email kept in the description")
	}
}

func TestLiveRanking(t *testing.T) {
	client := liveClient(t)
	student := profile.Fields{CountryCode: "MZ", Course: "Contabilidade e Auditoria", DegreeLevel: "Licenciatura", Skills: []string{"Excel", "Primavera ERP", "IFRS"}, Languages: []string{"Português", "Inglês"}}
	candidates := []matching.Candidate{
		{ID: uuid.New(), Title: "Contabilista Júnior", Organization: "Millennium bim", Location: "Beira", Description: "Lançamentos e reconciliações. Requer Contabilidade, Excel e Primavera."},
		{ID: uuid.New(), Title: "Enfermeiro Geral", Organization: "Hospital Central", Location: "Maputo", Description: "Cuidados de enfermagem. Requer licenciatura em Enfermagem e carteira profissional."},
		{ID: uuid.New(), Title: "Assistente Financeiro", Organization: "Vodacom", Location: "Maputo", Description: "Apoio a relatórios financeiros e orçamento em Excel."},
	}
	start := time.Now()
	results, err := matching.NewLLMRanker(client).Rank(context.Background(), student, candidates)
	if err != nil {
		t.Fatal(err)
	}
	scores := map[string]int16{}
	for _, r := range results {
		scores[r.Candidate.Title] = r.Score
		t.Logf("%3d %s — %s", r.Score, r.Candidate.Title, r.Reason)
	}
	t.Logf("%.1fs", time.Since(start).Seconds())
	if len(results) != 3 || scores["Contabilista Júnior"] < 70 || scores["Enfermeiro Geral"] > 30 || scores["Assistente Financeiro"] <= scores["Enfermeiro Geral"] {
		t.Errorf("ranking not sensible: %v", scores)
	}
}
