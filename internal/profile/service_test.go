package profile

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/rnrnshn/oportunidades-api/internal/events"
	"github.com/rnrnshn/oportunidades-api/pkg/llm"
	"github.com/rnrnshn/oportunidades-api/pkg/llm/llmtest"
)

// memoryRepository mirrors the Postgres repository's transactional behavior.
type memoryRepository struct {
	profiles        map[uuid.UUID]Profile
	cancelledDigest int
	events          []string
	deleted         []uuid.UUID
}

func newMemoryRepository() *memoryRepository {
	return &memoryRepository{profiles: map[uuid.UUID]Profile{}}
}

func (r *memoryRepository) Get(_ context.Context, userID uuid.UUID) (Profile, bool, error) {
	profile, ok := r.profiles[userID]
	if !ok {
		return Profile{ProfileVersion: 1}, false, nil
	}
	return profile, true, nil
}

func (r *memoryRepository) Update(ctx context.Context, userID uuid.UUID, apply UpdateFunc) (Profile, error) {
	current, exists, _ := r.Get(ctx, userID)
	next, cancel, err := apply(current, exists)
	if err != nil {
		return Profile{}, err
	}
	if cancel {
		r.cancelledDigest++
	}
	r.profiles[userID] = next
	return next, nil
}

func (r *memoryRepository) GiveConsent(_ context.Context, userID uuid.UUID, version string) (Profile, error) {
	profile, ok := r.profiles[userID]
	if !ok {
		profile = Profile{ProfileVersion: 1}
	}
	now := time.Now()
	profile.ConsentAt, profile.ConsentVersion = &now, version
	r.profiles[userID] = profile
	r.events = append(r.events, "given")
	return profile, nil
}

func (r *memoryRepository) WithdrawConsent(_ context.Context, userID uuid.UUID) (Profile, bool, error) {
	profile, ok := r.profiles[userID]
	if !ok {
		return Profile{}, false, nil
	}
	profile.ConsentAt, profile.ConsentVersion = nil, ""
	profile.MatchingEnabled, profile.MatchDueAt = false, nil
	profile.MatchRequestSeq++
	r.profiles[userID] = profile
	r.cancelledDigest++
	r.events = append(r.events, "withdrawn")
	return profile, true, nil
}

func (r *memoryRepository) Delete(_ context.Context, userID uuid.UUID) error {
	delete(r.profiles, userID)
	r.deleted = append(r.deleted, userID)
	r.events = append(r.events, "deleted")
	return nil
}

func (r *memoryRepository) GivePartnerConsent(_ context.Context, userID uuid.UUID, version string) (Profile, error) {
	profile, ok := r.profiles[userID]
	if !ok {
		profile = Profile{ProfileVersion: 1}
	}
	now := time.Now()
	profile.PartnerConsentAt, profile.PartnerConsentVersion = &now, version
	r.profiles[userID] = profile
	r.events = append(r.events, "partner given")
	return profile, nil
}

func (r *memoryRepository) WithdrawPartnerConsent(_ context.Context, userID uuid.UUID) (Profile, bool, error) {
	profile, ok := r.profiles[userID]
	if !ok {
		return Profile{}, false, nil
	}
	profile.PartnerConsentAt, profile.PartnerConsentVersion = nil, ""
	r.profiles[userID] = profile
	r.events = append(r.events, "partner withdrawn")
	return profile, true, nil
}

var fixedNow = time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC)

func newTestService(repo Repository, client llm.Client) *Service {
	service := NewService(repo, NewLLMParser(client))
	service.now = func() time.Time { return fixedNow }
	return service
}

func consentedUser(t *testing.T, service *Service) string {
	t.Helper()
	userID := uuid.NewString()
	if _, err := service.GiveConsent(context.Background(), userID, CurrentConsentVersion); err != nil {
		t.Fatal(err)
	}
	return userID
}

func baseInput() UpdateInput {
	year := 2025
	return UpdateInput{Fields: Fields{
		Location: "Maputo", CountryCode: "MZ", Course: "Engenharia Informática", GraduationYear: &year,
		Skills: []string{"Go", "SQL"}, Languages: []string{"Português"},
	}}
}

func TestUpdateRequiresConsentToEnableMatching(t *testing.T) {
	service := newTestService(newMemoryRepository(), &llmtest.Fake{})
	input := baseInput()
	input.MatchingEnabled = true

	if _, err := service.Update(context.Background(), uuid.NewString(), input); !errors.Is(err, ErrConsentRequired) {
		t.Fatalf("err = %v, want ErrConsentRequired", err)
	}
}

