package claim_test

import (
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/nogo/knotenpunkt/claim"
	"github.com/nogo/knotenpunkt/decide"
)

// TestLiveScale compares E5 candidates with the same candidates judged by Qwen.
// Distractors vary by identifier. This measures scale on an easy synthetic task.
func TestLiveScale(t *testing.T) {
	judge := localJudge(t)
	if os.Getenv("KNOTENPUNKT_EMBED_URL") == "" {
		t.Skip("set KNOTENPUNKT_EMBED_URL and KNOTENPUNKT_EMBED_MODEL")
	}
	embed := decide.Client{BaseURL: os.Getenv("KNOTENPUNKT_EMBED_URL"), Model: os.Getenv("KNOTENPUNKT_EMBED_MODEL"), HTTP: judge.HTTP}
	store, err := claim.OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ns := claim.Namespace{Org: "example"}
	add := func(text string) string {
		c, err := store.Append(ns, claim.Claim{Author: claim.Author{Kind: claim.User, ID: "tester"}, Trust: claim.Position, Text: text, AsOf: "2026-01-01"})
		if err != nil {
			t.Fatal(err)
		}
		return c.ID
	}
	qs := []struct{ q, id string }{
		{"Wann müssen Rechnungen bezahlt werden?", add("Invoices are payable within thirty days.")},
		{"Which city goes first?", add("The rollout begins in Hamburg because it handles the fewest orders.")},
		{"When do we debit the card?", add("Card payments are captured at shipment.")},
		{"What is the monthly hosting cost?", ""},
	}
	count := 3
	for _, n := range []int{100, 1000, 10000} {
		for count < n {
			add(fmt.Sprintf("Inventory report %d lists %d crates in the loading area.", count, count%50))
			count++
		}
		view, err := store.Snapshot(ns, claim.Cutoff{})
		if err != nil {
			t.Fatal(err)
		}
		start := time.Now()
		idx, err := embed.Index(t.Context(), view, 32<<20)
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("%d claims: index %s vectors %d bytes", n, time.Since(start), idx.VectorBytes())
		for _, q := range qs {
			start = time.Now()
			got, err := idx.Nearest(t.Context(), q.q, 5)
			if err != nil {
				t.Fatal(err)
			}
			nearest := time.Since(start)
			hit := false
			for _, fact := range got {
				if fact.ID == q.id {
					hit = true
				}
			}
			start = time.Now()
			chosen, err := judge.EvidenceFrom(t.Context(), idx, q.q, 5)
			if err != nil {
				t.Fatal(err)
			}
			correct := len(chosen) == 0 && q.id == "" || len(chosen) == 1 && chosen[0].ID == q.id
			if !correct || q.id != "" && !hit {
				t.Errorf("%d claims: missed %q or returned off-target evidence", n, q.q)
			}
			t.Logf("%s E5 hit=%v %v, E5+judge exact=%v %v", q.q, hit, nearest, correct, time.Since(start))
		}
	}
}

// TestLiveIndexedEvidence checks whether the 32 nearest claims retain the
// evidence required by the original questions.
func TestLiveIndexedEvidence(t *testing.T) {
	judge := localJudge(t)
	if os.Getenv("KNOTENPUNKT_EMBED_URL") == "" {
		t.Skip("set KNOTENPUNKT_EMBED_URL and KNOTENPUNKT_EMBED_MODEL")
	}
	embed := decide.Client{BaseURL: os.Getenv("KNOTENPUNKT_EMBED_URL"), Model: os.Getenv("KNOTENPUNKT_EMBED_MODEL"), HTTP: judge.HTTP}
	indexes := map[claim.Namespace]*decide.Index{}
	claim.RunRetrievalOracle(t, func(s *claim.Store, ns claim.Namespace, q string, limit int, _ ...string) ([]claim.Match, error) {
		if indexes[ns] == nil {
			v, err := s.Snapshot(ns, claim.Cutoff{})
			if err != nil {
				return nil, err
			}
			for i := v.Len(); i < 100; i++ {
				if _, err := s.Append(ns, claim.Claim{Author: claim.Author{Kind: claim.User, ID: "tester"}, Trust: claim.Position, Text: fmt.Sprintf("Inventory report %d lists %d crates in the loading area.", i, i%50), AsOf: "2026-01-01"}); err != nil {
					return nil, err
				}
			}
			v, err = s.Snapshot(ns, claim.Cutoff{})
			if err != nil {
				return nil, err
			}
			indexes[ns], err = embed.Index(t.Context(), v, 1<<20)
			if err != nil {
				return nil, err
			}
		}
		got, err := judge.EvidenceFrom(t.Context(), indexes[ns], q, 32)
		if err != nil {
			return nil, err
		}
		var matches []claim.Match
		for _, c := range got {
			matches = append(matches, claim.Match{Claim: c})
		}
		return matches, nil
	})
}
