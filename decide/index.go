package decide

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"slices"
	"strings"

	"github.com/nogo/knotenpunkt/claim"
)

// Index pins a view and stores one normalized E5 vector per claim in view
// order. Drop it and rebuild after writes or changes to access rights.
type Index struct {
	view    claim.View
	embed   Client
	vectors []float32
	width   int
}

// ErrIndexLimit reports that the requested vector memory budget is insufficient.
var ErrIndexLimit = errors.New("decide: vector budget exceeded")

// Index embeds all snapshot texts at a trusted E5 endpoint in batches of eight.
// maxBytes limits retained vector storage. No index survives an incomplete build.
func (c *Client) Index(ctx context.Context, view claim.View, maxBytes int) (*Index, error) {
	idx := &Index{view: view, embed: *c}
	count := view.Len()
	if count == 0 {
		return idx, nil
	}
	if maxBytes < 4 || count > maxBytes/4 {
		return nil, ErrIndexLimit
	}
	var batch []string
	flush := func() error {
		rows, err := idx.embed.embeddings(ctx, batch)
		if err != nil {
			return err
		}
		for _, row := range rows {
			if idx.width == 0 {
				idx.width = len(row)
				if count > maxBytes/4/idx.width {
					return ErrIndexLimit
				}
				idx.vectors = make([]float32, 0, count*idx.width)
			}
			if len(row) != idx.width {
				return errors.New("decide: embedding width changed")
			}
			idx.vectors = append(idx.vectors, row...)
		}
		batch = batch[:0]
		return nil
	}
	for fact := range view.Claims() {
		if len(fact.Text) > maxPrompt {
			return nil, ErrEvidenceLimit
		}
		batch = append(batch, "passage: "+fact.Text)
		if len(batch) == 8 {
			if err := flush(); err != nil {
				return nil, err
			}
		}
	}
	if len(batch) > 0 {
		if err := flush(); err != nil {
			return nil, err
		}
	}
	return idx, nil
}

// VectorBytes returns the size of the retained vectors, excluding the pinned view.
func (idx *Index) VectorBytes() int { return 4 * len(idx.vectors) }

// Nearest returns up to 32 candidates by cosine similarity. Even a question
// with no answer has nearest neighbors. Use EvidenceFrom to assess relevance.
func (idx *Index) Nearest(ctx context.Context, question string, limit int) ([]claim.Claim, error) {
	if limit < 1 || limit > maxFacts || strings.TrimSpace(question) == "" {
		return nil, errors.New("decide: need a question and a limit from 1 to 32")
	}
	if len(question) > maxPrompt {
		return nil, ErrEvidenceLimit
	}
	if idx.width == 0 {
		return nil, nil
	}
	rows, err := idx.embed.embeddings(ctx, []string{"query: " + question})
	if err != nil {
		return nil, err
	}
	if len(rows[0]) != idx.width {
		return nil, errors.New("decide: embedding width changed")
	}
	scores := make([]float32, 0, limit+1)
	out := make([]claim.Claim, 0, limit+1)
	offset := 0
	for fact := range idx.view.Claims() {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		var score float32
		for i, v := range rows[0] {
			score += v * idx.vectors[offset+i]
		}
		offset += idx.width
		pos := len(scores)
		for pos > 0 && scores[pos-1] < score {
			pos--
		}
		if pos < limit {
			scores = slices.Insert(scores, pos, score)
			out = slices.Insert(out, pos, fact)
			if len(out) > limit {
				scores = scores[:limit]
				out = out[:limit]
			}
		}
	}
	return out, nil
}

// EvidenceFrom sends only the nearest candidates to the chat model.
// A missed candidate cannot be recovered by the model.
func (c *Client) EvidenceFrom(ctx context.Context, idx *Index, question string, limit int) ([]claim.Claim, error) {
	facts, err := idx.Nearest(ctx, question, limit)
	if err != nil {
		return nil, err
	}
	return c.evidence(ctx, slices.Values(facts), idx.view.Cutoff(), question)
}

// embeddings validates response order and normalizes vectors for dot products.
func (c *Client) embeddings(ctx context.Context, input []string) ([][]float32, error) {
	body, err := json.Marshal(map[string]any{"model": c.Model, "input": input})
	if err != nil {
		return nil, fmt.Errorf("decide: encode embeddings: %w", err)
	}
	resp, err := c.post(ctx, "/v1/embeddings", body)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var reply struct {
		Data []struct {
			Index     *int
			Embedding []float32
		}
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&reply); err != nil {
		return nil, fmt.Errorf("decide: embeddings: %w", err)
	}
	if len(reply.Data) != len(input) {
		return nil, errors.New("decide: incomplete embeddings")
	}
	out := make([][]float32, len(input))
	for _, r := range reply.Data {
		if r.Index == nil || *r.Index < 0 || *r.Index >= len(out) || out[*r.Index] != nil {
			return nil, errors.New("decide: invalid embedding index")
		}
		var norm float64
		for _, x := range r.Embedding {
			norm += float64(x) * float64(x)
		}
		if norm == 0 {
			return nil, errors.New("decide: empty or zero embedding")
		}
		norm = math.Sqrt(norm)
		for i, x := range r.Embedding {
			r.Embedding[i] = float32(float64(x) / norm)
		}
		out[*r.Index] = r.Embedding
	}
	return out, nil
}