func TestUpdateWithoutConsentStillSavesFields(t *testing.T) {
	service := newTestService(newMemoryRepository(), &llmtest.Fake{})

	profile, err := service.Update(context.Background(), uuid.NewString(), baseInput())
	if err != nil {
		t.Fatal(err)
	}
	if profile.Course != "Engenharia Informática" || profile.MatchDueAt != nil || profile.ProfileVersion != 1 {
		t.Fatalf("profile = %+v", profile)
	}
}

func TestEnablingMatchingQueuesStudent(t *testing.T) {
	service := newTestService(newMemoryRepository(), &llmtest.Fake{})
	userID := consentedUser(t, service)
	input := baseInput()
	input.MatchingEnabled = true

	profile, err := service.Update(context.Background(), userID, input)
	if err != nil {
		t.Fatal(err)
	}
	if profile.MatchDueAt == nil || !profile.MatchDueAt.Equal(fixedNow) || profile.MatchRequestSeq != 1 {
		t.Fatalf("queue state = due %v seq %d", profile.MatchDueAt, profile.MatchRequestSeq)
	}
}

func TestMatchingFieldChangeIncrementsVersionAndRequeues(t *testing.T) {
	repo := newMemoryRepository()
	service := newTestService(repo, &llmtest.Fake{})
	userID := consentedUser(t, service)
	input := baseInput()
	input.MatchingEnabled = true
	first, _ := service.Update(context.Background(), userID, input)

	// Same fields with extra whitespace and a duplicate skill normalize to no change.
	same := baseInput()
	same.MatchingEnabled = true
	same.Location = "  Maputo "
	same.Skills = []string{"Go", "go", "SQL"}
	unchanged, err := service.Update(context.Background(), userID, same)
	if err != nil {
		t.Fatal(err)
	}
	if unchanged.ProfileVersion != first.ProfileVersion || unchanged.MatchRequestSeq != first.MatchRequestSeq {
		t.Fatalf("no-op save changed version %d→%d or seq %d→%d", first.ProfileVersion, unchanged.ProfileVersion, first.MatchRequestSeq, unchanged.MatchRequestSeq)
	}

	changed := baseInput()
	changed.MatchingEnabled = true
	changed.Skills = []string{"Go", "SQL", "Docker"}
	updated, err := service.Update(context.Background(), userID, changed)
	if err != nil {
		t.Fatal(err)
	}
	if updated.ProfileVersion != first.ProfileVersion+1 || updated.MatchRequestSeq != first.MatchRequestSeq+1 || updated.MatchDueAt == nil {
		t.Fatalf("after change: version %d seq %d due %v", updated.ProfileVersion, updated.MatchRequestSeq, updated.MatchDueAt)
	}
}

func TestSettingsChangeDoesNotIncrementVersion(t *testing.T) {
	service := newTestService(newMemoryRepository(), &llmtest.Fake{})
	userID := consentedUser(t, service)
	input := baseInput()
	first, _ := service.Update(context.Background(), userID, input)
	input.NotifyEmail = true

	updated, err := service.Update(context.Background(), userID, input)
	if err != nil {
		t.Fatal(err)
	}
	if updated.ProfileVersion != first.ProfileVersion {
		t.Fatalf("version changed on a settings-only save: %d→%d", first.ProfileVersion, updated.ProfileVersion)
	}
	if updated.NotifyEmailEnabledAt == nil || !updated.NotifyEmailEnabledAt.Equal(fixedNow) {
		t.Fatalf("notify_email_enabled_at = %v, want %v", updated.NotifyEmailEnabledAt, fixedNow)
	}
}

func TestTurningOffMatchingOrEmailCancelsDigests(t *testing.T) {
	repo := newMemoryRepository()
	service := newTestService(repo, &llmtest.Fake{})
	userID := consentedUser(t, service)
	input := baseInput()
	input.MatchingEnabled, input.NotifyEmail = true, true
	on, _ := service.Update(context.Background(), userID, input)

	input.NotifyEmail = false
	if _, err := service.Update(context.Background(), userID, input); err != nil {
		t.Fatal(err)
	}
	if repo.cancelledDigest != 1 {
		t.Fatalf("email off cancelled %d times, want 1", repo.cancelledDigest)
	}

	input.MatchingEnabled = false
	off, err := service.Update(context.Background(), userID, input)
	if err != nil {
		t.Fatal(err)
	}
	if repo.cancelledDigest != 2 || off.MatchDueAt != nil || off.MatchRequestSeq != on.MatchRequestSeq+1 {
		t.Fatalf("matching off: cancels %d due %v seq %d→%d", repo.cancelledDigest, off.MatchDueAt, on.MatchRequestSeq, off.MatchRequestSeq)
	}
}

