package claim

import (
	"errors"
	"testing"
	"time"
)

// TestVersionsAfterMove checks that history stays inside the current boundary.
func TestVersionsAfterMove(t *testing.T) {
	s, dir := openStore(t)
	old := put(t, s, acmeMig, sourced("Original budget 500 EUR", jane))
	change := sourced("Updated budget 600 EUR", bot)
	change.Supersedes = []string{old.ID}
	next := put(t, s, acmeMig, change)
	if err := s.Confirm(acmeMig, next.ID, jane.ID); err != nil {
		t.Fatal(err)
	}
	put(t, s, acmeMig, sourced("Unconfirmed budget increase", bot))
	rejected := put(t, s, acmeMig, sourced("Rejected budget increase", bot))
	if err := s.Reject(acmeMig, rejected.ID, jane.ID); err != nil {
		t.Fatal(err)
	}
	gone := put(t, s, acmeMig, sourced("Wrong budget owner", jane))
	retract := sourced("Withdraw the budget owner", jane)
	retract.Retracted = gone.ID
	put(t, s, acmeMig, retract)
	org := put(t, s, acme, sourced("All budgets use euros", jane))
	if partial, err := s.Versions(acmeMig, 2); !errors.Is(err, ErrVersionLimit) || partial != nil {
		t.Fatalf("partial history %v, %v", partial, err)
	}
	ids, err := s.Refile(acmeMig, acmeAPI, []string{next.ID}, jane.ID)
	if err != nil {
		t.Fatal(err)
	}
	reader, err := OpenStoreReadOnly(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	from, err := reader.Versions(acmeMig, 3)
	if err != nil || len(from) != 1 || from[0].Claim.ID != org.ID {
		t.Fatalf("origin: %v %v", from, err)
	}
	to, err := reader.Versions(acmeAPI, 3)
	if err != nil || len(to) != 3 || to[0].Claim.ID != ids[old.ID] || to[0].Claim.Namespace != acmeAPI || to[0].SupersededBy != ids[next.ID] || to[1].SupersededBy != "" || to[1].Claim.ID != ids[next.ID] || to[2].Claim.ID != org.ID {
		t.Fatalf("destination: %v %v", to, err)
	}
}

// TestSnapshotSeparatesDates checks a backdated proposal, confirmation and retraction.
func TestSnapshotSeparatesDates(t *testing.T) {
	s, _ := openStore(t)
	l, err := s.log(acmeMig, true)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	l.now = func() time.Time { return now }
	c := sourced("The budget is 100 EUR", jane)
	c.AsOf = "2026-01-01"
	a := put(t, s, acmeMig, c)
	pinned, err := s.Snapshot(acmeMig, Cutoff{})
	if err != nil {
		t.Fatal(err)
	}
	now = now.AddDate(0, 0, 5)
	correction := sourced("The budget is 200 EUR", bot)
	correction.AsOf = "2026-01-03"
	correction.Supersedes = []string{a.ID}
	b := put(t, s, acmeMig, correction)
	pendingAt := now
	now = now.Add(time.Hour)
	confirmedAt := now
	if err := s.Confirm(acmeMig, b.ID, jane.ID); err != nil {
		t.Fatal(err)
	}
	now = now.AddDate(0, 0, 2)
	r := sourced("The budget was withdrawn", jane)
	r.Retracted = b.ID
	r.AsOf = "2026-01-08"
	put(t, s, acmeMig, r)
	for _, tc := range []struct {
		at   Cutoff
		want string
	}{
		{Cutoff{Effective: "2025-12-31"}, ""},
		{Cutoff{Effective: "2026-01-02"}, a.ID},
		{Cutoff{Effective: "2026-01-03"}, b.ID},
		{Cutoff{Known: pendingAt}, a.ID},
		{Cutoff{Known: confirmedAt}, b.ID},
		{Cutoff{Effective: "2026-01-02", Known: confirmedAt}, a.ID},
		{Cutoff{Effective: "2026-01-08"}, ""},
	} {
		v, err := s.Snapshot(acmeMig, tc.at)
		if err != nil {
			t.Fatal(err)
		}
		got := v.Recall("budget", 3)
		if tc.want == "" && len(got) != 0 || tc.want != "" && (len(got) != 1 || got[0].Claim.ID != tc.want) {
			t.Errorf("%v: got %v want %s", tc.at, got, tc.want)
		}
	}
	if got := pinned.Recall("budget", 3); len(got) != 1 || got[0].Claim.ID != a.ID {
		t.Fatal("snapshot changed after write")
	}
}
