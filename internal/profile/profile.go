package profile

import (
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// CurrentConsentVersion names the consent text shown on /vagas-para-ti. Change it when
// the text changes; students must then consent again.
const CurrentConsentVersion = "2026-12-06.1"

// CurrentPartnerConsentVersion names the optional partner consent text (partners may see, search
// and contact the profile). Change it when that text changes.
const CurrentPartnerConsentVersion = "2026-12-06.1"

// Consent purposes recorded in consent_events.
const (
	PurposeRecommendations  = "recommendations"
	PurposePartnerDiscovery = "partner_discovery"
)

// Field limits shared by the API validation and the CV draft normalization.
const (
	maxShortText      = 120
	maxSummary        = 2000
	maxListItems      = 30
	maxListItemLength = 80
	maxExperience     = 20
	maxExperienceText = 1000
	minGraduationYear = 1950
	maxGraduationYear = 2100
)

var countryCodePattern = regexp.MustCompile(`^[A-Z]{2}$`)

type Experience struct {
	Title        string `json:"title"`
	Organization string `json:"organization"`
	Start        string `json:"start"`
	End          string `json:"end"`
	Description  string `json:"description"`
}

// Fields are the matching fields. A change to any of them increments profile_version.
type Fields struct {
	Location       string       `json:"location"`
	CountryCode    string       `json:"country_code"`
	OpenToRemote   bool         `json:"open_to_remote"`
	DegreeLevel    string       `json:"degree_level"`
	Institution    string       `json:"institution"`
	Course         string       `json:"course"`
	GraduationYear *int         `json:"graduation_year"`
	Areas          []string     `json:"areas"`
	Skills         []string     `json:"skills"`
	Languages      []string     `json:"languages"`
	Experience     []Experience `json:"experience"`
	Summary        string       `json:"summary"`
}

type Profile struct {
	Fields
	ConsentAt      *time.Time
	ConsentVersion string
	// Optional partner consent (R8): stored only; no partner feature reads it yet.
	PartnerConsentAt      *time.Time
	PartnerConsentVersion string
	MatchingEnabled       bool
	NotifyEmail           bool
	NotifyEmailEnabledAt  *time.Time
	ProfileVersion        int32
	MatchDueAt            *time.Time
	MatchRequestSeq       int64
	LastMatchedAt         *time.Time
	SearchDate            *time.Time
	SearchesUsed          int
	UpdatedAt             *time.Time
}

func (p Profile) HasConsent() bool {
	return p.ConsentAt != nil
}

// Normalize trims text, drops empty and duplicate list items, and caps lengths.
// It is applied to student input after validation and to CV drafts, which are untrusted.
func (f Fields) Normalize() Fields {
	f.Location = clip(f.Location, maxShortText)
	f.CountryCode = strings.ToUpper(strings.TrimSpace(f.CountryCode))
	if !countryCodePattern.MatchString(f.CountryCode) {
		f.CountryCode = ""
	}
	f.DegreeLevel = clip(f.DegreeLevel, maxShortText)
	f.Institution = clip(f.Institution, maxShortText)
	f.Course = clip(f.Course, maxShortText)
	if f.GraduationYear != nil && (*f.GraduationYear < minGraduationYear || *f.GraduationYear > maxGraduationYear) {
		f.GraduationYear = nil
	}
	f.Areas = normalizeList(f.Areas)
	f.Skills = normalizeList(f.Skills)
	f.Languages = normalizeList(f.Languages)
	experience := make([]Experience, 0, len(f.Experience))
	for _, item := range f.Experience {
		item = Experience{
			Title:        clip(item.Title, maxShortText),
			Organization: clip(item.Organization, maxShortText),
			Start:        clip(item.Start, 20),
			End:          clip(item.End, 20),
			Description:  clip(item.Description, maxExperienceText),
		}
		if item.Title == "" && item.Organization == "" {
			continue
		}
		experience = append(experience, item)
		if len(experience) == maxExperience {
			break
		}
	}
	f.Experience = experience
	f.Summary = clip(f.Summary, maxSummary)
	return f
}

// Equal reports whether two normalized field sets match exactly.
func (f Fields) Equal(other Fields) bool {
	sameYear := (f.GraduationYear == nil) == (other.GraduationYear == nil) &&
		(f.GraduationYear == nil || *f.GraduationYear == *other.GraduationYear)
	return f.Location == other.Location &&
		f.CountryCode == other.CountryCode &&
		f.OpenToRemote == other.OpenToRemote &&
		f.DegreeLevel == other.DegreeLevel &&
		f.Institution == other.Institution &&
		f.Course == other.Course &&
		sameYear &&
		slices.Equal(f.Areas, other.Areas) &&
		slices.Equal(f.Skills, other.Skills) &&
		slices.Equal(f.Languages, other.Languages) &&
		slices.Equal(f.Experience, other.Experience) &&
		f.Summary == other.Summary
}

func normalizeList(values []string) []string {
	result := make([]string, 0, len(values))
	seen := map[string]bool{}
	for _, value := range values {
		value = clip(value, maxListItemLength)
		key := strings.ToLower(value)
		if value == "" || seen[key] {
			continue
		}
		seen[key] = true
		result = append(result, value)
		if len(result) == maxListItems {
			break
		}
	}
	return result
}

func clip(value string, max int) string {
	value = strings.Join(strings.Fields(value), " ")
	if utf8.RuneCountInString(value) <= max {
		return value
	}
	return string([]rune(value)[:max])
}
