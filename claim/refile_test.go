package claim

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

// refileFixture files a user claim, a confirmed proposal and a pending
// proposal in acme, which should have been in acmeMig.
func refileFixture(t *testing.T) (s *Store, dir string, user, confirmed, waiting Claim) {
	s, dir = openStore(t)
	user = put(t, s, acme, sourced("The migration starts on 2026-11-03", jane))
	user.Party = ""
	confirmed = put(t, s, acme, sourced("The warehouse API is REST over HTTPS", bot))
	if err := s.Confirm(acme, confirmed.ID, "jane"); err != nil {
		t.Fatal(err)
	}
	waiting = put(t, s, acme, sourced("The cutover needs a freeze of two days", bot))
	return
}

func TestRefileMovesClaimsAndKeepsWhatTheySay(t *testing.T) {
	s, _, user, confirmed, waiting := refileFixture(t)
	got, err := s.Refile(acme, acmeMig, []string{user.ID, confirmed.ID, waiting.ID}, "jane")
	if err != nil {
		t.Fatal(err)
	}
	for _, old := range []Claim{user, confirmed, waiting} {
		id := got[old.ID]
		c, st, ok, err := s.Lookup(acmeMig, id)
		if err != nil || !ok {
			t.Fatalf("%s not in acme/migration: %v", old.Text, err)
		}
		if want := IDOf(acmeMig, Claim{Text: old.Text, Trust: old.Trust, AsOf: old.AsOf, Source: old.Source,
			Quote: old.Quote, Author: old.Author}); id != want || c.ID != want {
			t.Errorf("id %s, want the hash in acme/migration %s", id, want)
		}
		if c.Text != old.Text || c.Trust != old.Trust || c.AsOf != old.AsOf || *c.Source != *old.Source ||
			c.Quote != old.Quote || c.Party != old.Party || c.Attributed != old.Attributed || c.Author != old.Author {
			t.Errorf("claim changed: %+v from %+v", c, old)
		}
		if wantLive := old.ID != waiting.ID; st.Live != wantLive || st.Pending == wantLive {
			t.Errorf("%q standing %+v", old.Text, st)
		}
	}
}

func TestRefileKeepsLinksInsideTheMovedSet(t *testing.T) {
	s, _ := openStore(t)
	base := put(t, s, acme, sourced("The warehouse API is REST over HTTPS", jane))
	other := sourced("The warehouse API is rate limited to ten calls", jane)
	other.Challenges = []string{base.ID}
	other = put(t, s, acme, other)
	fix := sourced("The warehouse API also speaks gRPC internally", bot)
	fix.Supersedes = []string{base.ID}
	fix = put(t, s, acme, fix)
	cut := sourced("The rate limit claim was withdrawn by the owner", bot)
	cut.Retracted = other.ID
	cut = put(t, s, acme, cut)

	got, err := s.Refile(acme, acmeMig, []string{base.ID, other.ID, fix.ID, cut.ID}, "jane")
	if err != nil {
		t.Fatal(err)
	}
	c, _, _, _ := s.Lookup(acmeMig, got[other.ID])
	if !slices.Equal(c.Challenges, []string{got[base.ID]}) {
		t.Errorf("challenges %v, want %v", c.Challenges, got[base.ID])
	}
	f, _, _, _ := s.Lookup(acmeMig, got[fix.ID])
	r, _, _, _ := s.Lookup(acmeMig, got[cut.ID])
	if !slices.Equal(f.Supersedes, []string{got[base.ID]}) || r.Retracted != got[other.ID] {
		t.Errorf("supersedes %v, retracted %q", f.Supersedes, r.Retracted)
	}
}

func TestRefileRefusesASetThatLinksOutside(t *testing.T) {
	s, _ := openStore(t)
	base := put(t, s, acme, sourced("The warehouse API is REST over HTTPS", jane))
	other := sourced("The warehouse API is rate limited to ten calls", jane)
	other.Challenges = []string{base.ID}
	other = put(t, s, acme, other)

	_, err := s.Refile(acme, acmeMig, []string{other.ID}, "jane")
	if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), base.ID) {
		t.Fatalf("err %v, want ErrInvalid naming %s", err, base.ID)
	}
	if _, _, ok, _ := s.Lookup(acmeMig, IDOf(acmeMig, other)); ok {
		t.Error("a claim moved")
	}
	if got := liveIn(t, s, acme); len(got) != 2 {
		t.Errorf("origin changed: %v", got)
	}
}

