package itemhash

import (
	"testing"
	"time"
)

func TestComputeIgnoresCaseAndWhitespaceButNotContent(t *testing.T) {
	deadline := time.Date(2026, 12, 31, 23, 0, 0, 0, time.UTC)
	base := Item{Title: "Contabilista", Organization: "BCI", Description: "Gerir contas.", CountryCode: "MZ", Deadline: &deadline}
	same := Item{Title: "  contabilista ", Organization: "bci", Description: "Gerir   contas.", CountryCode: "mz", Deadline: &deadline}

	if Compute(base) != Compute(same) {
		t.Fatal("formatting-only change altered the hash")
	}
	changed := base
	changed.Remote = true
	if Compute(base) == Compute(changed) {
		t.Fatal("remote change did not alter the hash")
	}
	noDeadline := base
	noDeadline.Deadline = nil
	if Compute(base) == Compute(noDeadline) {
		t.Fatal("deadline change did not alter the hash")
	}
}
