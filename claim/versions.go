package claim

import (
	"errors"
	"fmt"
)

// Version pairs an accepted claim with the ID of its replacement, if any.
// A dated snapshot may also identify a later retraction.
type Version struct {
	Claim        Claim
	SupersededBy string
	RetractedBy  string
}

// ErrVersionLimit means a complete history would exceed the caller's limit.
var ErrVersionLimit = errors.New("claim: too many versions")

// Versions reads live and superseded claims in log order, namespace first,
// then its org. Use it for small historical queries. It never returns a
// partial history or follows a move into another namespace.
func (s *Store) Versions(ns Namespace, limit int) ([]Version, error) {
	if limit < 1 {
		return nil, invalid("version limit must be positive")
	}
	var out []Version
	for _, name := range ns.readable() {
		l, err := s.log(name, false)
		if err != nil {
			return nil, err
		}
		if l == nil {
			continue
		}
		out, err = l.versions(out, limit)
		if err != nil {
			return nil, fmt.Errorf("claim: read versions in %s: %w", name, err)
		}
	}
	return out, nil
}

// versions keeps the standings stable through one scan. No caller runs under mu.
func (l *nsLog) versions(out []Version, limit int) ([]Version, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.snap.Load().live) > limit-len(out) {
		return nil, ErrVersionLimit
	}
	err := l.scan(false, decodeEntry, func(e entry) error {
		if e.Type != typeClaim {
			return nil
		}
		st := l.status[e.ID]
		if st != live && st != superseded {
			return nil
		}
		if len(out) == limit {
			return ErrVersionLimit
		}
		e.Namespace = l.ns
		out = append(out, Version{Claim: e.Claim, SupersededBy: l.by[e.ID]})
		return nil
	})
	return out, err
}