func TestConsentVersionMustBeCurrent(t *testing.T) {
	service := newTestService(newMemoryRepository(), &llmtest.Fake{})

	if _, err := service.GiveConsent(context.Background(), uuid.NewString(), "2020-01-01"); !errors.Is(err, ErrConsentVersion) {
		t.Fatalf("err = %v, want ErrConsentVersion", err)
	}
}

func TestWithdrawalBlocksParsingAndReenabling(t *testing.T) {
	repo := newMemoryRepository()
	fake := &llmtest.Fake{}
	service := newTestService(repo, fake)
	userID := consentedUser(t, service)
	input := baseInput()
	input.MatchingEnabled = true
	if _, err := service.Update(context.Background(), userID, input); err != nil {
		t.Fatal(err)
	}

	withdrawn, exists, err := service.WithdrawConsent(context.Background(), userID)
	if err != nil || !exists {
		t.Fatalf("withdraw: exists=%v err=%v", exists, err)
	}
	if withdrawn.HasConsent() || withdrawn.MatchingEnabled || withdrawn.MatchDueAt != nil {
		t.Fatalf("after withdrawal: %+v", withdrawn)
	}
	if _, err := service.ParseCV(context.Background(), userID, samplePDF(1)); !errors.Is(err, ErrConsentRequired) {
		t.Fatalf("parse after withdrawal: err = %v, want ErrConsentRequired", err)
	}
	if _, err := service.Update(context.Background(), userID, input); !errors.Is(err, ErrConsentRequired) {
		t.Fatalf("re-enable after withdrawal: err = %v, want ErrConsentRequired", err)
	}
	if len(fake.Calls()) != 0 {
		t.Fatal("LLM was called after withdrawal")
	}
	if withdrawn.Course != "Engenharia Informática" {
		t.Fatal("withdrawal removed profile fields")
	}
}

func TestParseCVChecksFileBeforeCallingLLM(t *testing.T) {
	fake := &llmtest.Fake{}
	service := newTestService(newMemoryRepository(), fake)
	userID := consentedUser(t, service)

	cases := map[string]struct {
		data []byte
		want error
	}{
		"not a pdf":      {[]byte("PK\x03\x04 a zip file"), ErrNotPDF},
		"too large":      {append([]byte("%PDF-1.7\n"), make([]byte, MaxCVBytes)...), ErrFileTooLarge},
		"too many pages": {samplePDF(11), ErrTooManyPages},
	}
	for name, tc := range cases {
		if _, err := service.ParseCV(context.Background(), userID, tc.data); !errors.Is(err, tc.want) {
			t.Errorf("%s: err = %v, want %v", name, err, tc.want)
		}
	}
	if len(fake.Calls()) != 0 {
		t.Fatalf("LLM called %d times for rejected files", len(fake.Calls()))
	}
}

func TestParseCVReturnsNormalizedDraftAndSendsNoUserData(t *testing.T) {
	fake := &llmtest.Fake{Responses: []json.RawMessage{json.RawMessage(`{
		"location": " Beira ", "country_code": "mz", "degree_level": "Licenciatura", "institution": "UEM",
		"course": "Economia", "graduation_year": 1800, "areas": ["Economia, Gestão e Finanças", "Finanças"], "skills": ["Excel"],
		"languages": ["Português", "Inglês"], "experience": [{"title": "Estagiário", "organization": "BCI", "start": "2024", "end": "2025", "description": ""}],
		"summary": "Recém-licenciado."
	}`)}}
	service := newTestService(newMemoryRepository(), fake)
	userID := consentedUser(t, service)

	draft, err := service.ParseCV(context.Background(), userID, samplePDF(2))
	if err != nil {
		t.Fatal(err)
	}
	if draft.Location != "Beira" || draft.CountryCode != "MZ" || draft.GraduationYear != nil || len(draft.Areas) != 1 || len(draft.Experience) != 1 {
		t.Fatalf("draft = %+v", draft)
	}
	calls := fake.Calls()
	if len(calls) != 1 || len(calls[0].Attachments) != 1 || calls[0].Attachments[0].MediaType != "application/pdf" {
		t.Fatalf("calls = %+v", calls)
	}
	if strings.Contains(calls[0].System+calls[0].Input, userID) {
		t.Fatal("user ID sent to the LLM")
	}
}

