package claim

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"runtime"
	"slices"
	"strings"
	"sync"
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
			Quote: old.Quote, Author: old.Author, RefiledFrom: old.ID}); id != want || c.ID != want {
			t.Errorf("id %s, want the hash in acme/migration %s", id, want)
		}
		if c.RefiledFrom != old.ID || c.RecordedAt != old.RecordedAt || c.Text != old.Text || c.Trust != old.Trust || c.AsOf != old.AsOf || *c.Source != *old.Source ||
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
	other.RefiledFrom = other.ID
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

func TestRefileOriginalID(t *testing.T) {
	if got := IDOf(acme, sourced("The warehouse API is REST over HTTPS", jane)); got != "8bb9646bb1cc9420f2ee39f1d7ccbf5b67b50df1f618217645c126d6183e0602" {
		t.Fatal(got)
	}
}

func TestRefileIncoming(t *testing.T) {
	s, _ := openStore(t)
	a := put(t, s, acme, sourced("The warehouse API is REST over HTTPS", jane))
	b := sourced("The warehouse API also supports HTTP", bot)
	b.Challenges = []string{a.ID}
	b = put(t, s, acme, b)
	if _, err := s.Refile(acme, acmeMig, []string{a.ID}, "jane"); err == nil || !strings.Contains(err.Error(), b.ID) {
		t.Fatal(err)
	}
}

