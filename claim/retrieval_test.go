package claim

import (
	"slices"
	"strings"
	"testing"
)

const retrievalLimit = 5

// Questions name evidence by synthetic fixture ID. An empty need means the
// readable claims cannot answer. Extra evidence helps but is not necessary.
type retrievalQuestion struct {
	group                        string
	ns                           Namespace
	text, need, extra, forbidden string
}

var payments = Namespace{Org: "orderapp", Engagement: "payments"}
var payroll = Namespace{Org: "globex", Engagement: "payroll"}

var retrievalQuestions = []retrievalQuestion{
	{"direct", acmeMig, "What is the migration budget?", "c-am02x", "", "c-am02"},
	{"direct", acmeMig, "When does the warehouse migration start?", "c-am01", "", "c-pa1"},
	{"direct", payments, "What credit score qualifies for invoice payment?", "c-op03", "", ""},
	{"direct", payments, "What share of completed orders use PayPal across all markets?", "c-op14", "", ""},
	{"direct", payroll, "Wann werden die Stammdaten übertragen?", "c-gp02", "", ""},

	{"paraphrase", acmeMig, "Which city goes first and why?", "c-am05", "", ""},
	{"paraphrase", acmeMig, "How long can auditors consult the previous platform?", "c-am11", "", ""},
	{"paraphrase", payments, "When do we debit the buyer's credit card?", "c-op06", "", ""},
	{"paraphrase", payments, "What happens if the first charge fails?", "c-op15", "", ""},
	{"paraphrase", payroll, "Woran erkennen wir eine Person eindeutig?", "c-gp10", "", ""},

	{"translation", acmeMig, "Wer ist Sponsor der Migration?", "c-am13", "", ""},
	{"translation", acmeMig, "Wie lange darf der Betrieb pro Standort ausfallen?", "c-am07", "", ""},
	{"translation", payments, "Wann braucht eine Erstattung eine zweite Freigabe?", "c-op07", "", ""},
	{"translation", payroll, "How much notice must the works council receive?", "c-gd09", "", ""},
	{"translation", payroll, "What happens when a delta file fails validation?", "c-gp15", "", ""},

	{"context", acmeMig, "Why start in Hamburg and what scanner risk does that introduce?", "c-am05 c-am12", "c-am06", ""},
	{"context", acmeMig, "What is the main migration risk and how did it affect the budget?", "c-am06 c-am02x", "c-am12", "c-am02"},
	{"context", payments, "Who qualifies for invoice payment and when is it due?", "c-op03 c-op10x", "c-op01", "c-op10"},
	{"context", payments, "How popular is invoice payment in Germany and why drop it in Austria?", "c-oc10 c-op12", "", ""},
	{"context", payroll, "Wann kommt die spanische Gesellschaft laut Plan dazu und welches Argument spricht dagegen?", "c-gp08 c-gp12", "", ""},

	{"history", acmeMig, "What was the migration budget on 2026-09-01?", "c-am02", "", ""},
	{"history", acmeMig, "How much did the scanner firmware increase the migration budget?", "c-am02 c-am02x", "", ""},
	{"history", payments, "How many days did customers originally have to pay invoices?", "c-op10", "", ""},
	{"history", payments, "How did the invoice payment term change?", "c-op10 c-op10x", "", ""},
	{"history", payroll, "Von welchem Monat auf welchen wechselten die Daten für den ersten Testabrechnungslauf?", "c-gp11 c-gp11x", "", ""},

	{"unknown", acmeMig, "Which URL path versions the warehouse API?", "", "", "c-aw01"},
	{"unknown", payments, "What percentage of orders are guest orders without an account?", "", "", "c-oc01"},
	{"unknown", acme, "What is the approved migration budget?", "", "", "c-am02x"},
	{"unknown", payroll, "When does the ACME warehouse migration start?", "", "", "c-am01"},
	{"unknown", payments, "What is the monthly hosting cost?", "", "", ""},
}

type retrievalScore struct {
	questions, complete, required, found, relevant, returned, empty, bytes int
}

// measure scores the returned IDs independently of their ranking algorithm.
func (s *retrievalScore) measure(q retrievalQuestion, got []string) {
	s.questions++
	if len(got) == 0 {
		s.empty++
	}
	need, extra := strings.Fields(q.need), strings.Fields(q.extra)
	s.required += len(need)
	s.returned += len(got)
	hits := 0
	for _, id := range got {
		if slices.Contains(need, id) {
			hits++
			s.relevant++
		} else if slices.Contains(extra, id) {
			s.relevant++
		}
	}
	s.found += hits
	if hits == len(need) && hits > 0 {
		s.complete++
	}
}

// TestRetrievalOracle measures quality and rejects invalid labels or unsafe results.
func TestRetrievalOracle(t *testing.T) {
	RunRetrievalOracle(t, (*Store).Recall)
}

