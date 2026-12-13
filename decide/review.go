package decide

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/nogo/knotenpunkt/claim"
)

// Coverage describes how much the selected evidence can support.
type Coverage string

const (
	Missing    Coverage = "missing"
	Incomplete Coverage = "incomplete"
	Contested  Coverage = "contested"
	Sufficient Coverage = "sufficient"
)

// Review keeps original claims, including source, trust and supersession IDs.
// Conflicts contains other facts in a direct challenge with the evidence.
// Moved identifies selected claims whose source the caller reports as changed.
type Review struct {
	Coverage      Coverage
	Evidence      []claim.Claim
	Conflicts     []claim.Claim
	MoreConflicts bool
	Moved         []string
}

// Review selects and checks evidence in one pinned view. Pass nil for moved
// when the host cannot check sources. It neither proposes nor confirms claims.
func (c *Client) Review(ctx context.Context, v claim.View, question string, moved func(claim.Source) bool) (Review, error) {
	facts, err := c.EvidenceIn(ctx, v, question)
	if err != nil {
		return Review{}, err
	}
	return c.assess(ctx, v, question, facts, moved)
}

// ReviewFrom checks indexed evidence against the complete underlying snapshot.
func (c *Client) ReviewFrom(ctx context.Context, idx *Index, question string, limit int, moved func(claim.Source) bool) (Review, error) {
	facts, err := c.EvidenceFrom(ctx, idx, question, limit)
	if err != nil {
		return Review{}, err
	}
	return c.assess(ctx, idx.view, question, facts, moved)
}

// assemble follows challenges both ways, including opponents missed by ranking.
func assemble(v claim.View, facts []claim.Claim, moved func(claim.Source) bool) Review {
	r := Review{Evidence: facts, Coverage: Missing}
	if len(facts) == 0 {
		return r
	}
	r.Coverage = Incomplete
	for _, f := range facts {
		if f.Trust == claim.Contested {
			r.Coverage = Contested
		}
		if moved != nil && f.Source != nil && moved(*f.Source) {
			r.Moved = append(r.Moved, f.ID)
		}
	}
	for other := range v.Claims() {
		for _, f := range facts {
			if other.Namespace != f.Namespace || !(slices.Contains(other.Challenges, f.ID) || slices.Contains(f.Challenges, other.ID)) {
				continue
			}
			r.Coverage = Contested
			if slices.ContainsFunc(facts, func(x claim.Claim) bool { return x.ID == other.ID }) {
				break
			}
			if len(r.Conflicts) == maxFacts {
				r.MoreConflicts = true
				return r
			}
			r.Conflicts = append(r.Conflicts, other)
			break
		}
	}
	return r
}

// assess defers to the host on unresolved challenges, drift or uncertain results.
func (c *Client) assess(ctx context.Context, v claim.View, question string, facts []claim.Claim, moved func(claim.Source) bool) (Review, error) {
	r := assemble(v, facts, moved)
	if r.Coverage != Incomplete || len(r.Moved) > 0 {
		return r, nil
	}
	var lines []string
	remaining := maxPrompt - len(question)
	for _, f := range facts {
		if f.Trust == claim.Unverified {
			return r, nil
		}
		line := fmt.Sprintf("[%s, %s] %s", f.Trust, f.AsOf, f.Text)
		remaining -= len(line) + 1
		if remaining < 0 {
			return Review{}, ErrEvidenceLimit
		}
		lines = append(lines, line)
	}
	result, err := c.Decide(ctx, Request{
		Context: lines, Question: "Does the evidence answer every part of this question without assumptions? " + strings.TrimSpace(question),
		Options: []Option{
			{ID: string(Sufficient), Description: "The facts directly answer all parts."},
			{ID: string(Incomplete), Description: "The facts answer only part of the question."},
			{ID: string(Missing), Description: "The facts do not answer the question."},
			{ID: string(Contested), Description: "The facts give conflicting answers."},
		}, Threshold: 0.8,
	})
	if err != nil {
		return Review{}, err
	}
	if !result.Unsure && result.Mass >= 0.5 {
		r.Coverage = Coverage(result.Choice)
	}
	return r, nil
}