func TestParseCVReportsUnavailableAndFailures(t *testing.T) {
	unconfigured := newTestService(newMemoryRepository(), llm.Unconfigured{})
	userID := consentedUser(t, unconfigured)
	if _, err := unconfigured.ParseCV(context.Background(), userID, samplePDF(1)); !errors.Is(err, ErrParseUnavailable) {
		t.Fatalf("unconfigured: err = %v, want ErrParseUnavailable", err)
	}

	invalid := newTestService(newMemoryRepository(), &llmtest.Fake{Responses: []json.RawMessage{json.RawMessage(`{"name": "Ana"}`)}})
	userID = consentedUser(t, invalid)
	if _, err := invalid.ParseCV(context.Background(), userID, samplePDF(1)); !errors.Is(err, ErrParseFailed) {
		t.Fatalf("unknown field: err = %v, want ErrParseFailed", err)
	}
}

func TestDeleteRemovesProfile(t *testing.T) {
	repo := newMemoryRepository()
	service := newTestService(repo, &llmtest.Fake{})
	userID := consentedUser(t, service)

	if err := service.Delete(context.Background(), userID); err != nil {
		t.Fatal(err)
	}
	if _, exists, _ := service.Get(context.Background(), userID); exists {
		t.Fatal("profile still exists")
	}
	if repo.events[len(repo.events)-1] != "deleted" {
		t.Fatalf("events = %v", repo.events)
	}
}

func samplePDF(pages int) []byte {
	var b strings.Builder
	b.WriteString("%PDF-1.7\n1 0 obj << /Type /Pages /Count ")
	b.WriteString(strings.Repeat("I", 1))
	b.WriteString(" >> endobj\n")
	for i := 0; i < pages; i++ {
		b.WriteString("2 0 obj << /Type /Page /Parent 1 0 R >> endobj\n")
	}
	b.WriteString("%%EOF\n")
	return []byte(b.String())
}

func TestPartnerConsentIsSeparate(t *testing.T) {
	repo := newMemoryRepository()
	service := newTestService(repo, nil)
	user := uuid.New()

	if _, err := service.GivePartnerConsent(context.Background(), user.String(), "old"); !errors.Is(err, ErrConsentVersion) {
		t.Fatalf("old partner version: %v", err)
	}
	if _, err := service.GiveConsent(context.Background(), user.String(), CurrentConsentVersion); err != nil {
		t.Fatal(err)
	}
	profile, err := service.GivePartnerConsent(context.Background(), user.String(), CurrentPartnerConsentVersion)
	if err != nil || profile.PartnerConsentAt == nil || !profile.HasConsent() {
		t.Fatalf("give partner: %+v %v", profile, err)
	}
	profile, exists, err := service.WithdrawPartnerConsent(context.Background(), user.String())
	if err != nil || !exists || profile.PartnerConsentAt != nil || !profile.HasConsent() {
		t.Fatalf("withdrawing partner consent must keep the recommendations consent: %+v %v", profile, err)
	}
	if _, exists, _ := service.WithdrawPartnerConsent(context.Background(), uuid.NewString()); exists {
		t.Fatal("no profile must report exists=false")
	}
}

type eventLog struct{ names []string }

func (l *eventLog) Record(_ context.Context, _ uuid.UUID, name string, _ *events.Subject) {
	l.names = append(l.names, name)
}

func TestProfileReadyEventOnlyOnTransition(t *testing.T) {
	log := &eventLog{}
	service := newTestService(newMemoryRepository(), &llmtest.Fake{})
	service.SetEvents(log)
	user := uuid.NewString()
	if _, err := service.GiveConsent(context.Background(), user, CurrentConsentVersion); err != nil {
		t.Fatal(err)
	}
	input := baseInput() // two skills, no area, no experience: not ready
	input.MatchingEnabled = true
	if _, err := service.Update(context.Background(), user, input); err != nil || len(log.names) != 0 {
		t.Fatalf("incomplete save: err %v events %v", err, log.names)
	}
	input.Areas = []string{"Tecnologia e Informática"}
	input.Skills = []string{"Go", "SQL", "Docker"}
	input.Experience = []Experience{{Title: "Programador", Organization: "MozTech"}}
	for i := 0; i < 2; i++ {
		if _, err := service.Update(context.Background(), user, input); err != nil {
			t.Fatal(err)
		}
	}
	if len(log.names) != 1 || log.names[0] != events.ProfileReady {
		t.Fatalf("events = %v, want one profile_ready", log.names)
	}
}