func TestRefileRecovery(t *testing.T) {
	for _, cut := range []string{"missing", "partial"} {
		t.Run(cut, func(t *testing.T) {
			s, dir, a, b, c := refileFixture(t)
			ids := []string{a.ID, b.ID, c.ID}
			src, dst := s.path(acme), s.path(acmeMig)
			before := readFile(t, src)
			plan, err := s.CheckRefile(acme, acmeMig, ids, "jane")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(dst); !os.IsNotExist(err) || readFile(t, src) != before {
				t.Fatal("check wrote a log")
			}
			moved, err := s.Refile(acme, acmeMig, ids, "jane")
			if err != nil || !maps.Equal(plan, moved) {
				t.Fatal(moved, err)
			}
			s.Close()
			out, in := readFile(t, src), readFile(t, dst)
			if strings.Count(strings.TrimPrefix(out, before), "\n") != 1 || strings.Count(in, "\n") != 1 {
				t.Fatal("expected one line per namespace")
			}
			if cut == "missing" {
				if err := os.Remove(dst); err != nil {
					t.Fatal(err)
				}
			} else {
				writeFile(t, dst, in[:len(in)/2])
			}
			ro, err := OpenStoreReadOnly(dir)
			if err != nil {
				t.Fatal(err)
			}
			if len(liveIn(t, ro, acme)) != 0 || len(liveIn(t, ro, acmeMig)) != 0 {
				t.Fatal("visible before recovery")
			}
			if _, err := ro.Refile(acme, acmeMig, ids, "jane"); !errors.Is(err, ErrReadOnly) {
				t.Fatal(err)
			}
			ro.Close()
			again, err := OpenStore(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer again.Close()
			if got, err := again.CheckRefile(acme, acmeMig, ids, "jane"); err != nil || !maps.Equal(got, moved) {
				t.Fatal(got, err)
			}
			if cut == "missing" {
				if _, err := os.Stat(dst); !os.IsNotExist(err) {
					t.Fatal("check created destination")
				}
			} else if readFile(t, dst) != in[:len(in)/2] {
				t.Fatal("check repaired destination")
			}
			if len(liveIn(t, again, acme)) != 0 || readFile(t, dst) != in {
				t.Fatal("source open failed to recover exact import")
			}
			if len(liveIn(t, again, acmeMig)) != 2 {
				t.Fatal("lost live claims")
			}
			if _, st, _, err := again.Lookup(acmeMig, moved[c.ID]); err != nil || !st.Pending {
				t.Fatal(st, err)
			}
			got, err := again.Refile(acme, acmeMig, ids, "jane")
			if err != nil || !maps.Equal(got, moved) || readFile(t, src) != out || readFile(t, dst) != in {
				t.Fatal("retry changed move", got, err)
			}
		})
	}
}

func TestRefileHistory(t *testing.T) {
	s, dir := openStore(t)
	a := put(t, s, acme, sourced("First release on Monday", jane))
	b := sourced("Second release on Tuesday", bot)
	b.Challenges = []string{a.ID}
	b = put(t, s, acme, b)
	if err := s.Confirm(acme, b.ID, "owner"); err != nil {
		t.Fatal(err)
	}
	c := sourced("Third release on Friday", jane)
	c.Supersedes = []string{a.ID}
	c = put(t, s, acme, c)
	d := sourced("Withdraw second release", jane)
	d.Retracted = b.ID
	d = put(t, s, acme, d)
	e := sourced("Fourth release on Saturday", bot)
	e.Challenges = []string{c.ID}
	e = put(t, s, acme, e)
	if err := s.Reject(acme, e.ID, "owner"); err != nil {
		t.Fatal(err)
	}
	ids := []string{c.ID}
	before := readFile(t, s.path(acme))
	if _, err := s.Refile(acme, acmeMig, []string{d.ID}, "jane"); err == nil || !strings.Contains(err.Error(), c.ID) || readFile(t, s.path(acme)) != before {
		t.Fatal(err)
	}
	got, err := s.Refile(acme, acmeMig, ids, "jane")
	if err != nil || len(got) != 5 {
		t.Fatal(got, err)
	}
	var imported entry
	if err := json.Unmarshal([]byte(readFile(t, s.path(acmeMig))), &imported); err != nil {
		t.Fatal(err)
	}
	for i, line := range strings.Split(strings.TrimSpace(before), "\n") {
		var original entry
		if err := json.Unmarshal([]byte(line), &original); err != nil {
			t.Fatal(err)
		}
		moved := imported.Events[i].entry()
		if moved.Type != original.Type || moved.Author != original.Author || moved.RecordedAt != original.RecordedAt || moved.Outcome != original.Outcome || moved.ClaimID != got[original.ClaimID] {
			t.Fatal("event changed", i)
		}
	}
	s.Close()
	again, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	for id, want := range map[string]Standing{
		a.ID: {History: Superseded, By: got[c.ID]}, b.ID: {History: Retracted, By: got[d.ID]}, c.ID: {Live: true}, d.ID: {History: Retraction}, e.ID: {History: Rejected},
	} {
		if _, st, ok, err := again.Lookup(acme, id); err != nil || !ok || st.History != Refiled || st.By != acmeMig.String()+"#"+got[id] {
			t.Fatal(id, st, err)
		}
		if _, st, ok, err := again.Lookup(acmeMig, got[id]); err != nil || !ok || st != want {
			t.Fatal(id, st, err)
		}
	}
	if retry, err := again.Refile(acme, acmeMig, ids, "jane"); err != nil || !maps.Equal(retry, got) {
		t.Fatal(retry, err)
	}
	if next, err := again.Refile(acmeMig, acmeAPI, []string{got[c.ID]}, "jane"); err != nil || len(next) != 5 {
		t.Fatal(next, err)
	}
}

func TestRefileLegacyProposal(t *testing.T) {
	s, _ := openStore(t)
	c := sourced("Migration requires a freeze", bot)
	c.Quote = ""
	c.ID = IDOf(acme, c)
	l, err := s.log(acme, true)
	if err != nil {
		t.Fatal(err)
	}
	if err := l.write(typeClaim, c); err != nil {
		t.Fatal(err)
	}
	s.Close()
	other := sourced(c.Text, jane)
	put(t, s, acmeMig, other)
	ids, err := s.Refile(acme, acmeMig, []string{c.ID}, "jane")
	if err != nil {
		t.Fatal(err)
	}
	moved, st, _, err := s.Lookup(acmeMig, ids[c.ID])
	if err != nil || !st.Pending || moved.Quote != "" || moved.RefiledFrom != c.ID {
		t.Fatal(moved, st, err)
	}
	if err := s.Check(acmeMig, moved); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := s.Append(acmeMig, moved); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
}

func TestRefileConcurrent(t *testing.T) {
	for _, mode := range []string{"same", "different", "opposite"} {
		t.Run(mode, func(t *testing.T) {
			s, _ := openStore(t)
			a := put(t, s, acmeMig, sourced("Migration starts Monday", jane))
			b := put(t, s, acmeAPI, sourced("API starts Friday", jane))
			from, to, id := acmeMig, acmeAPI, a.ID
			if mode == "different" {
				to = orderShop
			}
			if mode == "opposite" {
				from, to, id = acmeAPI, acmeMig, b.ID
			}
			var wg sync.WaitGroup
			var first, second error
			start := make(chan struct{})
			wg.Go(func() { <-start; _, first = s.Refile(acmeMig, acmeAPI, []string{a.ID}, "jane") })
			wg.Go(func() { <-start; _, second = s.Refile(from, to, []string{id}, "jane") })
			close(start)
			wg.Wait()
			if mode == "different" {
				if (first == nil) == (second == nil) || !errors.Is(errors.Join(first, second), ErrInvalid) {
					t.Fatal(first, second)
				}
			} else if first != nil || second != nil {
				t.Fatal(first, second)
			}
			s.Close()
			counts := map[string]int{}
			for _, ns := range []Namespace{acmeMig, acmeAPI, orderShop} {
				live, err := s.Live(ns)
				if err != nil {
					t.Fatal(err)
				}
				for c := range live {
					counts[c.Text]++
				}
			}
			if counts[a.Text] != 1 || counts[b.Text] != 1 {
				t.Fatal(counts)
			}
		})
	}
}

func TestRefileSameContent(t *testing.T) {
	s, _ := openStore(t)
	c := sourced("The migration starts next week", bot)
	old := put(t, s, acme, c)
	existing := put(t, s, acmeMig, c)
	if err := s.Confirm(acmeMig, existing.ID, "owner"); err != nil {
		t.Fatal(err)
	}
	ids, err := s.Refile(acme, acmeMig, []string{old.ID}, "owner")
	if err != nil {
		t.Fatal(err)
	}
	if _, st, _, err := s.Lookup(acmeMig, ids[old.ID]); err != nil || !st.Pending || ids[old.ID] == existing.ID {
		t.Fatal(st, err)
	}
	if _, st, _, err := s.Lookup(acmeMig, existing.ID); err != nil || !st.Live {
		t.Fatal(st, err)
	}
}

func TestRefileRefusalWritesNothing(t *testing.T) {
	s, _, a, b, c := refileFixture(t)
	if _, err := s.Refile(acme, acmeAPI, []string{a.ID}, "owner"); err != nil {
		t.Fatal(err)
	}
	put(t, s, acmeMig, sourced("Existing customer claim", jane))
	path, dst := s.path(acme), s.path(acmeMig)
	before, other := readFile(t, path), readFile(t, dst)
	for _, ids := range [][]string{{b.ID, c.ID, "unknown"}, {b.ID, c.ID, a.ID}} {
		_, planErr := s.CheckRefile(acme, acmeMig, ids, "owner")
		_, err := s.Refile(acme, acmeMig, ids, "owner")
		if !errors.Is(err, ErrInvalid) || !errors.Is(planErr, ErrInvalid) || err.Error() != planErr.Error() {
			t.Fatal(err, planErr)
		}
		if readFile(t, path) != before || readFile(t, dst) != other {
			t.Fatal("refusal wrote a log")
		}
	}
}

func TestRefileLineLimit(t *testing.T) {
	s, _ := openStore(t)
	var ids []string
	for _, prefix := range []string{"Monday", "Tuesday"} {
		c := sourced(prefix+strings.Repeat("x", maxLine/4), jane)
		ids = append(ids, put(t, s, acme, c).ID)
	}
	before, err := os.Stat(s.path(acme))
	if err != nil {
		t.Fatal(err)
	}
	for _, move := range []func(Namespace, Namespace, []string, string) (map[string]string, error){s.CheckRefile, s.Refile} {
		if _, err := move(acme, acmeMig, ids, "owner"); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "16 MiB") {
			t.Fatal(err)
		}
		if after, err := os.Stat(s.path(acme)); err != nil || after.Size() != before.Size() {
			t.Fatal("origin changed", err)
		}
		if _, err := os.Stat(s.path(acmeMig)); !os.IsNotExist(err) {
			t.Fatal("destination created")
		}
	}
}

