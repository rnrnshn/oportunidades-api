package matching

import (
	"sort"
	"time"

	"github.com/google/uuid"
)

const (
	KindOpportunity = "opportunity"
	KindExternal    = "external"

	batchSize    = 60
	chunkSize    = 30
	urgentMax    = 20
	urgentWindow = 7 * 24 * time.Hour
)

// Candidate is an open job the student could be matched with, plus the state of
// any existing match row for it.
type Candidate struct {
	Kind         string
	ID           uuid.UUID
	Title        string
	Organization string
	Description  string
	Requirements string
	Area         string
	Location     string
	CountryCode  string
	Remote       bool
	Deadline     *time.Time
	Seen         time.Time
	Hash         string
	// Partner: a verified catalogue vacancy published by a partner (cms_partner) account.
	Partner bool

	HasMatch            bool
	MatchHash           string
	MatchProfileVersion int32
}

// NeedsRanking implements Matching rule 4: no row yet, a changed item, or an older profile.
// Dismissed rows are filtered out by the candidate queries.
func (c Candidate) NeedsRanking(profileVersion int32) bool {
	return !c.HasMatch || c.MatchHash != c.Hash || c.MatchProfileVersion < profileVersion
}

// SelectBatch implements Matching rule 6: urgent items first (deadline within 7 days,
// soonest first, up to 20), then alternate newest and oldest until the batch is full.
// Ranked items leave the pool, so stored match rows act as the cursor.
func SelectBatch(pending []Candidate, now time.Time) []Candidate {
	var urgent, rest []Candidate
	for _, c := range pending {
		if c.Deadline != nil && c.Deadline.Sub(now) <= urgentWindow {
			urgent = append(urgent, c)
		} else {
			rest = append(rest, c)
		}
	}
	sort.SliceStable(urgent, func(i, j int) bool { return urgent[i].Deadline.Before(*urgent[j].Deadline) })
	if len(urgent) > urgentMax {
		rest = append(rest, urgent[urgentMax:]...)
		urgent = urgent[:urgentMax]
	}
	sort.SliceStable(rest, func(i, j int) bool { return rest[i].Seen.After(rest[j].Seen) })

	batch := append([]Candidate(nil), urgent...)
	newest, oldest := 0, len(rest)-1
	for takeNewest := true; len(batch) < batchSize && newest <= oldest; takeNewest = !takeNewest {
		if takeNewest {
			batch = append(batch, rest[newest])
			newest++
		} else {
			batch = append(batch, rest[oldest])
			oldest--
		}
	}
	if len(batch) > batchSize {
		batch = batch[:batchSize]
	}
	return batch
}

// partnerBoost lifts partner vacancies so they rank first when scores are close (R10). It is
// applied after ranking, so it can also lift a partner vacancy just below the minimum score.
const partnerBoost = 5

// BoostPartners adds partnerBoost to partner vacancies, capped at 100.
func BoostPartners(results []Result) {
	for i := range results {
		if results[i].Candidate.Partner {
			results[i].Score = min(results[i].Score+partnerBoost, 100)
		}
	}
}
