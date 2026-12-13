package decide

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"iter"
	"strings"

	"github.com/nogo/knotenpunkt/claim"
)

// ErrEvidenceLimit means the complete question and live set cannot fit the request budget.
var ErrEvidenceLimit = errors.New("decide: evidence exceeds 32 claims or 8192 bytes")

const maxFacts = 32
const maxPrompt = 8192

const selection = "Select the minimal set of numbered facts that directly support an answer to the question, across languages and paraphrases. Include evidence for each part of the question. Ignore merely related facts. Return only a JSON array of up to five integer indices, most relevant first. If no evidence answers the question, return []."

// Evidence sends the question and all readable live claim texts to the configured
// model. Use only a trusted endpoint. It returns up to five original claims in
// model order. An empty selection does not prove that no answer exists.
func (c *Client) Evidence(ctx context.Context, store *claim.Store, ns claim.Namespace, question string) ([]claim.Claim, error) {
	view, err := store.Snapshot(ns, claim.Cutoff{})
	if err != nil {
		return nil, err
	}
	return c.EvidenceIn(ctx, view, question)
}

// EvidenceIn selects supporting claims from a pinned current or historical view.
func (c *Client) EvidenceIn(ctx context.Context, view claim.View, question string) ([]claim.Claim, error) {
	return c.evidence(ctx, view.Claims(), view.Cutoff(), question)
}

// evidence uses the same selector for complete views and ranked subsets.
func (c *Client) evidence(ctx context.Context, facts iter.Seq[claim.Claim], at claim.Cutoff, question string) ([]claim.Claim, error) {
	if strings.TrimSpace(question) == "" {
		return nil, errors.New("decide: empty question")
	}
	if len(question) > maxPrompt {
		return nil, ErrEvidenceLimit
	}
	var claims []claim.Claim
	var prompt strings.Builder
	for fact := range facts {
		if len(claims) >= maxFacts || len(fact.Text) > maxPrompt-prompt.Len()-len(question) {
			return nil, ErrEvidenceLimit
		}
		claims = append(claims, fact)
		if at.Effective != "" {
			fmt.Fprintf(&prompt, "%d. [effective %s] %s\n", len(claims), fact.AsOf, fact.Text)
		} else {
			fmt.Fprintf(&prompt, "%d. %s\n", len(claims), fact.Text)
		}
	}
	if len(claims) == 0 {
		return nil, nil
	}
	fmt.Fprintf(&prompt, "Question: %s", question)
	instruction := selection
	if date := at.Effective; date != "" {
		instruction += " The store has already calculated which facts applied on " + date + ". All listed facts were valid on that day. Select the facts about the requested subject."
	}
	return choose(ctx, c, claims, &prompt, instruction)
}

// HistoricalEvidence sends dated live and superseded texts to the configured
// model. Ask explicitly about a past fact or change. Check SupersededBy before
// using a returned version as current evidence. Set through to an inclusive
// ISO date to exclude later facts, or leave it empty to compare all versions.
func (c *Client) HistoricalEvidence(ctx context.Context, store *claim.Store, ns claim.Namespace, question, through string) ([]claim.Version, error) {
	if through != "" {
		view, err := store.Snapshot(ns, claim.Cutoff{Effective: through})
		if err != nil {
			return nil, err
		}
		facts, err := c.EvidenceIn(ctx, view, question)
		if err != nil {
			return nil, err
		}
		out := make([]claim.Version, 0, len(facts))
		for _, fact := range facts {
			_, st, ok, err := store.Lookup(fact.Namespace, fact.ID)
			if err != nil {
				return nil, err
			}
			if !ok || st.History == claim.Refiled {
				return nil, errors.New("decide: historical claim moved during selection")
			}
			v := claim.Version{Claim: fact}
			if st.History == claim.Retracted {
				v.RetractedBy = st.By
			}
			if st.History == claim.Superseded {
				v.SupersededBy = st.By
			}
			out = append(out, v)
		}
		return out, nil
	}
	if strings.TrimSpace(question) == "" {
		return nil, errors.New("decide: empty question")
	}
	if len(question) > maxPrompt {
		return nil, ErrEvidenceLimit
	}
	versions, err := store.Versions(ns, maxFacts)
	if errors.Is(err, claim.ErrVersionLimit) {
		return nil, ErrEvidenceLimit
	}
	if err != nil || len(versions) == 0 {
		return nil, err
	}
	var prompt strings.Builder
	for i, v := range versions {
		state := "current"
		if v.SupersededBy != "" {
			state = "superseded"
		}
		if len(v.Claim.Text) > maxPrompt-prompt.Len()-len(question) {
			return nil, ErrEvidenceLimit
		}
		fmt.Fprintf(&prompt, "%d. [%s, %s] %s\n", i+1, v.Claim.AsOf, state, v.Claim.Text)
	}
	fmt.Fprintf(&prompt, "Question: %s", question)
	return choose(ctx, c, versions, &prompt, selection+" The dates describe when facts became true. For changes or differences include both the old and new facts. For a single past value select only the applicable version.")
}

// choose maps model indices back to the exact input snapshot.
func choose[T any](ctx context.Context, c *Client, claims []T, prompt *strings.Builder, instruction string) ([]T, error) {
	if prompt.Len() > maxPrompt {
		return nil, ErrEvidenceLimit
	}
	schema := map[string]any{"type": "array", "items": map[string]string{"type": "integer"}, "maxItems": 5}
	body, err := json.Marshal(map[string]any{
		"model": c.Model, "temperature": 0, "max_tokens": 40,
		"chat_template_kwargs": map[string]bool{"enable_thinking": false},
		"messages": []map[string]string{
			{"role": "system", "content": instruction},
			{"role": "user", "content": prompt.String()},
		},
		"response_format": map[string]any{"type": "json_schema", "json_schema": map[string]any{"name": "indices", "schema": schema}},
	})
	if err != nil {
		return nil, fmt.Errorf("decide: encode evidence: %w", err)
	}
	resp, err := c.post(ctx, "/v1/chat/completions", body)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	return selected(resp.Body, claims)
}

// selected accepts only distinct references into this request's snapshot.
func selected[T any](r io.Reader, claims []T) ([]T, error) {
	var reply struct {
		Choices []struct {
			Message struct{ Content string }
			Finish  string `json:"finish_reason"`
		}
	}
	data, err := io.ReadAll(io.LimitReader(r, 65537))
	if err != nil {
		return nil, fmt.Errorf("decide: read evidence: %w", err)
	}
	if len(data) > 65536 || json.Unmarshal(data, &reply) != nil || len(reply.Choices) != 1 || reply.Choices[0].Finish != "stop" {
		return nil, errors.New("decide: invalid or incomplete evidence response")
	}
	var indices []int
	if json.Unmarshal([]byte(reply.Choices[0].Message.Content), &indices) != nil || indices == nil || len(indices) > 5 {
		return nil, errors.New("decide: expected up to five evidence indices")
	}
	var seen [maxFacts]bool
	out := make([]T, 0, len(indices))
	for _, i := range indices {
		if i < 1 || i > len(claims) || seen[i-1] {
			return nil, errors.New("decide: invalid or duplicate evidence index")
		}
		seen[i-1] = true
		out = append(out, claims[i-1])
	}
	return out, nil
}
