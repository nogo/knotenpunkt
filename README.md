# Knotenpunkt

**Investigate a question once. Keep the evidence so the next answer costs less.**

Knotenpunkt is a Go library for applications that need to remember facts people have checked.
Each fact is a **claim** with a trust label, an effective date and, when available, a source.

Suppose someone asks, “When is the invoice due?”
The contract says 14 days. A later amendment says 30.
Your application can show the current terms, recover the original terms and cite the source for each.
If two sources disagree, it can show the dispute before anyone acts on the answer.

## From question to reusable knowledge

```text
Question
   │
   ▼
Choose a namespace and a date
   │
   ▼
Retrieve claims ──► Review the evidence ──► Sufficient ──► Host answers with citations
                         │
                         ├── Contested ──► Show both sides for review
                         │
                         └── Missing or incomplete
                                      │
                                      ▼
                             Host checks a source
                                      │
                                      ▼
                              Propose a claim
                                      │
                              A person decides
                                │           │
                             Confirm      Reject
                                │           │
                          Live evidence   History only
                                │
                                ▼
                     Ask again with a fresh snapshot
```

The **host** is the application that embeds Knotenpunkt. It controls access, reads sources, investigates gaps and writes the answer.
Knotenpunkt stores claims, retrieves evidence and checks whether it covers the question.
Review never writes to the log.

## Try it without a model

Use Go 1.27.1 or later. The module uses only the Go standard library.
Save this example as `main.go` in a separate Go module that imports `github.com/nogo/knotenpunkt`.
Run `go run .` and type `yes` to confirm the invented proposal.
The example uses a temporary store and removes it on exit.

```go
package main

import (
	"fmt"
	"os"

	"github.com/nogo/knotenpunkt/claim"
)

func main() {
	dir, err := os.MkdirTemp("", "claims-*")
	if err != nil {
		panic(err)
	}
	defer os.RemoveAll(dir)
	store, err := claim.OpenStore(dir)
	if err != nil {
		panic(err)
	}
	defer store.Close()

	ns, err := claim.ParseNamespace("example/billing")
	if err != nil {
		panic(err)
	}
	const text = "Invoices are due within 14 days."
	p, err := store.Append(ns, claim.Claim{
		Text:   text,
		Quote:  text,
		Trust:  claim.Sourced,
		AsOf:   "2026-09-01",
		Source: &claim.Source{System: "contracts", Ref: "terms/4", Version: "1"},
		Author: claim.Author{Kind: claim.Proposer, ID: "assistant"},
	})
	if err != nil {
		panic(err)
	}

	fmt.Println(p.Quote, "Source", p.Source.Ref)
	fmt.Print("Confirm this claim? Type yes to confirm: ")
	var answer string
	if _, err := fmt.Scanln(&answer); err != nil || answer != "yes" {
		return
	}
	if err := store.Confirm(ns, p.ID, "reviewer"); err != nil {
		panic(err)
	}

	view, err := store.Snapshot(ns, claim.Cutoff{})
	if err != nil {
		panic(err)
	}
	for _, hit := range view.Recall("When are invoices due?", 5) {
		fmt.Println(hit.Claim.Text, hit.Claim.Source.Ref)
	}
}
```

A proposal waits in `store.Proposals(ns)` until a person calls `Confirm` or `Reject`.
A person can record a claim directly with `claim.User`. The host authenticates the person.
A proposal with a source must quote it. The host checks that the quote matches the source.

## Ask about the right moment

A **snapshot** fixes the set of claims for one read. Suppose the amendment took effect on September 10 and a reviewer confirmed it on September 15.

| Question | Pass to `store.Snapshot(ns, cutoff)` | Terms |
|---|---|---|
| What are the current terms? | `claim.Cutoff{}` | 30 days |
| What applied on September 5? | `claim.Cutoff{Effective: "2026-09-05"}` | 14 days |
| What applied on September 12, given today's evidence? | `claim.Cutoff{Effective: "2026-09-12"}` | 30 days |
| What had we confirmed by September 12? | `claim.Cutoff{Known: instant}` with a `time.Time` on September 12 | 14 days |

Both cutoffs include their endpoints. Combine them to ask what a reviewer knew about a particular date.
Historical reads use today's access boundaries. A move preserves the original event times.