func TestRefiledClaimLeavesTheOriginButLookupSaysWhereItWent(t *testing.T) {
	s, dir, user, confirmed, waiting := refileFixture(t)
	other := put(t, s, acme, sourced("The staging cluster runs in Frankfurt", jane))
	got, err := s.Refile(acme, acmeMig, []string{user.ID, confirmed.ID, waiting.ID}, "jane")
	if err != nil {
		t.Fatal(err)
	}
	check := func(s *Store) {
		t.Helper()
		if live := liveIn(t, s, acme); !slices.Equal(live, []string{"acme:" + other.Text}) {
			t.Errorf("live in acme: %v", live)
		}
		props, _ := s.Proposals(acme)
		for range props {
			t.Error("proposal left in acme")
		}
		matches, _ := s.Recall(acme, "migration warehouse API cutover freeze", 10)
		for _, m := range matches {
			if m.Claim.ID != other.ID {
				t.Errorf("recall finds %s", m.Claim.Text)
			}
		}
		due, _ := s.Due(acme, DueQuery{})
		if len(due) != 0 {
			t.Errorf("due in acme: %v", due)
		}
		for _, old := range []Claim{user, confirmed, waiting} {
			_, st, ok, _ := s.Lookup(acme, old.ID)
			if !ok || st.History != Refiled || st.By != "acme/migration#"+got[old.ID] {
				t.Errorf("standing of %s: %+v", old.Text, st)
			}
		}
	}
	check(s)
	s.Close()
	s2, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	check(s2)
}

func TestRefileAfterACrashBetweenTheTwoLogsCompletes(t *testing.T) {
	s, dir, user, confirmed, waiting := refileFixture(t)
	ids := []string{user.ID, confirmed.ID, waiting.ID}
	first, err := s.Refile(acme, acmeMig, ids, "jane")
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	// The crash: the destination has everything, the origin lacks the records.
	// A confirmed proposer's claim may also have been cut off before its confirm.
	path := dir + "/acme/_org.jsonl"
	var kept []string
	for _, line := range strings.Split(readFile(t, path), "\n") {
		if line != "" && !strings.Contains(line, `"type":"refile"`) {
			kept = append(kept, line)
		}
	}
	writeFile(t, path, strings.Join(kept, "\n")+"\n")
	migPath := dir + "/acme/migration.jsonl"
	mig := strings.Split(strings.TrimSpace(readFile(t, migPath)), "\n")
	var lines []string
	for _, line := range mig {
		if !strings.Contains(line, `"type":"decision"`) {
			lines = append(lines, line)
		}
	}
	writeFile(t, migPath, strings.Join(lines, "\n")+"\n")

	s2, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	again, err := s2.Refile(acme, acmeMig, ids, "jane")
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range ids {
		if again[id] != first[id] {
			t.Errorf("new id of %s changed: %s then %s", id, first[id], again[id])
		}
	}
	if n := strings.Count(readFile(t, migPath), `"type":"claim"`); n != 3 {
		t.Errorf("%d claims written to acme/migration, want 3", n)
	}
	if got := liveIn(t, s2, acmeMig); len(got) != 2 {
		t.Errorf("live in acme/migration: %v", got)
	}
	if got := liveIn(t, s2, acme); len(got) != 0 {
		t.Errorf("live in acme: %v", got)
	}
	// A third run is a no-op.
	before := readFile(t, path) + readFile(t, migPath)
	if _, err := s2.Refile(acme, acmeMig, ids, "jane"); err != nil {
		t.Fatal(err)
	}
	if after := readFile(t, path) + readFile(t, migPath); after != before {
		t.Error("a repeated refile wrote to a log")
	}
}

func TestRefileRefusesWhatOnlyAUserMayDo(t *testing.T) {
	s, _, user, _, _ := refileFixture(t)
	for name, tc := range map[string]struct {
		from, to Namespace
		user     string
	}{
		"no user":        {acme, acmeMig, ""},
		"blank user":     {acme, acmeMig, "  "},
		"same namespace": {acme, acme, "jane"},
	} {
		if _, err := s.Refile(tc.from, tc.to, []string{user.ID}, tc.user); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: err %v, want ErrInvalid", name, err)
		}
	}
	if _, err := s.Refile(acme, acmeMig, []string{"nope"}, "jane"); !errors.Is(err, ErrInvalid) {
		t.Errorf("unknown id: err %v", err)
	}
	if got := liveIn(t, s, acme); len(got) != 2 {
		t.Errorf("a refusal changed acme: %v", got)
	}
}
