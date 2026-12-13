package claim_test

import (
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/nogo/knotenpunkt/claim"
	"github.com/nogo/knotenpunkt/decide"
)

// TestLiveEvidence measures selection over the complete readable live set.
func TestLiveEvidence(t *testing.T) {
	if os.Getenv("KNOTENPUNKT_LIVE") != "1" {
		t.Skip("set KNOTENPUNKT_LIVE=1, KNOTENPUNKT_URL and KNOTENPUNKT_MODEL")
	}
	client := decide.Client{BaseURL: os.Getenv("KNOTENPUNKT_URL"), Model: os.Getenv("KNOTENPUNKT_MODEL"), HTTP: &http.Client{Timeout: 90 * time.Second}}
	claim.RunRetrievalOracle(t, func(s *claim.Store, ns claim.Namespace, question string, _ int, _ ...string) ([]claim.Match, error) {
		facts, err := client.Evidence(t.Context(), s, ns, question)
		if err != nil {
			return nil, err
		}
		var got []claim.Match
		for _, fact := range facts {
			got = append(got, claim.Match{Claim: fact})
		}
		return got, nil
	})
}
