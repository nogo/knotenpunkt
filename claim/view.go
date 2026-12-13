package claim

import (
	"fmt"
	"iter"
	"time"
)

// Cutoff selects facts effective by an ISO date and decisions recorded by
// an instant, both inclusive. Leave either field empty to omit that filter.
type Cutoff struct {
	Effective string
	Known     time.Time
}

// View holds one snapshot of a namespace and its org. Treat claims as immutable.
type View struct {
	at    Cutoff
	trees [2][]Claim
	names [2]Namespace
}

// Snapshot pins the current working tree or replays accepted events up to
// the requested cutoffs. Historical access follows today's namespace boundaries.
func (s *Store) Snapshot(ns Namespace, at Cutoff) (View, error) {
	if at.Effective != "" {
		if _, err := time.Parse(time.DateOnly, at.Effective); err != nil {
			return View{}, invalid("invalid effective date")
		}
	}
	view := View{at: at}
	for i, name := range ns.readable() {
		l, err := s.log(name, false)
		if err != nil {
			return View{}, err
		}
		if l == nil {
			continue
		}
		view.names[i] = name
		if at == (Cutoff{}) {
			view.trees[i] = l.Live()
			continue
		}
		view.trees[i], err = l.at(at)
		if err != nil {
			return View{}, fmt.Errorf("claim: snapshot %s: %w", name, err)
		}
	}
	return view, nil
}

// at reuses the normal fold without touching the live working tree.
func (l *nsLog) at(at Cutoff) ([]Claim, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	past := nsLog{readOnly: true, status: map[string]status{}, by: map[string]string{}}
	snap, err := past.fold(func(apply func(entry)) error {
		return l.scan(false, decodeEntry, func(e entry) error {
			if !at.Known.IsZero() && e.RecordedAt.After(at.Known) {
				return nil
			}
			switch e.Type {
			case typeClaim:
				if at.Effective != "" && e.AsOf > at.Effective {
					return nil
				}
				switch l.status[e.ID] {
				case live, superseded, retracted, retraction:
					apply(e)
				}
			case typeDecision:
				if past.status[e.ClaimID] == pending {
					apply(e)
				}
			}
			return nil
		})
	})
	return snap.live, err
}

// Claims yields the fixed snapshot in the same order as Live.
func (v View) Claims() iter.Seq[Claim] {
	return func(yield func(Claim) bool) {
		for i, tree := range v.trees {
			for _, c := range tree {
				c.Namespace = v.names[i]
				if !yield(c) {
					return
				}
			}
		}
	}
}

// Recall ranks snapshot claims with the same word overlap as Store.Recall.
func (v View) Recall(text string, limit int, exclude ...string) []Match {
	return recall(v.Claims(), text, limit, exclude...)
}

// Cutoff returns the temporal filters applied to this snapshot.
func (v View) Cutoff() Cutoff { return v.at }

// Len counts the snapshot claims without copying or enumerating them.
func (v View) Len() int { return len(v.trees[0]) + len(v.trees[1]) }