Use `store.Versions(ns, limit)` to compare live and superseded claims.
For model selection across versions, call `judge.HistoricalEvidence(ctx, store, ns, question, "")`.
Pass an effective date as the last argument to select from a single historical snapshot.

## Choose a retrieval method

| Method | When to use it | Limitation |
|---|---|---|
| `view.Recall(question, 5)` | Fast offline lookup | Counts shared words. Different wording can hide a fact. |
| `judge.EvidenceIn(ctx, view, question)` | Select up to five claims across languages and paraphrases | Sends the question and all claim texts to a model. |
| `judge.Review(ctx, view, question, moved)` | Check evidence, trust, disputes and source changes | May need a second model call to assess coverage. |
| `judge.ReviewFrom(ctx, index, question, 32, moved)` | Review a shortlist from a larger snapshot | The shortlist can omit evidence. |

Configure `judge` as a `decide.Client` with a trusted local endpoint and model.
Set a deadline on `ctx`. Selection uses structured JSON output. Coverage assessment uses token probabilities.
If the host cannot check source changes, pass `nil` for `moved`.
Otherwise supply a `func(claim.Source) bool` that returns true when the source has changed.

Full selection accepts up to 32 claims and 8,192 bytes for the numbered texts and question.
If either limit fails, it returns `decide.ErrEvidenceLimit`.
For larger views, configure a second client for multilingual E5.
Build the index with `index, err := embed.Index(ctx, view, 32<<20)` and check the error.
This example budgets 32 MiB for vectors. The index also retains its snapshot.
Discard it after writes or access changes. The model's byte limit still applies to shortlisted claims.

### Act on the review

| `review.Coverage` | Host action |
|---|---|
| `decide.Sufficient` | Cite `review.Evidence`. Preserve the source and trust of each claim. |
| `decide.Incomplete` | Inspect `review.Moved`, verify uncertain facts and investigate missing parts. |
| `decide.Contested` | Show the evidence alongside `review.Conflicts`. Check `MoreConflicts` for overflow. |
| `decide.Missing` | Try another search or check a source. The selector may have missed a fact. |

A judgment applies only to the evidence the model saw.
For direct challenges, review checks the entire snapshot in both directions, including claims outside the shortlist.

## Maintain the evidence

- **Correct** a fact by appending a new claim with `Supersedes: []string{oldID}`. A later correction never revives the original.
- **Dispute** a claim with `Challenges`. **Withdraw** a claim with `Retracted`. A retraction never becomes live.
- **Review** waiting proposals, disputes, changed sources and old unverified claims with `store.Due(ns, query)`. This requires no model.
- **Retry** an identical append safely. The namespace and content determine the ID. A historical repeat returns a `*claim.HistoryError`.

| Trust | Meaning | Required evidence |
|---|---|---|
| `committed` | A party made a commitment | Party and source |
| `sourced` | A source states it | Source |
| `derived` | An inference from other facts | Source |
| `position` | Someone's view | Source optional |
| `unverified` | Awaiting verification | Source optional |
| `contested` | Disputes another claim | Source and challenge link |

## Storage and privacy

One writing process owns the store. Knotenpunkt keeps an append-only JSONL log per namespace.
The log is authoritative. The host can rebuild snapshots and indexes from it.

A **namespace** names an organization or one engagement within it.
An engagement reads its own claims and the organization's claims. It cannot read a sibling's claims.
The host decides who can open each namespace. Use `claim.Cite(ns, id)` when a new claim cites a fact across boundaries.
Use `Refile` to correct a filing mistake for a whole connected chain.

Only configure endpoints authorized to receive the question and the claims they process.
Keep private data on its machine. Knotenpunkt does not ingest documents or synchronize stores.

## Check the results

On invented English and German questions, word matching retrieved all required facts for 12 of 20 current questions.
Full model selection reached 19 of 20. Separate historical queries retrieved the expected evidence for all five past questions.
These tests measure evidence selection. They do not measure the quality of a host's final answer.

- [Retrieval, scale and learning tests](docs/research/2026-12-13-retrieval.md) include commands, costs and limitations.
- [Contradiction experiments](docs/research/2026-10-26-intake-and-gate.md) explain why word matching can miss disputes.
- [Project goals](docs/project.md) explain the intended outcome. [Decisions](docs/decisions.md) record trade-offs. [History](docs/history.md) explains earlier attempts.

The Go API is still evolving. Run `mise run check` for local verification.
