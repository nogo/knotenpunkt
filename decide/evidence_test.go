package decide

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/nogo/knotenpunkt/claim"
)

// TestEvidenceScope checks the data sent to the model and the original records returned.
func TestEvidenceScope(t *testing.T) {
	store, err := claim.OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ns := claim.Namespace{Org: "acme", Engagement: "test"}
	put := func(where claim.Namespace, text string, kind claim.AuthorKind, supersedes ...string) claim.Claim {
		t.Helper()
		fact, err := store.Append(where, claim.Claim{Text: text, AsOf: "2026-01-01", Trust: claim.Sourced, Source: &claim.Source{System: "notes", Ref: "private-ref"}, Quote: "private-quote", Author: claim.Author{ID: "private-author", Kind: kind}, Supersedes: supersedes})
		if err != nil {
			t.Fatal(err)
		}
		return fact
	}
	old := put(ns, "Obsolete rule", claim.User)
	local := put(ns, "Current rule", claim.User, old.ID)
	org := put(claim.Namespace{Org: "acme"}, "Parent rule", claim.User)
	put(ns, "Pending rule", claim.Proposer)
	put(claim.Namespace{Org: "acme", Engagement: "other"}, "Sibling rule", claim.User)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, err := io.ReadAll(io.LimitReader(r.Body, 16384))
		if err != nil {
			t.Error(err)
		}
		body := string(data)
		for _, word := range []string{"private-", "Obsolete", "Pending", "Sibling"} {
			if strings.Contains(body, word) {
				t.Errorf("request exposed %q", word)
			}
		}
		if !strings.Contains(body, `1. Current rule\n2. Parent rule\nQuestion: Which rules?`) {
			t.Error("wrong evidence prompt")
		}
		fmt.Fprint(w, `{"choices":[{"finish_reason":"stop","message":{"content":"[2,1]"}}]}`)
	}))
	defer srv.Close()
	client := Client{BaseURL: srv.URL}
	got, err := client.Evidence(t.Context(), store, ns, "Which rules?")
	if err != nil || len(got) != 2 || got[0].ID != org.ID || got[1].ID != local.ID || got[1].Source.Ref != "private-ref" {
		t.Fatalf("evidence = %v, %v", got, err)
	}
	put(ns, strings.Repeat("a", 8192), claim.User)
	if _, err := client.Evidence(t.Context(), store, ns, "Which rules?"); !errors.Is(err, ErrEvidenceLimit) {
		t.Fatalf("oversized request: %v", err)
	}
}

// TestSelectionRejectsInvalidEvidence distinguishes a valid abstention from a bad response.
func TestSelectionRejectsInvalidEvidence(t *testing.T) {
	for _, indices := range []string{"[]", "[1,1]", "[0]", "[-1]", "[7]", "null", "[1,2,3,4,5,6]", "oops"} {
		response := fmt.Sprintf(`{"choices":[{"finish_reason":"stop","message":{"content":%q}}]}`, indices)
		got, err := selected(strings.NewReader(response), make([]claim.Claim, 6))
		if (err == nil) != (indices == "[]") || len(got) != 0 {
			t.Errorf("%s: got %d claims, err %v", indices, len(got), err)
		}
	}
}

// TestHistoricalCutoff checks that later facts never reach the model.
func TestHistoricalCutoff(t *testing.T) {
	store, err := claim.OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ns := claim.Namespace{Org: "acme"}
	fact := claim.Claim{Author: claim.Author{Kind: claim.User, ID: "user"}, Trust: claim.Position, Text: "The early position", AsOf: "2026-01-01"}
	old, err := store.Append(ns, fact)
	if err != nil {
		t.Fatal(err)
	}
	fact.Text = "The later position"
	fact.AsOf = "2026-02-01"
	fact.Supersedes = []string{old.ID}
	replacement, err := store.Append(ns, fact)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(io.LimitReader(r.Body, 16384))
		if strings.Contains(string(data), "later") || !strings.Contains(string(data), "early") {
			t.Error("wrong cutoff")
		}
		fmt.Fprint(w, `{"choices":[{"finish_reason":"stop","message":{"content":"[1]"}}]}`)
	}))
	defer srv.Close()
	c := Client{BaseURL: srv.URL}
	got, err := c.HistoricalEvidence(t.Context(), store, ns, "What was the position?", old.AsOf)
	if err != nil || len(got) != 1 || got[0].Claim.ID != old.ID || got[0].SupersededBy != replacement.ID {
		t.Fatalf("history %v %v", got, err)
	}
}
