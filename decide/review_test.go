package decide

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/nogo/knotenpunkt/claim"
)

// reviewStore starts a clean vault for a review scenario.
func reviewStore(t *testing.T) *claim.Store {
	t.Helper()
	s, err := claim.OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

// reviewFact provides an attributed source for a fact or a proposal.
func reviewFact(text string, kind claim.AuthorKind) claim.Claim {
	return claim.Claim{Author: claim.Author{Kind: kind, ID: "tester"}, Trust: claim.Sourced, Text: text, AsOf: "2026-01-01", Source: &claim.Source{System: "notes", Ref: "invoice"}, Quote: text}
}

// TestReviewChecksChallengesOutsideRanking also checks opposition links in both directions.
func TestReviewChecksChallengesOutsideRanking(t *testing.T) {
	s := reviewStore(t)
	ns := claim.Namespace{Org: "example"}
	a, err := s.Append(ns, reviewFact("Invoices are due in 14 days.", claim.User))
	if err != nil {
		t.Fatal(err)
	}
	b := reviewFact("Invoices are due in 30 days.", claim.User)
	b.Challenges = []string{a.ID}
	b, err = s.Append(ns, b)
	if err != nil {
		t.Fatal(err)
	}
	v, err := s.Snapshot(ns, claim.Cutoff{})
	if err != nil {
		t.Fatal(err)
	}
	var facts []claim.Claim
	for f := range v.Claims() {
		facts = append(facts, f)
	}
	for i := range facts {
		r := assemble(v, facts[i:i+1], func(src claim.Source) bool { return src.Ref == "invoice" })
		if r.Coverage != Contested || len(r.Conflicts) != 1 || r.Conflicts[0].ID != facts[1-i].ID || len(r.Moved) != 1 || r.Moved[0] != facts[i].ID {
			t.Fatalf("review: %+v", r)
		}
	}
	if r := assemble(v, facts, nil); r.Coverage != Contested || len(r.Conflicts) != 0 {
		t.Fatal("opponents were duplicated or missed")
	}
}

// TestReviewKeepsUncertainEvidence checks the conservative fallback without a model.
func TestReviewKeepsUncertainEvidence(t *testing.T) {
	c, _ := fakeServer(t, map[string]float64{"A": 0.55, "B": 0.45}, http.StatusOK)
	f := reviewFact("Red invoices are due in January.", claim.User)
	r, err := c.assess(t.Context(), claim.View{}, "When?", []claim.Claim{f}, nil)
	if err != nil || r.Coverage != Incomplete || len(r.Evidence) != 1 {
		t.Fatalf("uncertain review %v %v", r, err)
	}
	for _, trust := range []claim.Trust{claim.Sourced, claim.Unverified} {
		f.Trust = trust
		r, err := (&Client{}).assess(t.Context(), claim.View{}, "When?", []claim.Claim{f}, func(claim.Source) bool { return trust == claim.Sourced })
		if err != nil || r.Coverage != Incomplete {
			t.Fatalf("unsafe review %v %v", r, err)
		}
	}
}

// TestLearning checks the complete transition with a deterministic selector.
func TestLearning(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Logprobs bool
			Messages []struct{ Content string }
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		if req.Logprobs {
			fmt.Fprint(w, `{"choices":[{"logprobs":{"content":[{"top_logprobs":[{"token":"A","logprob":0}]}]}}]}`)
			return
		}
		answer := "[]"
		if strings.Contains(req.Messages[1].Content, "42 EUR") {
			answer = "[2]"
		}
		fmt.Fprintf(w, `{"choices":[{"finish_reason":"stop","message":{"content":%q}}]}`, answer)
	}))
	defer srv.Close()
	checkLearning(t, &Client{BaseURL: srv.URL})
}

// TestLiveLearning measures the same gap before proposal and after confirmation.
func TestLiveLearning(t *testing.T) {
	if os.Getenv("KNOTENPUNKT_LIVE") != "1" {
		t.Skip("requires local model")
	}
	checkLearning(t, &Client{BaseURL: os.Getenv("KNOTENPUNKT_URL"), Model: os.Getenv("KNOTENPUNKT_MODEL"), HTTP: &http.Client{Timeout: 90 * time.Second}})
}

// checkLearning repeats the exact question across three snapshots without auto-confirmation.
func checkLearning(t *testing.T, c *Client) {
	t.Helper()
	s := reviewStore(t)
	ns := claim.Namespace{Org: "example"}
	if _, err := s.Append(ns, reviewFact("The hosting provider issues invoices on Fridays.", claim.User)); err != nil {
		t.Fatal(err)
	}
	ask := func(ctx context.Context, want Coverage, id string) {
		t.Helper()
		v, err := s.Snapshot(ns, claim.Cutoff{})
		if err != nil {
			t.Fatal(err)
		}
		r, err := c.Review(ctx, v, "What is the monthly hosting cost?", nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("coverage %s, evidence %d", r.Coverage, len(r.Evidence))
		if r.Coverage != want || id != "" && (len(r.Evidence) != 1 || r.Evidence[0].ID != id) {
			t.Fatalf("want %s with %q", want, id)
		}
	}
	ask(t.Context(), Missing, "")
	p, err := s.Append(ns, reviewFact("Hosting costs 42 EUR per month.", claim.Proposer))
	if err != nil {
		t.Fatal(err)
	}
	ask(t.Context(), Missing, "")
	if err := s.Confirm(ns, p.ID, "owner"); err != nil {
		t.Fatal(err)
	}
	ask(t.Context(), Sufficient, p.ID)
}

// TestReviewFromFindsHiddenOpponent checks that the index cannot filter out a dispute.
func TestReviewFromFindsHiddenOpponent(t *testing.T) {
	s := reviewStore(t)
	ns := claim.Namespace{Org: "example"}
	a, err := s.Append(ns, reviewFact("Invoices are due in 14 days.", claim.User))
	if err != nil {
		t.Fatal(err)
	}
	b := reviewFact("Invoices are due in 30 days.", claim.User)
	b.Challenges = []string{a.ID}
	b, err = s.Append(ns, b)
	if err != nil {
		t.Fatal(err)
	}
	v, err := s.Snapshot(ns, claim.Cutoff{})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/embeddings" {
			fmt.Fprint(w, `{"data":[{"index":0,"embedding":[1,0]}]}`)
			return
		}
		var req struct{ Messages []struct{ Content string } }
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		if len(req.Messages) != 2 || strings.Contains(req.Messages[1].Content, "30 days") {
			t.Error("wrong ranked candidates")
		}
		fmt.Fprint(w, `{"choices":[{"finish_reason":"stop","message":{"content":"[1]"}}]}`)
	}))
	defer srv.Close()
	c := Client{BaseURL: srv.URL}
	idx := Index{view: v, embed: c, vectors: []float32{1, 0, 0, 1}, width: 2}
	got, err := c.ReviewFrom(t.Context(), &idx, "When are invoices due?", 1, nil)
	if err != nil || got.Coverage != Contested || len(got.Evidence) != 1 || got.Evidence[0].ID != a.ID || len(got.Conflicts) != 1 || got.Conflicts[0].ID != b.ID {
		t.Fatalf("review: %v %v", got, err)
	}
}
