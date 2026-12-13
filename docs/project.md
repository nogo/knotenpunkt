# Knotenpunkt

## Vision

knotenpunkt is the claim: its format, its rules and its life from proposal to live to superseded. Every system that needs memory embeds it.

A claim is one fact with its trust, its source and the date it became true.
Memory grows from need: a question that the live claims cannot answer goes to a slow path, which proposes claims, and I confirm them.
The slow answers teach the fast path, so the same question costs less the next time.

Five earlier versions started with a code ingestion pipeline and a graph, and none of them reached real use (`history.md`). This version starts with the claim and ingests nothing.

## Outcome

**An embeddable claim layer with a decide step.**

- **The claim:** one record type with `text`, `trust`, `source`, `asof`, and the links `supersedes` and `challenges`. Knotenpunkt checks the claim rules at write time.
- **Store:** a vault's claims, append-only, addressed by namespace. A namespace is a confidentiality boundary, such as one client. A node is a set of namespaces. A correction is a new claim in the same namespace. The fold defines what is live.
- **Propose and confirm:** a system proposes claims; only I make a claim live.
- **Recall:** the live claims for a question.
- **Due:** the claims that need a look now, with no question asked. These are a live claim that another live claim challenges, a claim whose source moved, an `unverified` claim older than the caller's limit, and a waiting proposal. The owning system says which sources moved, because the source is opaque here. Due is a fold query: no model, the same answer for the same log. The caller decides when and where to show it.
- **Decide (System One):** a model scores a fixed list of options from log-probabilities, with the recalled claims in the prompt. It returns the probabilities, the claim ids it used, and `unsure` below a threshold. It reads and writes nothing.
- **Escalate (System Two):** on `unsure`, the calling system runs its own slow path (a reasoning model or a harness) and proposes claims from the result.

**First job:** the first host's intake check. For each proposed claim, decide scores "agrees / contradicts / unrelated" against the live claims and flags possible `contested` claims before I confirm.

**Oracle before code:** a frozen set of claim pairs with known answers. It is a synthetic vault of invented claims (`testdata/synthetic-vault`), German and English, with labelled proposals. My work vault could not serve: its 425 claims held no `supersedes` or `challenges` link and no rejection. Decide must beat a constant answer and word overlap on that set before the host calls it. After that, my Confirm and Reject keep measuring it.

**Measure:** the host delegates claim management to Knotenpunkt, and the intake check flags real contradictions more often than it raises false alarms.

**Goal after one node works — the mesh.** Each embedded knotenpunkt is a node. Nodes link into a mesh with no center, and a node reads the shared claims of another. Alpha built federation before anyone used it; the mesh waits until one node is in daily use.

## Value

- **Trust stays with the fact.** Every claim says what may be done with it and how to get back to its source.
- **Grown from need, not from bulk.** Nothing is ingested because it exists.
- **Cheap when it knows, slow only when it doesn't.** Reading a prompt is fast on my hardware; writing text is slow. Decide reads; escalation writes.
- **Each system keeps its own data.** A node is the truth for its own claims and shares only what it marks as shareable.

## Constraints

- **No ingestion.** knotenpunkt never parses code, docs or git, and holds no graph. A claim enters only through a proposal. Reading a source is the caller's job, on demand.
- **Two namespace levels: org, then engagement.** The vault (the node) is the outer boundary, so nothing deeper is needed. An engagement reads its own claims and its org's claims, never a sibling's. Anything that moves up, sideways or to another org is a new claim that cites the original. Earlier versions represented the same two levels as `<org>[-<engagement>].jsonl`.
- **The files are storage, not interface.** A caller names a namespace; how knotenpunkt lays claims out on disk is its own concern and may change.
- **Namespaces do not mix.** Recall and decide work inside one namespace. A fact that crosses is a new claim in the other namespace that cites the first as its source, never a copy. Sharing, export and deletion act on a whole namespace.
- **knotenpunkt is the only source of truth for claims.** A system that embeds it keeps no claim log of its own. The host can rebuild derived views from the claim log.
- **Nothing unattended writes or confirms.** Unattended writing decayed twice, measured. A system proposes; I confirm.
- **One source per extraction run.** It cut wrong citations from 39 % to 1/20.
- **A generated document proves what it says, not that it is true.** A claim from a generated source is attributed (*"X states …"*), and the fact stays `unverified` until a human source confirms it.
- **The source is opaque to knotenpunkt.** A claim stores `{system, ref, version}`. The owning system resolves the reference and reports drift. Only the host knows how to interpret its references.
- **Harnesses stay in their systems.** A harness must run where its files are, so knotenpunkt runs no harness. The caller escalates.
- **Only the owner changes a claim.** Only the node that holds a claim supersedes or retracts it. Another node may challenge it.
- **Read, never copy.** A node reads another node's claims when it needs them. A copy would fork the truth.
- **Nothing is shared by default.** Work vault data must not leave its machine. That applies to links between nodes and to the model that decide calls.
- **Embeddable and small.** A Go package and a file format. Use the Go standard library first.

## Open questions

- **How recall finds claims.** How much relevant evidence can we retrieve within a fixed time and memory budget? Compare each approach with word matching on the same questions.
- **Transport between nodes.** A goal, not decided. The mesh rules above must hold whatever the transport is.
- **Where a citation across nodes points.** A claim id is the hash of its namespace and content, so two nodes never make the same id and a citation names exactly one claim. Inside a vault a citation is `<namespace>#<id>`. Across nodes it must also say which node to read from; that format is not fixed.
- **Where decide runs for the work vault.** Private claims must stay on their machine. If no model can run there, keep decide off for that node.
- **The judge's reliability.** How often does the judge beat a constant answer on real questions? On 31 failure reports, the best models tied the constant baseline at 0.65. A judge that says "yes" too often gives confident wrong answers. Measure precision when it is confident, not accuracy.
- **One model or two.** The llama-server router holds one model at a time. Using the slow path's model as the judge keeps the prompt cache warm; a small judge model costs a switch.
- **Host integration.** How can a host adopt Knotenpunkt as its only claim store while keeping source resolution local?

## Parked

- Classifying failure causes from labelled examples.
- Reducing large tool outputs by assembling context from claims.
- Threads, meetings, entities and source cards from the claim system.
- A check of a diff against a project's `decisions.md`.
- An MCP read surface for harnesses (the first host already serves claims read-only over MCP).
- Asking another namespace or node for knowledge, as one asks a teammate (2026-11-24). The answering side recalls in its own namespace, and a gate decides what leaves: rules first, then a model, then my confirmation, until the judge proves reliable. The question leaks too, from the asker to the answering side. Waits until one node sees daily use.
