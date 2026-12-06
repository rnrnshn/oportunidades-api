package matching

import (
	"time"

	"github.com/google/uuid"
)

// Company matches are companies that have been hiring in the student's areas. They soften thin
// vacancy results; the copy describes fit ("tem contratado na sua área"), never a hiring promise.
// See docs/plans/cv-job-search.md, R2.
const (
	// companyWindow: vacancies first seen in this window count as recent hiring; a dismissal lasts as long.
	companyWindow = 90 * 24 * time.Hour
	// companyCandidateLimit caps the companies sent to the ranker in one search (one model call).
	companyCandidateLimit = 30
	// companyTitles caps the recent vacancy titles sent to the ranker per company.
	companyTitles = 5
)

// CompanyCandidate is a company with recent vacancies in the student's areas, plus the state of
// any existing company match.
type CompanyCandidate struct {
	Key            string
	Name           string
	VacancyCount   int
	LatestSeen     time.Time
	Titles         []string
	Areas          []string
	Locations      []string
	OpenVacancyIDs []uuid.UUID

	HasMatch            bool
	MatchProfileVersion int32
	MatchComputedAt     *time.Time
}

// NeedsRanking: no match yet, an older profile, or a vacancy first seen after the last ranking.
func (c CompanyCandidate) NeedsRanking(profileVersion int32) bool {
	return !c.HasMatch || c.MatchProfileVersion < profileVersion || c.MatchComputedAt == nil || c.LatestSeen.After(*c.MatchComputedAt)
}

// recruitmentAgencies are company keys (company_key_of) of agencies that post vacancies for their
// clients. Their cards say "Agência de recrutamento", so students are not told an agency is the employer.
var recruitmentAgencies = map[string]bool{
	"contact": true, "heading": true, "heading mocambique": true, "aldelia": true,
	"pri precision recruitment international": true, "recruit manpower": true, "sdo": true,
	"cbe": true, "cbe southern africa": true, "prox consultoria e servicos": true,
}

// IsRecruitmentAgency reports whether a company key belongs to a known recruitment agency.
func IsRecruitmentAgency(key string) bool { return recruitmentAgencies[key] }

type CompanyResult struct {
	Candidate CompanyCandidate
	Score     int16
	Reason    string
}
