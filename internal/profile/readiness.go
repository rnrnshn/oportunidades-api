package profile

import (
	"strings"
	"time"
)

// SearchesPerDay is how many on-site job searches one account may run per Africa/Maputo day.
const SearchesPerDay = 3

// minSkills and minSummary define a "well filled" profile; see docs/plans/cv-job-search.md.
const (
	minSkills  = 3
	minSummary = 80
)

// Missing items name what blocks a search. The public site shows a label for each.
const (
	MissingConsent    = "consent"
	MissingMatching   = "matching_enabled"
	MissingAreas      = "areas"
	MissingCourse     = "course"
	MissingSkills     = "skills"
	MissingLocation   = "location"
	MissingExperience = "experience"
)

// maputo is Africa/Maputo: UTC+2 all year (no daylight saving), so no tzdata is needed.
var maputo = time.FixedZone("CAT", 2*60*60)

// MissingFields lists the profile fields that must be filled before a search.
func (f Fields) MissingFields() []string {
	missing := []string{}
	if len(f.Areas) == 0 {
		missing = append(missing, MissingAreas)
	}
	if strings.TrimSpace(f.Course) == "" && strings.TrimSpace(f.DegreeLevel) == "" {
		missing = append(missing, MissingCourse)
	}
	if len(f.Skills) < minSkills {
		missing = append(missing, MissingSkills)
	}
	if strings.TrimSpace(f.Location) == "" && strings.TrimSpace(f.CountryCode) == "" {
		missing = append(missing, MissingLocation)
	}
	if !hasExperience(f.Experience) && len([]rune(strings.TrimSpace(f.Summary))) < minSummary {
		missing = append(missing, MissingExperience)
	}
	return missing
}

func hasExperience(items []Experience) bool {
	for _, item := range items {
		if strings.TrimSpace(item.Title) != "" || strings.TrimSpace(item.Organization) != "" {
			return true
		}
	}
	return false
}

// Readiness reports whether the profile may search: current consent, recommendations on, core fields filled.
func Readiness(consentVersion string, consentGiven, matchingEnabled bool, fields Fields) (bool, []string) {
	missing := []string{}
	if !consentGiven || consentVersion != CurrentConsentVersion {
		missing = append(missing, MissingConsent)
	}
	if !matchingEnabled {
		missing = append(missing, MissingMatching)
	}
	missing = append(missing, fields.MissingFields()...)
	return len(missing) == 0, missing
}

// Readiness applies the package Readiness rules to a stored profile.
func (p Profile) Readiness() (bool, []string) {
	return Readiness(p.ConsentVersion, p.HasConsent(), p.MatchingEnabled, p.Fields)
}

// SearchDay is the Africa/Maputo calendar day of now, as a UTC midnight (the form stored in DATE columns).
func SearchDay(now time.Time) time.Time {
	local := now.In(maputo)
	return time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, time.UTC)
}

// NextSearchDay is the next Africa/Maputo midnight after now.
func NextSearchDay(now time.Time) time.Time {
	local := now.In(maputo)
	return time.Date(local.Year(), local.Month(), local.Day()+1, 0, 0, 0, 0, maputo)
}

// SearchesLeft is how many searches remain today, given the stored quota columns.
func SearchesLeft(searchDate *time.Time, used int, now time.Time) int {
	if searchDate == nil || !searchDate.Equal(SearchDay(now)) {
		return SearchesPerDay
	}
	return max(SearchesPerDay-used, 0)
}
