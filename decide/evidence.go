package decide

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/nogo/knotenpunkt/claim"
)

// ErrEvidenceLimit means the complete question and live set cannot fit the request budget.
var ErrEvidenceLimit = errors.New("decide: evidence exceeds 32 claims or 8192 bytes")

const selection = "Select the minimal set of numbered facts that directly support an answer to the question, across languages and paraphrases. Include evidence for each part of the question. Ignore merely related facts. Return only a JSON array of up to five integer indices, most relevant first. If no evidence answers the question, return []."

// Evidence sends the question and all readable live claim texts to the configured
// model. Use only a trusted endpoint. It returns up to five original claims in
// model order. An empty selection does not prove that no answer exists.
func (c *Client) Evidence(ctx context.Context, store *claim.Store, ns claim.Namespace, question string) ([]claim.Claim, error) {
	if strings.TrimSpace(question) == "" {
		return nil, errors.New("decide: empty question")
	}
	if len(question) > 8192 {
		return nil, ErrEvidenceLimit
	}
	live, err := store.Live(ns)
	if err != nil {
		return nil, err
	}
	var claims []claim.Claim
	var prompt strings.Builder
	for fact := range live {
		if len(claims) >= 32 || len(fact.Text) > 8192-prompt.Len()-len(question) {
			return nil, ErrEvidenceLimit
		}
		claims = append(claims, fact)
		fmt.Fprintf(&prompt, "%d. %s\n", len(claims), fact.Text)
	}
	if len(claims) == 0 {
		return nil, nil
	}
	fmt.Fprintf(&prompt, "Question: %s", question)
	if prompt.Len() > 8192 {
		return nil, ErrEvidenceLimit
	}
	schema := map[string]any{"type": "array", "items": map[string]string{"type": "integer"}, "maxItems": 5}
	body, err := json.Marshal(map[string]any{
		"model": c.Model, "temperature": 0, "max_tokens": 40,
		"chat_template_kwargs": map[string]bool{"enable_thinking": false},
		"messages": []map[string]string{
			{"role": "system", "content": selection},
			{"role": "user", "content": prompt.String()},
		},
		"response_format": map[string]any{"type": "json_schema", "json_schema": map[string]any{"name": "indices", "schema": schema}},
	})
	if err != nil {
		return nil, fmt.Errorf("decide: encode evidence: %w", err)
	}
	resp, err := c.post(ctx, body)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	return selected(resp.Body, claims)
}

// selected accepts only distinct references into this request's snapshot.
func selected(r io.Reader, claims []claim.Claim) ([]claim.Claim, error) {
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
	var seen [32]bool
	out := make([]claim.Claim, 0, len(indices))
	for _, i := range indices {
		if i < 1 || i > len(claims) || seen[i-1] {
			return nil, errors.New("decide: invalid or duplicate evidence index")
		}
		seen[i-1] = true
		out = append(out, claims[i-1])
	}
	return out, nil
}
