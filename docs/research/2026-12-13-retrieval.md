# Does a confirmed claim help answer the next question?

**One synthetic question went from missing to sufficient only after confirmation.**
The test asked about monthly hosting costs. At first the store held only the invoicing schedule.
A proposal supplied the price. While it waited, the model still found no answer.
After confirmation, the model selected exactly the new claim.

This test checks the effect of human confirmation on retrieval. It does not measure time saved in daily use.

## Which questions found enough evidence?

The [retrieval oracle](../../claim/retrieval_test.go) defines 30 questions against 138 invented records.
A question counts as complete when the result contains every required claim.
Additional claims can lower precision. The labels still need independent human review.

| Required evidence | Word overlap | Full selection | Indexed selection |
|---|---:|---:|---:|
| Direct wording | 5/5 | 5/5 | 5/5 |
| Paraphrase | 0/5 | 4/5 | 4/5 |
| Another language | 2/5 | 5/5 | 4/5 |
| Several supporting claims | 5/5 | 5/5 | 4/5 |
| **Complete current answers** | **12/20** | **19/20** | **17/20** |
| Empty result when evidence was absent | 2/5 | 5/5 | 5/5 |

Word overlap and full selection used the original views. The indexed run added inventory reports to reach 100 claims per view.
It ranked texts with multilingual E5 small FP32 and let Qwen3.6-35B-A3B choose from the nearest 32.
All three methods returned at most five claims. The indexed run had more distractors, so the scores do not isolate the effect of ranking.

On the original views, limiting the model to five E5 candidates yielded only 13 complete current answers.
Use full selection when the view fits. A fast shortlist can leave out one half of an answer.

## What changed over time?

The remaining five questions require earlier versions. Current views could not supply all the evidence for any of them.
Explicit historical retrieval returned exactly the required claims for all five.

For one dated question the model selected both budgets. Filtering out later facts still left the earlier amount marked as superseded.
The model then selected neither. Replaying the log to the effective date and identifying that date in the prompt recovered the original amount.
Use a snapshot for a point in time and versions for comparisons.

## What does a larger view cost?

The [scale test](../../claim/scale_test.go) repeats three answerable questions and one unanswered question at each size.
The other claims describe inventory reports with different numbers. All twelve model selections matched the expected results.
These distractors test volume. They leave the harder question of distinguishing similar claims open.

| Claims | Vector storage | Build time | Search before chat |
|---:|---:|---:|---:|
| 100 | 153,600 bytes | 0.33 s | 3.2–4.0 ms |
| 1,000 | 1,536,000 bytes | 3.25 s | 3.5–4.4 ms |
| 10,000 | 15,360,000 bytes | 38.47 s | 8.0–9.5 ms |

These figures describe one CPU run. Vector storage excludes the pinned claims, models and temporary allocations.
At 10,000 claims, a repeat built the index in 32.77 seconds. Search took 6.5–10.7 ms.
Including chat selection from five candidates took 0.97–1.16 seconds per question on that repeat.
Neither timing includes a separate coverage judgment.

## Run the checks

From the repository root, run the offline tests first.

```sh
mise run check
go test ./claim -run '^Test(RetrievalOracle|WordFormRetrieval|SnapshotSeparatesDates|VersionsAfterMove)$' -count=1 -v
go test ./decide -run '^Test(Learning|Review.*)$' -count=1 -v
```

For the live tests, configure trusted local endpoints. Use base URLs without the final `/v1`.
The chat server must support JSON schemas and token probabilities. Use mean pooling on the E5 server.
The index adds the query and passage prefixes. The example assumes both servers expose the alias `local`.

```sh
export KNOTENPUNKT_LIVE=1
export KNOTENPUNKT_URL=http://127.0.0.1:19263
export KNOTENPUNKT_MODEL=local
export KNOTENPUNKT_EMBED_URL=http://127.0.0.1:19264
export KNOTENPUNKT_EMBED_MODEL=local

go test ./claim -run '^TestLive(Evidence|HistoricalEvidence|IndexedEvidence|Scale)$' -count=1 -timeout=15m -v
go test ./decide -run '^TestLiveLearning$' -count=1 -v
```

Check the output for skipped tests. The live tests use synthetic data.
For a new model, compare the individual misses as well as the totals.