// TestRefileStreamsHistory bounds allocations below the size of the skipped text.
func TestRefileStreamsHistory(t *testing.T) {
	s, _ := openStore(t)
	a := put(t, s, acme, sourced("Small selected claim", jane))
	const size = 128 << 10
	for i := range 32 {
		c := sourced(fmt.Sprintf("Skipped %d ", i)+strings.Repeat("x", size), bot)
		c = put(t, s, acme, c)
		if err := s.Reject(acme, c.ID, "owner"); err != nil {
			t.Fatal(err)
		}
	}
	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	got, err := s.Refile(acme, acmeMig, []string{a.ID}, "owner")
	runtime.ReadMemStats(&after)
	if err != nil || len(got) != 1 || got[a.ID] == "" {
		t.Fatal(got, err)
	}
	allocated := after.TotalAlloc - before.TotalAlloc
	t.Logf("allocated %d bytes to move one claim past %d bytes of unrelated text", allocated, 64*size)
	if allocated >= 64*size {
		t.Fatal("allocated the size of the skipped bodies")
	}
}

func TestRefileRefusalLeavesUnfinishedLines(t *testing.T) {
	s, _ := openStore(t)
	a := put(t, s, acme, sourced("First release on Monday", jane))
	put(t, s, acmeMig, sourced("Another release on Friday", jane))
	s.Close()
	files := map[string]string{}
	for _, ns := range []Namespace{acme, acmeMig} {
		path := s.path(ns)
		files[path] = readFile(t, path) + "{"
		writeFile(t, path, files[path])
	}
	if _, err := s.Refile(acme, acmeMig, []string{a.ID, "unknown"}, "owner"); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	for path, before := range files {
		if readFile(t, path) != before {
			t.Fatal("refusal changed", path)
		}
	}
}

