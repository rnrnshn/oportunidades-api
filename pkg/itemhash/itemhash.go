// Package itemhash computes the item_hash used to detect when a vacancy changed
// enough to rank it again (docs/plans/student-matching.md, Matching rule 3).
package itemhash

import (
	"crypto/sha256"
	"encoding/hex"
	"strconv"
	"strings"
	"time"
)

type Item struct {
	Title        string
	Organization string
	Description  string
	Requirements string
	Area         string
	Location     string
	CountryCode  string
	Remote       bool
	Deadline     *time.Time
}

// Compute hashes the normalized matching fields: trimmed, whitespace collapsed,
// lowercase, joined with the unit separator.
func Compute(item Item) string {
	deadline := ""
	if item.Deadline != nil {
		deadline = item.Deadline.UTC().Format(time.DateOnly)
	}
	fields := []string{
		item.Title, item.Organization, item.Description, item.Requirements,
		item.Area, item.Location, item.CountryCode, strconv.FormatBool(item.Remote), deadline,
	}
	for i, field := range fields {
		fields[i] = strings.ToLower(strings.Join(strings.Fields(field), " "))
	}
	sum := sha256.Sum256([]byte(strings.Join(fields, "\x1f")))
	return hex.EncodeToString(sum[:])
}
