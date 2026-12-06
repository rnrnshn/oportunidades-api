package profile

import (
	"slices"
	"strings"
	"testing"
	"time"
)

func readyFields() Fields {
	return Fields{
		Areas: []string{"Engenharia"}, Course: "Engenharia Civil", Skills: []string{"AutoCAD", "Excel", "Gestão de obra"},
		Location: "Maputo", Experience: []Experience{{Title: "Estagiário", Organization: "CMC"}},
	}
}

func TestReadiness(t *testing.T) {
	cases := map[string]struct {
		edit    func(*Fields)
		consent string
		on      bool
		missing []string
	}{
		"ready":                      {nil, CurrentConsentVersion, true, nil},
		"old consent version":        {nil, "2020-01-01", true, []string{MissingConsent}},
		"recommendations off":        {nil, CurrentConsentVersion, false, []string{MissingMatching}},
		"no areas":                   {func(f *Fields) { f.Areas = nil }, CurrentConsentVersion, true, []string{MissingAreas}},
		"degree level is enough":     {func(f *Fields) { f.Course = ""; f.DegreeLevel = "Licenciatura" }, CurrentConsentVersion, true, nil},
		"no course nor degree level": {func(f *Fields) { f.Course = "" }, CurrentConsentVersion, true, []string{MissingCourse}},
		"two skills":                 {func(f *Fields) { f.Skills = f.Skills[:2] }, CurrentConsentVersion, true, []string{MissingSkills}},
		"country is enough":          {func(f *Fields) { f.Location = ""; f.CountryCode = "MZ" }, CurrentConsentVersion, true, nil},
		"no location":                {func(f *Fields) { f.Location = "" }, CurrentConsentVersion, true, []string{MissingLocation}},
		"summary instead of experience": {func(f *Fields) {
			f.Experience = nil
			f.Summary = strings.Repeat("a", minSummary)
		}, CurrentConsentVersion, true, nil},
		"short summary, no experience": {func(f *Fields) {
			f.Experience = []Experience{{Description: "só descrição"}}
			f.Summary = "Curto."
		}, CurrentConsentVersion, true, []string{MissingExperience}},
	}
	for name, tc := range cases {
		fields := readyFields()
		if tc.edit != nil {
			tc.edit(&fields)
		}
		ready, missing := Readiness(tc.consent, true, tc.on, fields)
		if ready != (len(tc.missing) == 0) || !slices.Equal(missing, append([]string{}, tc.missing...)) {
			t.Errorf("%s: ready=%v missing=%v, want %v", name, ready, missing, tc.missing)
		}
	}
	if ready, missing := Readiness("", false, false, Fields{}); ready || len(missing) != 7 {
		t.Errorf("empty profile: ready=%v missing=%v, want all 7", ready, missing)
	}
}

func TestSearchDays(t *testing.T) {
	// 22:30 UTC on 4 Dec is 00:30 on 5 Dec in Maputo (UTC+2).
	late := time.Date(2026, 12, 4, 22, 30, 0, 0, time.UTC)
	if got := SearchDay(late); !got.Equal(time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("SearchDay = %v", got)
	}
	if got := NextSearchDay(late); !got.Equal(time.Date(2026, 12, 5, 22, 0, 0, 0, time.UTC)) {
		t.Errorf("NextSearchDay = %v", got)
	}
	today := SearchDay(late)
	yesterday := today.AddDate(0, 0, -1)
	for name, tc := range map[string]struct {
		date *time.Time
		used int
		want int
	}{
		"never searched": {nil, 0, SearchesPerDay},
		"used 1 today":   {&today, 1, 2},
		"used all today": {&today, 3, 0},
		"used yesterday": {&yesterday, 3, SearchesPerDay},
	} {
		if got := SearchesLeft(tc.date, tc.used, late); got != tc.want {
			t.Errorf("%s: SearchesLeft = %d, want %d", name, got, tc.want)
		}
	}
}