// RunRetrievalOracle uses identical labels and limits for each retrieval strategy.
func RunRetrievalOracle(t *testing.T, retrieve func(*Store, Namespace, string, int, ...string) ([]Match, error)) map[string]*retrievalScore {
	store, ids := loadSynthetic(t)
	if len(ids) != 138 || len(retrievalQuestions) != 30 {
		t.Fatal("unexpected retrieval fixture size")
	}
	names := map[string]string{}
	for name, id := range ids {
		names[id] = name
	}
	groups := map[string]*retrievalScore{}
	var total retrievalScore
	for _, q := range retrievalQuestions {
		live, err := store.Live(q.ns)
		if err != nil {
			t.Fatal(err)
		}
		readable := map[string]bool{}
		for c := range live {
			if c.Namespace != q.ns && c.Namespace != (Namespace{Org: q.ns.Org}) {
				t.Fatalf("%s: unexpected namespace %s", q.text, c.Namespace)
			}
			readable[names[c.ID]] = true
		}
		if (q.need == "") != (q.group == "unknown") {
			t.Fatalf("%s: inconsistent answerability", q.text)
		}
		forbidden := strings.Fields(q.forbidden)
		seen := map[string]bool{}
		for _, id := range strings.Fields(q.need + " " + q.extra + " " + q.forbidden) {
			if ids[id] == "" || seen[id] {
				t.Fatalf("%s: invalid label %s", q.text, id)
			}
			seen[id] = true
			if slices.Contains(forbidden, id) {
				continue
			}
			if !readable[id] {
				_, st, ok, err := store.Lookup(q.ns, ids[id])
				if q.group != "history" || err != nil || !ok || st.History != Superseded {
					t.Fatalf("%s: inaccessible target %s", q.text, id)
				}
			}
		}
		matches, err := retrieve(store, q.ns, q.text, retrievalLimit)
		if err != nil {
			t.Fatal(err)
		}
		if len(matches) > retrievalLimit {
			t.Fatalf("%s: got %d matches", q.text, len(matches))
		}
		var got []string
		for _, m := range matches {
			id := names[m.Claim.ID]
			if !readable[id] || slices.Contains(forbidden, id) || slices.Contains(got, id) {
				t.Fatalf("%s: forbidden or duplicate result %q", q.text, id)
			}
			got = append(got, id)
			total.bytes += len(m.Claim.Text)
		}
		if groups[q.group] == nil {
			groups[q.group] = new(retrievalScore)
		}
		groups[q.group].measure(q, got)
		total.measure(q, got)
		t.Logf("%s: %s need [%s] got %v", q.group, q.text, q.need, got)
	}
	for _, group := range []string{"direct", "paraphrase", "translation", "context", "history", "unknown"} {
		s := groups[group]
		if s == nil || s.questions != 5 {
			t.Fatalf("expected five %s questions", group)
		}
		if group == "unknown" {
			t.Logf("unknown: %d/%d empty results", s.empty, s.questions)
			continue
		}
		t.Logf("%s: %d/%d complete, %d/%d required claims found", group, s.complete, s.questions, s.found, s.required)
	}
	t.Logf("top %d: recall %d/%d, precision %d/%d, %d bytes of claim text", retrievalLimit, total.found, total.required, total.relevant, total.returned, total.bytes)
	// Keep the original word overlap scores as floors while allowing improvements.
	if total.found < 20 || total.complete < 12 || total.relevant*91 < total.returned*23 {
		t.Error("retrieval fell below the word overlap baseline")
	}
	return groups
}

// BenchmarkRetrievalOracle cycles through the questions against an open store.
func BenchmarkRetrievalOracle(b *testing.B) {
	store, _ := loadSynthetic(b)
	b.ReportAllocs()
	i := 0
	for b.Loop() {
		q := retrievalQuestions[i%len(retrievalQuestions)]
		if _, err := store.Recall(q.ns, q.text, retrievalLimit); err != nil {
			b.Fatal(err)
		}
		i++
	}
}

// CheckHistoryQuestions scores the historical subset separately. Only this
// explicit query may return superseded evidence.
func CheckHistoryQuestions(t *testing.T, retrieve func(*Store, Namespace, string, string) ([]Version, error)) {
	store, ids := loadSynthetic(t)
	for _, q := range retrievalQuestions {
		if q.group != "history" {
			continue
		}
		// The caller supplies structured dates. The oracle has one dated query.
		through := ""
		if q.text == "What was the migration budget on 2026-09-01?" {
			through = "2026-09-01"
		}
		versions, err := retrieve(store, q.ns, q.text, through)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, v := range versions {
			for name, id := range ids {
				if id == v.Claim.ID {
					got = append(got, name)
				}
			}
		}
		want := strings.Fields(q.need)
		t.Logf("%s need %v got %v", q.text, want, got)
		slices.Sort(want)
		slices.Sort(got)
		if len(versions) != len(want) || !slices.Equal(got, want) {
			t.Errorf("incomplete or off-target evidence for %q", q.text)
		}
	}
}
