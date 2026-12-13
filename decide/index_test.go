package decide

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/nogo/knotenpunkt/claim"
)

// TestIndexPinsOrder checks reordered replies, normalization and isolation.
func TestIndexPinsOrder(t *testing.T) {
	store, err := claim.OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ns := claim.Namespace{Org: "example", Engagement: "red"}
	add := func(where claim.Namespace, text string) {
		if _, err := store.Append(where, claim.Claim{Author: claim.Author{Kind: claim.User, ID: "user"}, Text: text, AsOf: "2026-01-01", Trust: claim.Position}); err != nil {
			t.Fatal(err)
		}
	}
	add(ns, "First record")
	add(claim.Namespace{Org: "example"}, "Second record")
	add(claim.Namespace{Org: "example", Engagement: "blue"}, "Private record")
	v, err := store.Snapshot(ns, claim.Cutoff{})
	if err != nil {
		t.Fatal(err)
	}
	add(ns, "Later record")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var input struct{ Input []string }
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
			t.Error(err)
			return
		}
		switch strings.Join(input.Input, "|") {
		case "passage: First record|passage: Second record":
			w.Write([]byte(`{"data":[{"index":1,"embedding":[1,0]},{"index":0,"embedding":[20,20]}]}`))
		case "query: best":
			w.Write([]byte(`{"data":[{"index":0,"embedding":[1,0]}]}`))
		case "query: broken":
			w.Write([]byte(`{"data":[{"index":0,"embedding":[0,0]}]}`))
		default:
			t.Error("unexpected input")
		}
	}))
	defer srv.Close()
	c := Client{BaseURL: srv.URL}
	if _, err := c.Index(t.Context(), v, 15); !errors.Is(err, ErrIndexLimit) {
		t.Fatal("exceeded budget")
	}
	idx, err := c.Index(t.Context(), v, 16)
	if err != nil {
		t.Fatal(err)
	}
	got, err := idx.Nearest(t.Context(), "best", 1)
	if err != nil || len(got) != 1 || got[0].Text != "Second record" || idx.VectorBytes() != 16 {
		t.Fatalf("nearest %v %v", got, err)
	}
	if _, err := idx.Nearest(t.Context(), "broken", 1); err == nil {
		t.Fatal("accepted zero vector")
	}
}