func TestRefileNamedHistoryAndLaterCorrection(t *testing.T) {
	s, _ := openStore(t)
	rejected := put(t, s, acme, sourced("This proposal was rejected", bot))
	if err := s.Reject(acme, rejected.ID, "owner"); err != nil {
		t.Fatal(err)
	}
	live := put(t, s, acme, sourced("Initial release on Monday", jane))
	ids := []string{rejected.ID, live.ID}
	moved, err := s.Refile(acme, acmeMig, ids, "owner")
	if err != nil {
		t.Fatal(err)
	}
	correction := sourced("Updated release on Tuesday", jane)
	correction.Supersedes = []string{moved[live.ID]}
	correction = put(t, s, acmeMig, correction)
	s.Close()
	before := readFile(t, s.path(acmeMig))
	again, err := s.Refile(acme, acmeMig, ids, "owner")
	if err != nil || !maps.Equal(moved, again) || readFile(t, s.path(acmeMig)) != before {
		t.Fatal(again, err)
	}
	if _, st, _, err := s.Lookup(acmeMig, moved[live.ID]); err != nil || st.History != Superseded || st.By != correction.ID {
		t.Fatal(st, err)
	}
	if _, st, _, err := s.Lookup(acmeMig, moved[rejected.ID]); err != nil || st.History != Rejected {
		t.Fatal(st, err)
	}
}

// Opening an origin checks only its last move, so a host that refiled to many
// namespaces does not hold them all in memory.
func TestRefileOpenChecksOnlyTheLastMove(t *testing.T) {
	s, dir := openStore(t)
	for i := range 5 {
		c := put(t, s, acme, sourced(fmt.Sprintf("ACME runs OrderApp release %d", i), jane))
		to := Namespace{Org: "acme", Engagement: fmt.Sprintf("release-%d", i)}
		if _, err := s.Refile(acme, to, []string{c.ID}, "jane"); err != nil {
			t.Fatal(err)
		}
	}
	s.Close()
	again, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	liveIn(t, again, acme)
	var open []string
	for ns := range again.logs.Range {
		open = append(open, ns.(Namespace).String())
	}
	slices.Sort(open)
	if want := []string{"acme", "acme/release-4"}; !slices.Equal(open, want) {
		t.Fatalf("open namespaces %v, want %v", open, want)
	}
}

// An import that fails in a running process is written before the next move
// out of the same origin, because only the last move is checked at open.
func TestRefileRetriesAFailedImportBeforeTheNextMove(t *testing.T) {
	s, dir := openStore(t)
	first := put(t, s, acme, sourced("The migration starts on 2026-11-03", jane))
	second := put(t, s, acme, sourced("The warehouse API is REST over HTTPS", jane))
	put(t, s, acmeMig, sourced("The cutover needs a freeze of two days", jane))
	dst, err := s.log(acmeMig, false)
	if err != nil {
		t.Fatal(err)
	}
	dst.f.Close() // the disk refuses the import
	if _, err := s.Refile(acme, acmeMig, []string{first.ID}, "jane"); err == nil {
		t.Fatal("refile with a closed destination succeeded")
	}
	if dst.f, err = os.OpenFile(s.path(acmeMig), os.O_RDWR|os.O_APPEND, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Refile(acme, acmeAPI, []string{second.ID}, "jane"); err != nil {
		t.Fatal(err)
	}
	s.Close()
	again, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	if got := liveIn(t, again, acmeMig); !slices.Contains(got, "acme/migration:"+first.Text) {
		t.Fatalf("first move lost: %v", got)
	}
}

func TestCheckRefusesRefiledFrom(t *testing.T) {
	s, _ := openStore(t)
	c := sourced("The migration starts on 2026-11-03", jane)
	if err := s.Check(acmeMig, c); err != nil {
		t.Fatalf("valid claim refused: %v", err)
	}
	c.RefiledFrom = strings.Repeat("a", 64)
	if err := s.Check(acmeMig, c); !errors.Is(err, ErrInvalid) {
		t.Fatalf("Check accepted refiled_from: %v", err)
	}
}
